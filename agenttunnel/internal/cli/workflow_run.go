package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
	"golang.org/x/term"
)

// `agenttunnel workflow run` starts a run and follows it across its stages:
// each stage's thread is streamed like `agenttunnel run --follow` does, with a
// status line when a stage settles. The exit code carries the outcome: only a
// run that finishes fulfills the task it was given.

const workflowRunUsage = "agenttunnel workflow run <name-or-id> [--task <text>] [--input name=value]... [--project <id|path|name>]"

// workflowFollowPoll refreshes the run while following. Stage transitions are
// event-driven (workflow.changed frames); this only catches a daemon whose
// change notification was missed, so a run never silently hangs.
const workflowFollowPoll = 2 * time.Second

// workflowRunOptions is the parsed `agenttunnel workflow run` invocation.
type workflowRunOptions struct {
	ref     string
	task    string
	inputs  map[string]string
	project string
	// pollEvery overrides workflowFollowPoll in tests, so the follow loop is
	// driven by the fake daemon's replies, never by timers firing.
	pollEvery time.Duration
}

// workflowStdin and workflowStdinTerminal are the seams the task prompt reads
// through; tests swap them for a pipe and a fixed answer.
var (
	workflowStdin         io.Reader = os.Stdin
	workflowStdinTerminal           = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
)

func parseWorkflowRunArgs(args []string) (workflowRunOptions, error) {
	opts := workflowRunOptions{inputs: map[string]string{}}
	taskSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, _, _ := strings.Cut(arg, "=")
		switch {
		case flag == "--task":
			value, next, err := usageFlagValue(args, i, "--task")
			if err != nil {
				return opts, err
			}
			if taskSet {
				return opts, usageError("name the task once (usage: %s)", workflowRunUsage)
			}
			opts.task, i, taskSet = strings.TrimSpace(value), next, true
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
			return opts, usageError("unknown flag %q (usage: %s)", arg, workflowRunUsage)
		case opts.ref != "":
			return opts, usageError("agenttunnel workflow run takes one workflow name or id (usage: %s)", workflowRunUsage)
		default:
			opts.ref = arg
		}
	}
	if opts.ref == "" {
		return opts, usageError("agenttunnel workflow run requires a workflow name or id (usage: %s)", workflowRunUsage)
	}
	return opts, nil
}

func runWorkflowRun(ctx context.Context, env *Env, args []string) error {
	opts, err := parseWorkflowRunArgs(args)
	if err != nil {
		return err
	}
	if env.JSON {
		return usageError("agenttunnel workflow run streams progress as plain text; --json is not supported")
	}
	if opts.task == "" {
		opts.task, err = readWorkflowTask(env)
		if err != nil {
			return err
		}
	}

	c, _, err := env.Connect(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetReadLimit(workflowReadLimit)

	var defs []workflow.Workflow
	if err := c.Call(ctx, "workflow.list", nil, &defs); err != nil {
		return err
	}
	def, err := matchWorkflow(defs, opts.ref)
	if err != nil {
		return err
	}
	project, err := resolveRunProject(ctx, c, opts.project)
	if err != nil {
		return err
	}

	var run workflow.Run
	if err := c.Call(ctx, "workflow.run", workflowRunParams{
		WorkflowID: def.ID, ProjectID: project.ID, Task: opts.task, Inputs: opts.inputs,
	}, &run); err != nil {
		return err
	}

	printWorkflowRunStarted(env, &run, projectLabel(project))
	followCtx, stop := withInterrupt(ctx)
	defer stop()
	return followWorkflowRun(followCtx, env, c, run.ID, opts)
}

// workflowRunParams is the workflow.run request. Structs rather than maps so a
// test can assert exactly what the CLI asked the daemon for.
type workflowRunParams struct {
	WorkflowID string            `json:"workflowId"`
	ProjectID  string            `json:"projectId"`
	Task       string            `json:"task"`
	Inputs     map[string]string `json:"inputs,omitempty"`
}

// readWorkflowTask fills the task from the terminal when --task is omitted.
// Without a terminal there is nothing to prompt on, so the run is refused
// rather than started with an empty task.
func readWorkflowTask(env *Env) (string, error) {
	if !workflowStdinTerminal() {
		return "", usageError("agenttunnel workflow run requires --task when stdin is not a terminal (usage: %s)", workflowRunUsage)
	}
	fmt.Fprintln(env.Err, "Type the task for the run, then press Ctrl-D to start:")
	data, err := io.ReadAll(workflowStdin)
	if err != nil {
		return "", err
	}
	task := strings.TrimSpace(string(data))
	if task == "" {
		return "", usageError("agenttunnel workflow run requires a --task or a task typed at the prompt")
	}
	return task, nil
}

// printWorkflowRunStarted is the receipt before the stages stream: what
// started, where, and with what task.
func printWorkflowRunStarted(env *Env, run *workflow.Run, project string) {
	fmt.Fprintf(env.Out, "run %s  %q  project %s\n", run.ID, run.Def.Name, project)
	fmt.Fprintf(env.Out, "task: %s\n", firstLine(run.Task))
}

// followWorkflowRun streams a run to its end. It is level-triggered on
// workflow.runGet: a missed change notification costs latency, never a stuck
// run. Each running stage's thread is followed until its turn ends, and a
// stage visited again (a revision) is followed again — its node turn moved.
func followWorkflowRun(ctx context.Context, env *Env, c *Client, runID string, opts workflowRunOptions) error {
	printed := map[string]string{} // node id -> status already printed
	streamed := map[string]int{}   // node id -> node turn already streamed
	poll := workflowFollowPoll
	if opts.pollEvery > 0 {
		poll = opts.pollEvery
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	events := c.Events()

	for {
		if ctx.Err() != nil {
			return workflowInterrupted(env, runID)
		}
		run, err := fetchWorkflowRun(ctx, c, runID)
		if err != nil {
			if ctx.Err() != nil {
				return workflowInterrupted(env, runID)
			}
			return fmt.Errorf("workflow.runGet %s: %w", runID, err)
		}
		printWorkflowStageStatuses(env, run, printed)

		if run.Status != workflow.RunActive {
			return workflowRunExit(env, run)
		}
		if nr, id, ok := workflowRunningStage(run); ok && nr.ThreadID != "" && streamed[id] != nr.Turn {
			streamed[id] = nr.Turn
			label := workflowStageLabel(run, id)
			fmt.Fprintf(env.Out, "\n%s — thread %s\n", label, nr.ThreadID)
			if err := streamLogs(ctx, env, c, threadListRow{ID: nr.ThreadID, Title: label}, followOptions{
				lines: 20, follow: true, requireActivity: true,
				pollEvery: opts.pollEvery, startGrace: opts.pollEvery,
			}); err != nil && ctx.Err() == nil && !isExitFailure(err) {
				// A transport failure ends the follow; the turn's own
				// failure does not, because the run behind it has the fuller
				// story and will be re-read on the next pass.
				return err
			}
			if ctx.Err() != nil {
				return workflowInterrupted(env, runID)
			}
			// The stage's turn is over; the runner may need a beat to move the
			// run on, so fall through to the wait below rather than spin.
		} else {
			if nr, id, ok := workflowHaltedStage(run); ok {
				return workflowHaltedExit(env, run, nr, id)
			}
			select {
			case <-ctx.Done():
				return workflowInterrupted(env, runID)
			case <-ticker.C:
			case _, open := <-events:
				// Any frame will do: the run is re-read either way, so a
				// thread event is as good as a workflow.changed one.
				if !open {
					events = nil
				}
			}
		}
	}
}

// workflowRunningStage is the first node whose turn is in flight, in canvas
// order, or false when the run has nothing running.
func workflowRunningStage(run *workflow.Run) (*workflow.NodeRun, string, bool) {
	for _, n := range workflowNodesInOrder(run.Def) {
		if nr := run.Nodes[n.ID]; nr != nil && nr.Status == workflow.StatusRunning {
			return nr, n.ID, true
		}
	}
	return nil, "", false
}

// workflowHaltedStage is the node that stopped an active run in its tracks: a
// failed stage awaiting retry or stop, or a gate awaiting a decision.
func workflowHaltedStage(run *workflow.Run) (*workflow.NodeRun, string, bool) {
	for _, n := range workflowNodesInOrder(run.Def) {
		nr := run.Nodes[n.ID]
		if nr == nil {
			continue
		}
		if nr.Status == workflow.StatusFailed || nr.Status == workflow.StatusWaiting {
			return nr, n.ID, true
		}
	}
	return nil, "", false
}

// printWorkflowStageStatuses prints one line per status change, in canvas
// order: what settled since the last look. The prompt node is the task, not a
// stage; it has no life of its own to report.
func printWorkflowStageStatuses(env *Env, run *workflow.Run, printed map[string]string) {
	for _, n := range workflowNodesInOrder(run.Def) {
		if n.Kind == workflow.KindPrompt {
			continue
		}
		nr := run.Nodes[n.ID]
		if nr == nil || printed[n.ID] == string(nr.Status) {
			continue
		}
		printed[n.ID] = string(nr.Status)
		if nr.Status == workflow.StatusPending {
			continue
		}
		line := fmt.Sprintf("%s: %s", workflowStageLabel(run, n.ID), nr.Status)
		if nr.Note != "" {
			line += " — " + nr.Note
		}
		fmt.Fprintln(env.Out, line)
	}
}

// workflowStageLabel names a run's node for output.
func workflowStageLabel(run *workflow.Run, id string) string {
	return nodeLabelFor(run.Def, id)
}

// workflowRunExit is the end of a run no longer active.
func workflowRunExit(env *Env, run *workflow.Run) error {
	switch run.Status {
	case workflow.RunDone:
		fmt.Fprintf(env.Out, "\nrun %s done\n", run.ID)
		return nil
	default:
		fmt.Fprintf(env.Out, "\nrun %s was %s\n", run.ID, run.Status)
		return failure()
	}
}

// workflowHaltedExit reports a run the shell cannot finish on its own and
// points at the two things that can move it.
func workflowHaltedExit(env *Env, run *workflow.Run, node *workflow.NodeRun, nodeID string) error {
	label := workflowStageLabel(run, nodeID)
	switch node.Status {
	case workflow.StatusFailed:
		fmt.Fprintf(env.Err, "agenttunnel: stage %q failed: %s\n", label, firstLine(node.Note))
	default:
		fmt.Fprintf(env.Err, "agenttunnel: run %s is waiting at %q for a decision: %s\n", run.ID, label, firstLine(node.Note))
	}
	fmt.Fprintf(env.Err, "decide it here, in the TUI, or in the desktop app; or stop the run: agenttunnel workflow stop %s\n", run.ID)
	return failure()
}

// workflowInterrupted is Ctrl-C during a follow: the run is not ours to stop.
func workflowInterrupted(env *Env, runID string) error {
	fmt.Fprintf(env.Err, "agenttunnel: interrupted; run %s keeps running\n", runID)
	fmt.Fprintf(env.Err, "list its stages with `agenttunnel workflow runs`, or watch it in the desktop app\n")
	return failure()
}

// isExitFailure reports whether err is one a command already turned into its
// outcome (a failed or never-started turn), rather than a failure to talk to
// the daemon.
func isExitFailure(err error) bool {
	var ee exitError
	return errors.As(err, &ee)
}
