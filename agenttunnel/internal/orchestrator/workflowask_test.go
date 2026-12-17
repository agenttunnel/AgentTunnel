package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// newWfAskRun is a run of a small workflow: design done with a report, build
// running on a thread, so a question has every kind of stage state to read.
func newWfAskRun(t *testing.T, stageThread contracts.ThreadID) *workflow.Run {
	t.Helper()
	def := workflow.Workflow{
		Name: "wf-test",
		Inputs: []workflow.Input{
			{Name: "repo"},
		},
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "{{task}}"},
			{ID: "design", Key: "design", Kind: workflow.KindDesign, Label: "Design"},
			{ID: "impl", Key: "impl", Kind: workflow.KindImplement, Label: "Build"},
		},
		Edges: []workflow.Edge{{From: "p", To: "design"}, {From: "design", To: "impl"}},
	}
	run, err := workflow.NewRun(def, "run-1", "", false, "ship the parser fix", map[string]string{"repo": "at"}, time.Unix(0, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	run.ThreadID = string(stageThread)
	design := run.Nodes["design"]
	design.Status = workflow.StatusDone
	design.Report = "the design picks a recursive parser"
	design.Vars = map[string]string{"risk": "low"}
	impl := run.Nodes["impl"]
	impl.Status = workflow.StatusRunning
	impl.ThreadID = string(stageThread)
	return run
}

func TestWorkflowAskAnswersFromRunSnapshot(t *testing.T) {
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	r, eng, ctx := newBtwHarness(t, btwScript(promptFile))
	appendUserMessage(t, r, "t1", "build it now")
	run := newWfAskRun(t, "t1")

	before, _ := eng.State(ctx, "t1")
	answer, err := r.WorkflowAsk(ctx, run, "what is the blocker?")
	if err != nil {
		t.Fatalf("WorkflowAsk: %v", err)
	}
	if answer != "ANSWER" {
		t.Fatalf("answer = %q, want ANSWER", answer)
	}

	// A question records nothing: no turn, message or agent on any thread.
	after, _ := eng.State(ctx, "t1")
	if after.Turn != before.Turn || len(after.Messages) != len(before.Messages) || len(after.Agents) != len(before.Agents) {
		t.Fatalf("ask left a trace on the stage thread: %+v", after)
	}

	promptBytes, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatal(err)
	}
	prompt := string(promptBytes)
	for _, want := range []string{
		"wf-test", "ship the parser fix", "Inputs: repo=at",
		"Design (design): done", "the design picks a recursive parser", "risk=low",
		"Build (implement): running", "live on thread",
		"Question:", "what is the blocker?",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestWorkflowAskShowsRunningAgents(t *testing.T) {
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	r, eng, ctx := newBtwHarness(t, btwScript(promptFile))
	schedDispatch(t, eng, ctx, contracts.Command{
		ID: "d", Type: contracts.CmdTaskDispatch, ThreadID: "t1",
		// A parent makes it a subagent: a parentless agent is the thread's own
		// orchestrator, which the roster leaves out.
		Dispatch: &contracts.DispatchTask{AgentID: "agent-t1-1", ParentAgentID: "agent-x", Name: "work", Role: contracts.RoleExecutor, Task: "run"},
	})
	schedDispatch(t, eng, ctx, contracts.Command{
		ID: "s", Type: contracts.CmdAgentStatusSet, ThreadID: "t1",
		Status: &contracts.AgentStatusChanged{AgentID: "agent-t1-1", Status: contracts.AgentRunning},
	})
	if err := r.logs.Append("t1", contracts.LogEntry{AgentID: "agent-t1-1", Kind: contracts.LogText, Text: "halfway through the lexer"}); err != nil {
		t.Fatal(err)
	}

	run := newWfAskRun(t, "t1")
	if _, err := r.WorkflowAsk(ctx, run, "where is the build?"); err != nil {
		t.Fatalf("WorkflowAsk: %v", err)
	}
	promptBytes, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatal(err)
	}
	prompt := string(promptBytes)
	for _, want := range []string{"work", "halfway through the lexer", "running"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestWorkflowAskStaysPerRun(t *testing.T) {
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	// The script truncates the file per call, so it holds the latest prompt.
	r, _, ctx := newBtwHarness(t, btwScript(promptFile))
	one, two := newWfAskRun(t, "t1"), newWfAskRun(t, "t1")
	one.ID, two.ID = "run-1", "run-2"

	if _, err := r.WorkflowAsk(ctx, one, "run one question"); err != nil {
		t.Fatalf("one: %v", err)
	}
	if _, err := r.WorkflowAsk(ctx, two, "run two question"); err != nil {
		t.Fatalf("two: %v", err)
	}
	prompt, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(prompt), "run two question") {
		t.Fatalf("prompt lacks its own run's question:\n%s", prompt)
	}
	if strings.Contains(string(prompt), "run one question") {
		t.Fatalf("prompt leaked another run's exchange:\n%s", prompt)
	}
}

func TestWorkflowAskFollowUpCarriesExchanges(t *testing.T) {
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	r, _, ctx := newBtwHarness(t, btwScript(promptFile))
	run := newWfAskRun(t, "t1")

	if _, err := r.WorkflowAsk(ctx, run, "what is the blocker?"); err != nil {
		t.Fatalf("first ask: %v", err)
	}
	if _, err := r.WorkflowAsk(ctx, run, "and when does it land?"); err != nil {
		t.Fatalf("second ask: %v", err)
	}
	promptBytes, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatal(err)
	}
	prompt := string(promptBytes)
	for _, want := range []string{"Previous questions about this run:", "Q: what is the blocker?", "A: ANSWER", "and when does it land?"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestWorkflowAskDropsHistoryWhenRunEnds(t *testing.T) {
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	r, _, ctx := newBtwHarness(t, btwScript(promptFile))
	run := newWfAskRun(t, "t1")

	if _, err := r.WorkflowAsk(ctx, run, "what is the blocker?"); err != nil {
		t.Fatalf("first ask: %v", err)
	}
	workflow.Stop(run)
	if _, err := r.WorkflowAsk(ctx, run, "how did it end?"); err != nil {
		t.Fatalf("second ask: %v", err)
	}
	promptBytes, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatal(err)
	}
	prompt := string(promptBytes)
	if !strings.Contains(prompt, "how did it end?") {
		t.Fatalf("prompt lacks the new question:\n%s", prompt)
	}
	if strings.Contains(prompt, "what is the blocker?") {
		t.Fatalf("prompt kept the finished run's exchanges:\n%s", prompt)
	}
}

func TestWorkflowAskRejectsBadInput(t *testing.T) {
	r, _, ctx := newBtwHarness(t, `true`)
	// The fixtures' sh scripts run without a registry in a blank runner? they
	// do have one; reuse it.
	if _, err := r.WorkflowAsk(ctx, newWfAskRun(t, "t1"), "  "); err == nil || !strings.Contains(err.Error(), "question is required") {
		t.Fatalf("blank question err = %v, want question is required", err)
	}
	if _, err := r.WorkflowAsk(ctx, nil, "what?"); err == nil || !strings.Contains(err.Error(), "run is required") {
		t.Fatalf("nil run err = %v, want run is required", err)
	}
}
