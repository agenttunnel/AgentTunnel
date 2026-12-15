package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// The workflow commands are a headless face on the workflow store the desktop
// draws: saved graphs are listed, inspected, copied, deleted and started from
// the shell, runs are watched, decided and stopped, and schedules are managed.
// The canvas editor stays desktop-only; a definition round-trips here as JSON.

func init() {
	Register(Command{
		Name:    "workflow",
		Summary: "List workflows, run and decide their runs, and manage schedules",
		Usage:   "agenttunnel workflow",
		Subcommands: []Command{
			{Name: "list", Summary: "List saved workflows", Usage: "agenttunnel workflow list", Run: runWorkflowList},
			{Name: "get", Summary: "Print one saved workflow definition as JSON", Usage: "agenttunnel workflow get <name-or-id>", Run: runWorkflowGet},
			{Name: "save", Summary: "Create or replace a workflow from a JSON file (or stdin)", Usage: "agenttunnel workflow save [file]", Run: runWorkflowSave},
			{Name: "duplicate", Summary: "Copy a saved workflow", Usage: "agenttunnel workflow duplicate <name-or-id> [--name <text>]", Run: runWorkflowDuplicate},
			{Name: "delete", Summary: "Delete a saved workflow", Usage: "agenttunnel workflow delete <name-or-id>", Run: runWorkflowDelete},
			{Name: "run", Summary: "Start a run of a saved workflow and follow it", Usage: workflowRunUsage, Run: runWorkflowRun},
			{Name: "runs", Summary: "List workflow runs, newest first", Usage: "agenttunnel workflow runs [workflow]", Run: runWorkflowRuns},
			{Name: "run-get", Summary: "Print one workflow run with its stage statuses", Usage: "agenttunnel workflow run-get <run-id>", Run: runWorkflowRunGet},
			{Name: "decide", Summary: "Answer a paused run: approve, revise, retry, or pick a compare winner", Usage: workflowDecideUsage, Run: runWorkflowDecide},
			{Name: "ask", Summary: "Ask a run's orchestrator a question while it runs", Usage: "agenttunnel workflow ask <run-id> <question>", Run: runWorkflowAsk},
			{Name: "stop", Summary: "Stop a workflow run by id", Usage: "agenttunnel workflow stop <run-id>", Run: runWorkflowStop},
			{Name: "schedule", Summary: "Schedule a workflow run on a cron", Usage: workflowScheduleUsage, Run: runWorkflowSchedule},
			{Name: "schedules", Summary: "List workflow schedules", Usage: "agenttunnel workflow schedules", Run: runWorkflowSchedules},
			{Name: "unschedule", Summary: "Remove a workflow schedule", Usage: "agenttunnel workflow unschedule <schedule-id>", Run: runWorkflowUnschedule},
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

const workflowDecideUsage = "agenttunnel workflow decide <run-id> <approve|revise|retry|pick> [--node <key>] [--text <text>]"

const workflowScheduleUsage = "agenttunnel workflow schedule <name-or-id> --cron <expr> --task <text> [--input name=value]... [--project <id|path|name> | --general]"

// fetchWorkflows reads every saved workflow.
func fetchWorkflows(ctx context.Context, c cliCaller) ([]workflow.Workflow, error) {
	var defs []workflow.Workflow
	if err := c.Call(ctx, "workflow.list", nil, &defs); err != nil {
		return nil, err
	}
	return defs, nil
}

// connectWorkflow opens a workflow connection with the raised frame cap.
func connectWorkflow(ctx context.Context, env *Env) (*Client, error) {
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(workflowReadLimit)
	return c, nil
}

// oneWorkflowRef validates exactly one non-flag workflow reference argument.
func oneWorkflowRef(args []string, usage string) (string, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", usageError("usage: %s", usage)
	}
	return args[0], nil
}

// resolveWorkflowRef loads the saved workflows and matches one reference.
func resolveWorkflowRef(ctx context.Context, c cliCaller, ref string) (workflow.Workflow, error) {
	defs, err := fetchWorkflows(ctx, c)
	if err != nil {
		return workflow.Workflow{}, err
	}
	return matchWorkflow(defs, ref)
}

// runWorkflowGet prints one saved definition as JSON: the round-trip form
// `workflow save` accepts back.
func runWorkflowGet(ctx context.Context, env *Env, args []string) error {
	ref, err := oneWorkflowRef(args, "agenttunnel workflow get <name-or-id>")
	if err != nil {
		return err
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	def, err := resolveWorkflowRef(ctx, c, ref)
	if err != nil {
		return err
	}
	var got workflow.Workflow
	if err := c.Call(ctx, "workflow.get", map[string]string{"id": def.ID}, &got); err != nil {
		return err
	}
	return env.PrintJSON(got)
}

// runWorkflowSave creates or replaces a workflow from a JSON definition file,
// or stdin. The daemon validates the graph; the canvas editor stays the place
// to draw one by hand.
func runWorkflowSave(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel workflow save [file]"
	var data []byte
	var err error
	switch len(args) {
	case 0:
		data, err = io.ReadAll(os.Stdin)
	case 1:
		if strings.HasPrefix(args[0], "-") {
			return usageError("usage: %s", usage)
		}
		data, err = os.ReadFile(args[0])
	default:
		return usageError("usage: %s", usage)
	}
	if err != nil {
		return err
	}
	var def workflow.Workflow
	if err := json.Unmarshal(data, &def); err != nil {
		return fmt.Errorf("workflow save: invalid JSON: %w", err)
	}
	if err := workflow.Validate(def); err != nil {
		return err
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	var saved workflow.Workflow
	if err := c.Call(ctx, "workflow.save", def, &saved); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(saved)
	}
	fmt.Fprintf(env.Out, "saved workflow %s (%q)\n", saved.ID, saved.Name)
	return nil
}

// runWorkflowDuplicate copies a saved workflow.
func runWorkflowDuplicate(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel workflow duplicate <name-or-id> [--name <text>]"
	var ref, name string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, _, _ := strings.Cut(arg, "=")
		switch {
		case flag == "--name":
			value, next, err := usageFlagValue(args, i, "--name")
			if err != nil {
				return err
			}
			if name != "" {
				return usageError("--name is given twice (usage: %s)", usage)
			}
			name, i = strings.TrimSpace(value), next
		case strings.HasPrefix(arg, "-"):
			return usageError("unknown flag %q (usage: %s)", arg, usage)
		case ref != "":
			return usageError("usage: %s", usage)
		default:
			ref = arg
		}
	}
	if ref == "" {
		return usageError("usage: %s", usage)
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	def, err := resolveWorkflowRef(ctx, c, ref)
	if err != nil {
		return err
	}
	params := map[string]string{"id": def.ID}
	if name != "" {
		params["name"] = name
	}
	var dup workflow.Workflow
	if err := c.Call(ctx, "workflow.duplicate", params, &dup); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(dup)
	}
	fmt.Fprintf(env.Out, "duplicated workflow %s as %s (%q)\n", def.ID, dup.ID, dup.Name)
	return nil
}

// runWorkflowDelete deletes a saved workflow. Existing runs keep their own copy
// of the definition, so they stay inspectable.
func runWorkflowDelete(ctx context.Context, env *Env, args []string) error {
	ref, err := oneWorkflowRef(args, "agenttunnel workflow delete <name-or-id>")
	if err != nil {
		return err
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	def, err := resolveWorkflowRef(ctx, c, ref)
	if err != nil {
		return err
	}
	if err := c.Call(ctx, "workflow.delete", map[string]string{"id": def.ID}, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"ok": true, "id": def.ID})
	}
	fmt.Fprintf(env.Out, "deleted workflow %s (%q)\n", def.ID, def.Name)
	return nil
}

// runWorkflowRunGet prints one run and its stage statuses.
func runWorkflowRunGet(ctx context.Context, env *Env, args []string) error {
	ref, err := oneWorkflowRef(args, "agenttunnel workflow run-get <run-id>")
	if err != nil {
		return err
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	runs, err := fetchWorkflowRuns(ctx, c)
	if err != nil {
		return err
	}
	target, err := matchWorkflowRun(runs, ref)
	if err != nil {
		return err
	}
	run, err := fetchWorkflowRun(ctx, c, target.ID)
	if err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(run)
	}
	printWorkflowRunDetail(env.Out, run)
	return nil
}

// printWorkflowRunDetail renders one run: header, task, inputs and stages.
func printWorkflowRunDetail(w io.Writer, run *workflow.Run) {
	fmt.Fprintf(w, "run %s  %q  %s\n", run.ID, run.Def.Name, workflowRunStatusLabel(run))
	fmt.Fprintf(w, "started %s\n", run.StartedAt.Format(time.RFC3339))
	if run.ProjectID != "" {
		fmt.Fprintf(w, "project %s\n", run.ProjectID)
	}
	if run.General {
		fmt.Fprintln(w, "project general")
	}
	fmt.Fprintf(w, "task: %s\n", run.Task)
	if len(run.Inputs) > 0 {
		names := workflowInputNames(run.Inputs)
		parts := make([]string, 0, len(names))
		for _, n := range names {
			parts = append(parts, n+"="+run.Inputs[n])
		}
		fmt.Fprintf(w, "inputs: %s\n", strings.Join(parts, ", "))
	}
	fmt.Fprintln(w, "stages:")
	for _, n := range workflowNodesInOrder(run.Def) {
		nr := run.Nodes[n.ID]
		if nr == nil {
			continue
		}
		line := fmt.Sprintf("  %s: %s (%s, key %s)", nodeLabelFor(run.Def, n.ID), nr.Status, n.Kind, n.Key)
		if nr.ThreadID != "" {
			line += " thread " + nr.ThreadID
		}
		if nr.Note != "" {
			line += " — " + firstLine(nr.Note)
		}
		fmt.Fprintln(w, line)
	}
}

func workflowInputNames(inputs map[string]string) []string {
	names := make([]string, 0, len(inputs))
	for n := range inputs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// workflowDecideOptions is the parsed `workflow decide` invocation.
type workflowDecideOptions struct {
	runRef string
	action string
	node   string
	text   string
}

func parseWorkflowDecideArgs(args []string) (workflowDecideOptions, error) {
	var opts workflowDecideOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, _, _ := strings.Cut(arg, "=")
		switch {
		case flag == "--node":
			value, next, err := usageFlagValue(args, i, "--node")
			if err != nil {
				return opts, err
			}
			if opts.node != "" {
				return opts, usageError("--node is given twice (usage: %s)", workflowDecideUsage)
			}
			opts.node, i = strings.TrimSpace(value), next
		case flag == "--text":
			value, next, err := usageFlagValue(args, i, "--text")
			if err != nil {
				return opts, err
			}
			if opts.text != "" {
				return opts, usageError("--text is given twice (usage: %s)", workflowDecideUsage)
			}
			opts.text, i = value, next
		case strings.HasPrefix(arg, "-"):
			return opts, usageError("unknown flag %q (usage: %s)", arg, workflowDecideUsage)
		case opts.runRef == "":
			opts.runRef = arg
		case opts.action == "":
			opts.action = arg
		default:
			return opts, usageError("usage: %s", workflowDecideUsage)
		}
	}
	if opts.runRef == "" || opts.action == "" {
		return opts, usageError("usage: %s", workflowDecideUsage)
	}
	switch workflow.DecisionKind(opts.action) {
	case workflow.DecideApprove, workflow.DecideRevise, workflow.DecideRetry, workflow.DecidePick:
	default:
		return opts, usageError("unknown decision %q; want approve, revise, retry or pick (usage: %s)", opts.action, workflowDecideUsage)
	}
	return opts, nil
}

// runWorkflowDecide answers a paused run. Without --node the run's one halted
// stage is the target; with --node the stage is named by key, label or id.
func runWorkflowDecide(ctx context.Context, env *Env, args []string) error {
	opts, err := parseWorkflowDecideArgs(args)
	if err != nil {
		return err
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	runs, err := fetchWorkflowRuns(ctx, c)
	if err != nil {
		return err
	}
	target, err := matchWorkflowRun(runs, opts.runRef)
	if err != nil {
		return err
	}
	run, err := fetchWorkflowRun(ctx, c, target.ID)
	if err != nil {
		return err
	}
	nodeID, text, err := resolveWorkflowDecision(run, opts)
	if err != nil {
		return err
	}
	var decided workflow.Run
	params := map[string]string{"runId": run.ID, "nodeId": nodeID, "action": opts.action}
	if text != "" {
		params["text"] = text
	}
	if err := c.Call(ctx, "workflow.decide", params, &decided); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(decided)
	}
	fmt.Fprintf(env.Out, "%s run %s at %q; run is %s\n", opts.action, decided.ID, nodeLabelFor(decided.Def, nodeID), workflowRunStatusLabel(&decided))
	return nil
}

// resolveWorkflowDecision names the node a decision lands on and returns its
// text: the revision note, or the winning candidate's key for a pick.
func resolveWorkflowDecision(run *workflow.Run, opts workflowDecideOptions) (nodeID, text string, err error) {
	nodeID = workflowHaltedNode(run, opts.node)
	if nodeID == "" {
		if opts.node != "" {
			return "", "", fmt.Errorf("no stage matches %q in run %s", opts.node, run.ID)
		}
		return "", "", fmt.Errorf("run %s is %s, not waiting on a stage; its stages: %s", run.ID, workflowRunStatusLabel(run), workflowStageList(run))
	}
	nr := run.Nodes[nodeID]
	node := run.NodeDef(nodeID)
	switch workflow.DecisionKind(opts.action) {
	case workflow.DecideApprove:
		if nr.Status != workflow.StatusWaiting || (node != nil && node.Kind != workflow.KindHuman && node.Kind != workflow.KindReview) {
			return "", "", fmt.Errorf("stage %q is not waiting for approval", nodeLabelFor(run.Def, nodeID))
		}
	case workflow.DecideRevise:
		if nr.Status != workflow.StatusWaiting || (node != nil && node.Kind != workflow.KindHuman && node.Kind != workflow.KindReview) {
			return "", "", fmt.Errorf("stage %q is not waiting for a decision", nodeLabelFor(run.Def, nodeID))
		}
		if strings.TrimSpace(opts.text) == "" {
			return "", "", usageError("revise needs --text <note> (usage: %s)", workflowDecideUsage)
		}
		text = opts.text
	case workflow.DecideRetry:
		if nr.Status != workflow.StatusFailed {
			return "", "", fmt.Errorf("stage %q is %s, not failed", nodeLabelFor(run.Def, nodeID), nr.Status)
		}
	case workflow.DecidePick:
		if nr.Status != workflow.StatusWaiting {
			return "", "", fmt.Errorf("stage %q is %s, not waiting for a pick", nodeLabelFor(run.Def, nodeID), nr.Status)
		}
		candidates := workflowCompareCandidates(run, nodeID)
		if len(candidates) == 0 {
			return "", "", fmt.Errorf("compare stage %q has no candidates to pick", nodeLabelFor(run.Def, nodeID))
		}
		winner, err := matchWorkflowCandidate(candidates, opts.text)
		if err != nil {
			return "", "", err
		}
		text = winner
	}
	return nodeID, text, nil
}

// workflowHaltedNode is the node a decision lands on: the named stage, or the
// run's one halted stage. Empty in name mode when nothing matches.
func workflowHaltedNode(run *workflow.Run, nodeRef string) string {
	if strings.TrimSpace(nodeRef) != "" {
		for _, n := range workflowNodesInOrder(run.Def) {
			if n.ID == nodeRef || n.Key == nodeRef || strings.EqualFold(n.Label, nodeRef) {
				return n.ID
			}
		}
		return ""
	}
	if nr, id, ok := workflowHaltedStage(run); ok {
		_ = nr
		return id
	}
	return ""
}

func workflowStageList(run *workflow.Run) string {
	parts := make([]string, 0, len(run.Def.Nodes))
	for _, n := range workflowNodesInOrder(run.Def) {
		if nr := run.Nodes[n.ID]; nr != nil {
			parts = append(parts, fmt.Sprintf("%s=%s", nodeLabelFor(run.Def, n.ID), nr.Status))
		}
	}
	return strings.Join(parts, ", ")
}

// workflowCompareCandidates lists a compare node's candidate keys, as the
// desktop's run view offers them.
func workflowCompareCandidates(run *workflow.Run, nodeID string) []string {
	var out []string
	for _, e := range run.Def.Edges {
		if e.Revise || e.To != nodeID {
			continue
		}
		src := run.NodeDef(e.From)
		if src != nil && (src.Kind == workflow.KindImplement || src.Kind == workflow.KindCompare) {
			out = append(out, src.Key)
		}
	}
	return out
}

// matchWorkflowCandidate resolves a pick by candidate key or label.
func matchWorkflowCandidate(candidates []string, ref string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		return "", usageError("pick needs --text <candidate-key> (usage: %s)", workflowDecideUsage)
	}
	for _, c := range candidates {
		if c == ref || strings.EqualFold(c, ref) {
			return c, nil
		}
	}
	return "", fmt.Errorf("candidate %q is not one of: %s", ref, strings.Join(candidates, ", "))
}

// workflowScheduleOptions is the parsed `workflow schedule` invocation.
type workflowScheduleOptions struct {
	ref     string
	cron    string
	task    string
	inputs  map[string]string
	project string
	general bool
}

func parseWorkflowScheduleArgs(args []string) (workflowScheduleOptions, error) {
	opts := workflowScheduleOptions{inputs: map[string]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, _, _ := strings.Cut(arg, "=")
		switch {
		case arg == "--general":
			if opts.general {
				return opts, usageError("--general is given twice (usage: %s)", workflowScheduleUsage)
			}
			opts.general = true
		case flag == "--cron":
			value, next, err := usageFlagValue(args, i, "--cron")
			if err != nil {
				return opts, err
			}
			if opts.cron != "" {
				return opts, usageError("--cron is given twice (usage: %s)", workflowScheduleUsage)
			}
			opts.cron, i = strings.TrimSpace(value), next
		case flag == "--task":
			value, next, err := usageFlagValue(args, i, "--task")
			if err != nil {
				return opts, err
			}
			if opts.task != "" {
				return opts, usageError("--task is given twice (usage: %s)", workflowScheduleUsage)
			}
			opts.task, i = value, next
		case flag == "--input":
			value, next, err := usageFlagValue(args, i, "--input")
			if err != nil {
				return opts, err
			}
			name, input, ok := strings.Cut(value, "=")
			name = strings.TrimSpace(name)
			if !ok || name == "" {
				return opts, usageError("--input wants name=value, got %q", value)
			}
			if _, dup := opts.inputs[name]; dup {
				return opts, usageError("input %q is given twice", name)
			}
			opts.inputs[name], i = input, next
		case flag == "--project":
			value, next, err := usageFlagValue(args, i, "--project")
			if err != nil {
				return opts, err
			}
			opts.project, i = strings.TrimSpace(value), next
		case strings.HasPrefix(arg, "-"):
			return opts, usageError("unknown flag %q (usage: %s)", arg, workflowScheduleUsage)
		case opts.ref != "":
			return opts, usageError("usage: %s", workflowScheduleUsage)
		default:
			opts.ref = arg
		}
	}
	if opts.ref == "" || opts.cron == "" || strings.TrimSpace(opts.task) == "" {
		return opts, usageError("usage: %s", workflowScheduleUsage)
	}
	if opts.general && opts.project != "" {
		return opts, usageError("--general and --project cannot be combined (usage: %s)", workflowScheduleUsage)
	}
	return opts, nil
}

// runWorkflowSchedule saves a cron schedule for a workflow.
func runWorkflowSchedule(ctx context.Context, env *Env, args []string) error {
	opts, err := parseWorkflowScheduleArgs(args)
	if err != nil {
		return err
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	def, err := resolveWorkflowRef(ctx, c, opts.ref)
	if err != nil {
		return err
	}
	params := map[string]any{
		"workflowId": def.ID,
		"cron":       opts.cron,
		"task":       opts.task,
	}
	if len(opts.inputs) > 0 {
		params["inputs"] = opts.inputs
	}
	if opts.general {
		params["general"] = true
	} else {
		project, err := resolveRunProject(ctx, c, opts.project)
		if err != nil {
			return err
		}
		params["projectId"] = project.ID
	}
	var sc workflow.Schedule
	if err := c.Call(ctx, "workflow.schedule", params, &sc); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(sc)
	}
	fmt.Fprintf(env.Out, "scheduled %s (%q) on %q; next run %s\n", sc.ID, def.Name, sc.Cron, sc.NextAt.Format(time.RFC3339))
	return nil
}

// runWorkflowSchedules lists the saved workflow schedules.
func runWorkflowSchedules(ctx context.Context, env *Env, args []string) error {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			return usageError("unknown flag %q (usage: agenttunnel workflow schedules)", arg)
		}
	}
	if len(args) > 0 {
		return usageError("usage: agenttunnel workflow schedules")
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	var schedules []workflow.Schedule
	if err := c.Call(ctx, "workflow.schedules", nil, &schedules); err != nil {
		return err
	}
	if env.JSON {
		if schedules == nil {
			schedules = []workflow.Schedule{}
		}
		return env.PrintJSON(schedules)
	}
	if len(schedules) == 0 {
		fmt.Fprintln(env.Out, "no workflow schedules; add one with `agenttunnel workflow schedule <name-or-id> --cron <expr> --task <text>`")
		return nil
	}
	rows := make([][]string, 0, len(schedules))
	for _, sc := range schedules {
		next := "-"
		if !sc.NextAt.IsZero() {
			next = sc.NextAt.Format(time.RFC3339)
		}
		last := "-"
		if !sc.LastAt.IsZero() {
			last = relativeAgo(sc.LastAt, time.Now())
		}
		if sc.LastError != "" {
			last += " error"
		}
		rows = append(rows, []string{sc.ID, sc.WorkflowID, sc.Cron, next, last, firstLine(sc.Task)})
	}
	renderDockerTable(env.Out, []string{"SCHEDULE", "WORKFLOW", "CRON", "NEXT", "LAST", "TASK"}, rows)
	return nil
}

// runWorkflowUnschedule removes one schedule by id or unique prefix.
func runWorkflowUnschedule(ctx context.Context, env *Env, args []string) error {
	ref, err := oneWorkflowRef(args, "agenttunnel workflow unschedule <schedule-id>")
	if err != nil {
		return err
	}
	c, err := connectWorkflow(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	var schedules []workflow.Schedule
	if err := c.Call(ctx, "workflow.schedules", nil, &schedules); err != nil {
		return err
	}
	target, err := matchWorkflowSchedule(schedules, ref)
	if err != nil {
		return err
	}
	if err := c.Call(ctx, "workflow.unschedule", map[string]string{"scheduleId": target.ID}, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"ok": true, "id": target.ID})
	}
	fmt.Fprintf(env.Out, "unscheduled %s (%s on %q)\n", target.ID, target.WorkflowID, target.Cron)
	return nil
}

// matchWorkflowSchedule resolves a schedule reference by exact id or unique
// id prefix.
func matchWorkflowSchedule(schedules []workflow.Schedule, ref string) (workflow.Schedule, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return workflow.Schedule{}, usageError("schedule reference is empty")
	}
	for _, sc := range schedules {
		if sc.ID == ref {
			return sc, nil
		}
	}
	var matched []workflow.Schedule
	for _, sc := range schedules {
		if idPrefixMatches(sc.ID, ref) {
			matched = append(matched, sc)
		}
	}
	switch len(matched) {
	case 0:
		return workflow.Schedule{}, fmt.Errorf("no schedule matches %q; run `agenttunnel workflow schedules` to see them", ref)
	case 1:
		return matched[0], nil
	}
	labels := make([]string, 0, len(matched))
	for _, sc := range matched {
		labels = append(labels, fmt.Sprintf("%s (%s, %q)", sc.ID, sc.WorkflowID, sc.Cron))
	}
	return workflow.Schedule{}, fmt.Errorf("schedule reference %q is ambiguous; candidates: %s", ref, strings.Join(labels, ", "))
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
