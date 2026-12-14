package transport

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/autopilot"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// gateWorkflow is design → autopilot decision → build.
func gateWorkflow() workflow.Workflow {
	oc := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	return workflow.Workflow{
		Name: "gated",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "{{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design", Runtimes: oc},
			{ID: "g", Key: "gate", Kind: workflow.KindAutopilot, Label: "Gate", Criteria: "Continue only if the design picks a cache"},
			{ID: "i", Key: "build", Kind: workflow.KindImplement, Label: "Build", Runtimes: oc, Instructions: "ROLE:IMPLEMENT"},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}, {From: "d", To: "g"}, {From: "g", To: "i"}},
	}
}

// The decision model reads the design and the user's rule; its continue starts
// the build, stacked on the design the gate passed through.
func TestWorkflowAutopilotDecisionContinuesTheRun(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(workflowScript(t.TempDir()))
	store := openWorkflowStore(t)
	f.disp.workflows = store
	var mu sync.Mutex
	var asked string
	f.disp.wf.ask = func(_ context.Context, state string, qs map[string]autopilot.Question) (map[string]autopilot.Answer, error) {
		mu.Lock()
		asked = state + "\n" + qs["decision"].Instructions
		mu.Unlock()
		return map[string]autopilot.Answer{"decision": {Choice: workflow.OptionContinue, Confidence: 0.9}}, nil
	}
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: gateWorkflow(), ProjectID: f.projectID, Task: "speed up search"})
	if err != nil {
		t.Fatalf("WorkflowBegin: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	if g := done.Nodes["g"]; g.Verdict != workflow.OptionContinue || !strings.Contains(g.Note, "90% sure") {
		t.Fatalf("gate = %+v", g)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"speed up search", "The design: a cache.", "Continue only if the design picks a cache"} {
		if !strings.Contains(asked, want) {
			t.Fatalf("the decision model was not shown %q:\n%s", want, asked)
		}
	}
	if build := f.state(contracts.ThreadID(done.Nodes["i"].ThreadID)); build.PipelineFrom != contracts.ThreadID(done.Nodes["d"].ThreadID) {
		t.Fatalf("the build stacks on %q, want the design", build.PipelineFrom)
	}
}

// A decision model that cannot answer leaves the decision to a human, whose
// stop skips the build and ends the run.
func TestWorkflowAutopilotFailureWaitsForAHuman(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(workflowScript(t.TempDir()))
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.wf.ask = func(context.Context, string, map[string]autopilot.Question) (map[string]autopilot.Answer, error) {
		return nil, errors.New("decision server: connection refused")
	}
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: gateWorkflow(), ProjectID: f.projectID, Task: "speed up search"})
	if err != nil {
		t.Fatalf("WorkflowBegin: %v", err)
	}
	waiting := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Nodes["g"].Status == workflow.StatusWaiting })
	if !strings.Contains(waiting.Nodes["g"].Note, "connection refused") {
		t.Fatalf("gate note = %q", waiting.Nodes["g"].Note)
	}
	if _, err := f.disp.WorkflowDecide(ctx, run.ID, "g", workflow.Decision{Action: workflow.DecidePick, Text: workflow.OptionStop}); err != nil {
		t.Fatalf("pick stop: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	if done.Nodes["i"].Status != workflow.StatusSkipped || done.Nodes["i"].ThreadID != "" {
		t.Fatalf("build = %+v, want skipped without a thread", done.Nodes["i"])
	}
}
