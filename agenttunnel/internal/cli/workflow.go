package cli

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// The workflow commands are a thin headless face on the workflow store the
// desktop draws: saved graphs are listed and started from the shell, runs are
// watched and stopped. Definitions are still created in the app.

func init() {
	Register(Command{
		Name:    "workflow",
		Summary: "List and run saved workflows, and inspect, question or stop their runs",
		Usage:   "agenttunnel workflow <list|run|runs|ask|stop> [args]",
		Subcommands: []Command{
			{Name: "list", Summary: "List saved workflows", Usage: "agenttunnel workflow list", Run: runWorkflowList},
			{Name: "run", Summary: "Start a run of a saved workflow and follow it", Usage: workflowRunUsage, Run: runWorkflowRun},
			{Name: "runs", Summary: "List workflow runs, newest first", Usage: "agenttunnel workflow runs [workflow]", Run: runWorkflowRuns},
			{Name: "ask", Summary: "Ask a run's orchestrator a question while it runs", Usage: "agenttunnel workflow ask <run-id> <question>", Run: runWorkflowAsk},
			{Name: "stop", Summary: "Stop a workflow run by id", Usage: "agenttunnel workflow stop <run-id>", Run: runWorkflowStop},
		},
	})
}

// workflowReadLimit raises the CLI's frame cap for the workflow commands.
// workflow.runs replies with every stored run, and each run carries its own
// definition plus every stage's clipped report, so the reply grows without
// bound as history accumulates past the shared 4 MiB default.
const workflowReadLimit = 64 << 20

// taskClip bounds the task column in the runs table.
const taskClip = 48

// runWorkflowList prints the saved workflows. Workflow.list also seeds the
// built-in template on a fresh store, so a new install lists one workflow.
func runWorkflowList(ctx context.Context, env *Env, _ []string) error {
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetReadLimit(workflowReadLimit)

	var defs []workflow.Workflow
	if err := c.Call(ctx, "workflow.list", nil, &defs); err != nil {
		return err
	}
	if env.JSON {
		if defs == nil {
			defs = []workflow.Workflow{}
		}
		return env.PrintJSON(defs)
	}
	if len(defs) == 0 {
		fmt.Fprintln(env.Out, "no workflows saved yet; draw one in the desktop app and run it here")
		return nil
	}
	renderWorkflowTable(env.Out, defs)
	return nil
}

// renderWorkflowTable writes the docker-style workflow listing, newest first
// (the order the daemon returns).
func renderWorkflowTable(w io.Writer, defs []workflow.Workflow) {
	rows := make([][]string, 0, len(defs))
	for _, def := range defs {
		rows = append(rows, []string{
			def.ID,
			def.Name,
			workflowInputsColumn(def.Inputs),
			relativeAgo(def.UpdatedAt, time.Now()),
		})
	}
	renderDockerTable(w, []string{"ID", "NAME", "INPUTS", "UPDATED"}, rows)
}

// workflowInputsColumn renders a workflow's inputs: name, or name=default,
// comma separated; "-" when a run only takes the task.
func workflowInputsColumn(inputs []workflow.Input) string {
	if len(inputs) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(inputs))
	for _, in := range inputs {
		if in.Default != "" {
			parts = append(parts, in.Name+"="+in.Default)
		} else {
			parts = append(parts, in.Name)
		}
	}
	return strings.Join(parts, ", ")
}

// runWorkflowRuns lists every stored run, newest first, or the runs of one
// workflow given by id, name (case-insensitive), or a unique id prefix.
func runWorkflowRuns(ctx context.Context, env *Env, args []string) error {
	if len(args) > 1 {
		return usageError("agenttunnel workflow runs takes at most one workflow name or id")
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			return usageError("unknown flag %q (usage: agenttunnel workflow runs [workflow])", arg)
		}
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetReadLimit(workflowReadLimit)

	runs, err := fetchWorkflowRuns(ctx, c)
	if err != nil {
		return err
	}
	if len(args) == 1 {
		runs, err = filterWorkflowRuns(runs, args[0])
		if err != nil {
			return err
		}
	}
	if env.JSON {
		if runs == nil {
			runs = []*workflow.Run{}
		}
		return env.PrintJSON(runs)
	}
	if len(runs) == 0 {
		if len(args) == 1 {
			fmt.Fprintf(env.Out, "no runs of workflow %q yet\n", args[0])
		} else {
			fmt.Fprintln(env.Out, "no workflow runs yet; start one with `agenttunnel workflow run <name-or-id>`")
		}
		return nil
	}
	renderWorkflowRunsTable(env.Out, runs)
	return nil
}

// filterWorkflowRuns keeps the runs of one workflow, named by exact id, exact
// name (case-insensitive), or a unique id prefix. It matches against the runs
// themselves, so the runs of a deleted definition still resolve.
func filterWorkflowRuns(runs []*workflow.Run, ref string) ([]*workflow.Run, error) {
	var exact, byName, prefixes []string
	for _, r := range runs {
		if r.WorkflowID == ref && !containsString(exact, r.WorkflowID) {
			exact = append(exact, r.WorkflowID)
		}
		if strings.EqualFold(r.Def.Name, ref) && !containsString(byName, r.WorkflowID) {
			byName = append(byName, r.WorkflowID)
		}
		if idPrefixMatches(r.WorkflowID, ref) && !containsString(prefixes, r.WorkflowID) {
			prefixes = append(prefixes, r.WorkflowID)
		}
	}
	ids := exact
	if len(ids) == 0 {
		ids = byName
	}
	if len(ids) == 0 {
		if len(prefixes) != 1 {
			if len(runs) == 0 {
				return nil, nil
			}
			return nil, fmt.Errorf("no run is of workflow %q; it may have a different name, or never have run", ref)
		}
		ids = prefixes
	}
	var out []*workflow.Run
	for _, r := range runs {
		if containsString(ids, r.WorkflowID) {
			out = append(out, r)
		}
	}
	return out, nil
}

// renderWorkflowRunsTable writes the docker-style run listing. Status is the
// derived display status: an active run reads as running, failed, or waiting by
// what its stages are doing.
func renderWorkflowRunsTable(w io.Writer, runs []*workflow.Run) {
	rows := make([][]string, 0, len(runs))
	for _, r := range runs {
		task := firstLine(r.Task)
		if len(task) > taskClip {
			task = task[:taskClip] + "…"
		}
		rows = append(rows, []string{
			r.ID,
			r.Def.Name,
			workflowRunStatusLabel(r),
			relativeAgo(r.StartedAt, time.Now()),
			task,
		})
	}
	renderDockerTable(w, []string{"RUN", "WORKFLOW", "STATUS", "STARTED", "TASK"}, rows)
}

// runWorkflowStop ends a run where it stands. A finished run is reported as it
// is, not claimed as stopped: stop holds only while the run is active.
func runWorkflowStop(ctx context.Context, env *Env, args []string) error {
	if len(args) != 1 {
		return usageError("agenttunnel workflow stop takes one run id (usage: agenttunnel workflow stop <run-id>)")
	}
	if strings.HasPrefix(args[0], "-") {
		return usageError("unknown flag %q (usage: agenttunnel workflow stop <run-id>)", args[0])
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetReadLimit(workflowReadLimit)

	runs, err := fetchWorkflowRuns(ctx, c)
	if err != nil {
		return err
	}
	target, err := matchWorkflowRun(runs, args[0])
	if err != nil {
		return err
	}

	var stopped workflow.Run
	if err := c.Call(ctx, "workflow.stop", map[string]string{"runId": target.ID}, &stopped); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(stopped)
	}
	if stopped.Status == workflow.RunStopped {
		fmt.Fprintf(env.Out, "stopped run %s (%q)\n", stopped.ID, stopped.Def.Name)
		return nil
	}
	fmt.Fprintf(env.Out, "run %s is already %s\n", stopped.ID, stopped.Status)
	return nil
}

// runWorkflowAsk puts a question to a run's orchestrator: the monitor agent
// that answers from the run's live state, so it works while the run is in
// flight. The question is the arguments joined by spaces, so shell quoting is
// the only quoting needed.
func runWorkflowAsk(ctx context.Context, env *Env, args []string) error {
	if len(args) < 2 {
		return usageError("agenttunnel workflow ask takes a run id and a question (usage: agenttunnel workflow ask <run-id> <question>)")
	}
	if strings.HasPrefix(args[0], "-") {
		return usageError("unknown flag %q (usage: agenttunnel workflow ask <run-id> <question>)", args[0])
	}
	question := strings.TrimSpace(strings.Join(args[1:], " "))
	if question == "" {
		return usageError("the question is empty (usage: agenttunnel workflow ask <run-id> <question>)")
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetReadLimit(workflowReadLimit)

	runs, err := fetchWorkflowRuns(ctx, c)
	if err != nil {
		return err
	}
	target, err := matchWorkflowRun(runs, args[0])
	if err != nil {
		return err
	}

	var reply struct {
		Answer string `json:"answer"`
	}
	if err := c.Call(ctx, "workflow.ask", map[string]string{"runId": target.ID, "question": question}, &reply); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(reply)
	}
	fmt.Fprintln(env.Out, reply.Answer)
	return nil
}

// fetchWorkflowRuns reads every stored run, newest first.
func fetchWorkflowRuns(ctx context.Context, c cliCaller) ([]*workflow.Run, error) {
	var runs []*workflow.Run
	if err := c.Call(ctx, "workflow.runs", nil, &runs); err != nil {
		return nil, err
	}
	return runs, nil
}

// fetchWorkflowRun reads one run.
func fetchWorkflowRun(ctx context.Context, c cliCaller, runID string) (*workflow.Run, error) {
	var run workflow.Run
	if err := c.Call(ctx, "workflow.runGet", map[string]string{"runId": runID}, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

// matchWorkflow resolves a workflow reference against the saved list: an exact
// id, then an exact case-insensitive name, then a unique prefix of either.
// Ambiguity lists the candidates, never a guess.
func matchWorkflow(defs []workflow.Workflow, ref string) (workflow.Workflow, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return workflow.Workflow{}, usageError("workflow reference is empty")
	}
	for _, w := range defs {
		if w.ID == ref {
			return w, nil
		}
	}
	for _, w := range defs {
		if strings.EqualFold(w.Name, ref) {
			return w, nil
		}
	}
	var matched []workflow.Workflow
	for _, w := range defs {
		if idPrefixMatches(w.ID, ref) || strings.HasPrefix(strings.ToLower(w.Name), strings.ToLower(ref)) {
			matched = append(matched, w)
		}
	}
	switch len(matched) {
	case 0:
		return workflow.Workflow{}, fmt.Errorf("no workflow matches %q; run `agenttunnel workflow list` to see them", ref)
	case 1:
		return matched[0], nil
	}
	return workflow.Workflow{}, fmt.Errorf("workflow reference %q is ambiguous; candidates: %s", ref, workflowCandidates(matched))
}

// matchWorkflowRun resolves a run reference against the stored runs: an exact
// id, then a unique id prefix (with or without the "run-" head).
func matchWorkflowRun(runs []*workflow.Run, ref string) (*workflow.Run, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, usageError("run reference is empty")
	}
	for _, r := range runs {
		if r.ID == ref {
			return r, nil
		}
	}
	var matched []*workflow.Run
	for _, r := range runs {
		if idPrefixMatches(r.ID, ref) {
			matched = append(matched, r)
		}
	}
	switch len(matched) {
	case 0:
		return nil, fmt.Errorf("no run matches %q; run `agenttunnel workflow runs` to see them", ref)
	case 1:
		return matched[0], nil
	}
	labels := make([]string, 0, len(matched))
	for _, r := range matched {
		labels = append(labels, fmt.Sprintf("%s (%q, %s)", r.ID, r.Def.Name, workflowRunStatusLabel(r)))
	}
	return nil, fmt.Errorf("run reference %q is ambiguous; candidates: %s", ref, strings.Join(labels, ", "))
}

// idPrefixMatches reports whether ref is a prefix of id, or of id without its
// leading "<kind>-" head, so both the full id and its bare hash fragment
// resolve the way `ps`'s short ids do for threads.
func idPrefixMatches(id, ref string) bool {
	if strings.HasPrefix(id, ref) {
		return true
	}
	head, _, ok := strings.Cut(id, "-")
	if !ok {
		return false
	}
	body, ok := strings.CutPrefix(id, head+"-")
	return ok && strings.HasPrefix(body, ref)
}

// workflowRunStatusLabel is how a run reads in a table or an error: the run's
// own status, or for an active run what its stages are doing right now.
func workflowRunStatusLabel(r *workflow.Run) string {
	if r.Status != workflow.RunActive {
		return string(r.Status)
	}
	var running, waiting, failed int
	for _, nr := range r.Nodes {
		switch nr.Status {
		case workflow.StatusRunning:
			running++
		case workflow.StatusWaiting:
			waiting++
		case workflow.StatusFailed:
			failed++
		}
	}
	switch {
	case running > 0:
		return "running"
	case failed > 0:
		return "failed"
	case waiting > 0:
		return "waiting"
	default:
		return "starting"
	}
}

// workflowCandidates labels workflows for an ambiguity error.
func workflowCandidates(matched []workflow.Workflow) string {
	labels := make([]string, 0, len(matched))
	for _, w := range matched {
		labels = append(labels, fmt.Sprintf("%s (%q)", w.ID, w.Name))
	}
	return strings.Join(labels, ", ")
}

// workflowNodesInOrder lists a definition's nodes in canvas order (top to
// bottom), for stable progress printing.
func workflowNodesInOrder(def workflow.Workflow) []workflow.Node {
	nodes := append([]workflow.Node(nil), def.Nodes...)
	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Y < nodes[j].Y })
	return nodes
}

// nodeLabelFor names a node the way the run's output should: its label, or its
// kind when unlabeled.
func nodeLabelFor(def workflow.Workflow, id string) string {
	for i := range def.Nodes {
		if def.Nodes[i].ID == id {
			if def.Nodes[i].Label != "" {
				return def.Nodes[i].Label
			}
			return string(def.Nodes[i].Kind)
		}
	}
	return id
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
