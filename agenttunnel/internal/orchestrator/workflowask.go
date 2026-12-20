package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// The workflow run's monitor: the agent asked questions while a run is in
// flight. A question is answered from a snapshot of the run taken the moment
// it was asked — the run's own progress plus each running stage's live thread
// — so the answer always speaks of the present. Like a side question, it
// writes no events or messages, takes no turn slot, and cannot dispatch work,
// so it never disturbs the run it watches. Follow-ups remember the run's
// earlier exchanges while the run is active: a finished run's questions start
// from the outcome, stale answers included.
const (
	wfAskTimeout       = 2 * time.Minute
	wfAskMaxQuestion   = 4000
	wfAskReportClip    = 1500
	wfAskStagesBudget  = 24 << 10
	wfAskAgentClip     = 2 << 10
	wfAskLiveBudget    = 8 << 10
	wfAskMaxExchanges  = 6
	wfAskHistoryBudget = 8 << 10
)

// wfAskSnapshot returns a copy of the run's remembered exchanges. A run that
// is no longer active drops them: the snapshot they belonged to stopped
// moving, and the run's outcome is the context now.
func (r *Runner) wfAskSnapshot(run *workflow.Run) []btwExchange {
	r.wfAskMu.Lock()
	defer r.wfAskMu.Unlock()
	if run.Status != workflow.RunActive {
		delete(r.wfAskSessions, run.ID)
		return nil
	}
	return append([]btwExchange(nil), r.wfAskSessions[run.ID]...)
}

// wfAskRecord keeps one answered exchange, at most wfAskMaxExchanges of
// them. The lock is never held across a model call.
func (r *Runner) wfAskRecord(run *workflow.Run, question, answer string) {
	if run.Status != workflow.RunActive {
		return
	}
	r.wfAskMu.Lock()
	defer r.wfAskMu.Unlock()
	s := append(r.wfAskSessions[run.ID], btwExchange{question: question, answer: answer})
	if len(s) > wfAskMaxExchanges {
		s = s[len(s)-wfAskMaxExchanges:]
	}
	r.wfAskSessions[run.ID] = s
}

// WorkflowAsk answers a question about a workflow run. run is a detached
// snapshot: the caller must hold no reference the runner might mutate. The
// agent it runs under is fresh and carries no tool environment, so the model
// cannot dispatch work or message the stages it watches.
func (r *Runner) WorkflowAsk(ctx context.Context, run *workflow.Run, question string) (string, error) {
	if run == nil {
		return "", errors.New("run is required")
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return "", errors.New("question is required")
	}
	if len(question) > wfAskMaxQuestion {
		question = clipHead(question, wfAskMaxQuestion)
	}
	history := r.wfAskSnapshot(run)

	if r.roles == nil || r.registry == nil {
		return "", errors.New("workflow questions are unavailable")
	}
	role, ok := r.roles.Get(contracts.RoleOrchestrator)
	if !ok {
		return "", errors.New("orchestrator role is missing")
	}
	threadID := contracts.ThreadID(run.ThreadID)
	harness, model, variant := r.roleRuntimeFor(ctx, threadID, role)
	if !r.harnessAllowed(harness) {
		return "", fmt.Errorf("harness %s is disabled", harness)
	}
	workdir := r.workdir()
	if threadID != "" {
		workdir = r.workdirFor(ctx, threadID)
	}

	ctx, cancel := context.WithTimeout(ctx, wfAskTimeout)
	defer cancel()

	agentID := contracts.AgentID("agent-wf-ask-" + r.nextID())
	spec := providers.SessionSpec{
		AgentID:  agentID,
		ThreadID: threadID,
		Role:     role.ID,
		Harness:  harness,
		Model:    model,
		Variant:  variant,
		Prompt:   r.buildWorkflowAskPrompt(ctx, run, history, question),
		Workdir:  workdir,
	}

	adapter, err := r.registry.NewAdapter(spec)
	if err != nil {
		return "", err
	}
	if err := adapter.Start(ctx, spec); err != nil {
		return "", err
	}
	events, err := adapter.Stream(ctx)
	if err != nil {
		return "", err
	}

	var text []string
	for ev := range events {
		if ev.Usage != nil && r.ledger != nil {
			// The ask has no thread of its own; the spend is ledger-only, like
			// the home-screen orchestrator's, so a question about a run that
			// shows on the user's thread is never billed to that thread.
			r.ledger.Record(contracts.AgentID("agent-orchestrator"), contracts.RoleOrchestrator, true, *ev.Usage)
		}
		if ev.Kind == contracts.LogText && strings.TrimSpace(ev.Text) != "" {
			text = append(text, ev.Text)
		}
	}
	_ = adapter.Wait(ctx)

	if err := ctx.Err(); err != nil {
		return "", err
	}
	answer := strings.TrimSpace(strings.Join(text, "\n"))
	if answer == "" {
		return "", errors.New("the workflow question got no answer")
	}
	r.wfAskRecord(run, question, answer)
	return answer, nil
}

// buildWorkflowAskPrompt snapshots the run: what it is running, where each
// stage stands, what the finished ones reported, what the running ones' agents
// are doing right now, and the earlier questions this run was asked. The
// sections are clipped so a long report or log keeps the prompt bounded.
func (r *Runner) buildWorkflowAskPrompt(ctx context.Context, run *workflow.Run, exchanges []btwExchange, question string) string {
	var b strings.Builder
	b.WriteString("You are the orchestrator of a workflow run: the agent that watches it and answers questions about it while it keeps moving. ")
	b.WriteString("The snapshot below was taken the moment the question was asked, and the run may have moved on since. ")
	b.WriteString("You cannot run tools, edit files, message agents, or dispatch work, so when the answer needs action, say what the user should do instead. Be brief.\n\n")

	fmt.Fprintf(&b, "Workflow: %s\n", run.Def.Name)
	fmt.Fprintf(&b, "Run %s is %s (started %s)\n", run.ID, run.Status, run.StartedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "Task: %s\n", run.Task)
	if inputs := wfAskInputs(run); inputs != "" {
		fmt.Fprintf(&b, "Inputs: %s\n", inputs)
	}

	b.WriteString("\nStages:\n")
	var stages strings.Builder
	for i := range run.Def.Nodes {
		n := &run.Def.Nodes[i]
		nr := run.Nodes[n.ID]
		if nr == nil || n.Kind == workflow.KindPrompt {
			continue
		}
		label := strings.TrimSpace(n.Label)
		if label == "" {
			label = n.Key
		}
		fmt.Fprintf(&stages, "- %s (%s): %s\n", label, n.Kind, nr.Status)
		if nr.Verdict != "" {
			fmt.Fprintf(&stages, "  verdict %s", nr.Verdict)
			if nr.Loops > 0 {
				fmt.Fprintf(&stages, " after %d revise passes", nr.Loops)
			}
			stages.WriteString("\n")
		}
		if nr.Winner != "" {
			fmt.Fprintf(&stages, "  winner %s\n", nr.Winner)
		}
		if nr.Note != "" {
			fmt.Fprintf(&stages, "  note: %s\n", nr.Note)
		}
		if len(nr.Vars) > 0 {
			var vars []string
			for _, name := range sortedVarNames(nr.Vars) {
				vars = append(vars, name+"="+nr.Vars[name])
			}
			fmt.Fprintf(&stages, "  vars: %s\n", strings.Join(vars, ", "))
		}
		if report := strings.TrimSpace(nr.Report); report != "" {
			fmt.Fprintf(&stages, "  report: %s\n", clipHead(report, wfAskReportClip))
		}
		if nr.Status == workflow.StatusRunning && nr.ThreadID != "" {
			stages.WriteString(r.wfAskLiveText(ctx, contracts.ThreadID(nr.ThreadID)))
		}
	}
	b.WriteString(clipTail(stages.String(), wfAskStagesBudget))

	if len(exchanges) > 0 {
		var prev strings.Builder
		for _, x := range exchanges {
			fmt.Fprintf(&prev, "Q: %s\nA: %s\n\n", x.question, x.answer)
		}
		b.WriteString("\nPrevious questions about this run:\n")
		// clipTail keeps the most recent exchanges when the history is long.
		b.WriteString(clipTail(prev.String(), wfAskHistoryBudget))
	}

	b.WriteString("\nQuestion:\n")
	b.WriteString(question)
	b.WriteString("\n")
	return b.String()
}

// wfAskInputs lists the run's resolved inputs in the order the workflow
// declares them, keeping the prompt stable. Inputs that resolved empty are
// left out.
func wfAskInputs(run *workflow.Run) string {
	var out []string
	for _, in := range run.Def.Inputs {
		if v := strings.TrimSpace(run.Inputs[in.Name]); v != "" {
			out = append(out, in.Name+"="+v)
		}
	}
	return strings.Join(out, ", ")
}

// wfAskLiveText is what a running stage's thread looks like right now: its
// title, its roster, and each agent's recent output. A thread that cannot be
// read shows as absent rather than failing the question.
func (r *Runner) wfAskLiveText(ctx context.Context, id contracts.ThreadID) string {
	st, err := r.engine.State(ctx, id)
	if err != nil || !st.Exists {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  live on thread %q (turn %d)\n", st.Title, st.Turn)
	if roster := r.Roster(st); roster != "" {
		fmt.Fprintf(&b, "  agents:\n%s", roster)
	} else {
		b.WriteString("  agents: (none)\n")
	}
	if r.logs != nil {
		entries := r.logs.Entries(st.ID)
		var output strings.Builder
		for _, aid := range st.AgentOrder {
			a := st.Agents[aid]
			if a.IsOrchestrator() {
				continue
			}
			var text strings.Builder
			for _, e := range entries {
				if e.AgentID == aid && e.Kind == contracts.LogText {
					text.WriteString(e.Text)
				}
			}
			if text.Len() == 0 {
				continue
			}
			fmt.Fprintf(&output, "  ## %s (%s)\n%s\n", a.Name, a.Status, clipTail(text.String(), wfAskAgentClip))
		}
		if output.Len() > 0 {
			b.WriteString("  recent agent output:\n")
			b.WriteString(clipTail(output.String(), wfAskLiveBudget))
		}
	}
	return b.String()
}

// sortedVarNames lists a var map's names, so a stage's vars read the same way
// in every prompt.
func sortedVarNames(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for name := range m {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
