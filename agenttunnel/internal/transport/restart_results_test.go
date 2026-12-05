package transport

import (
	"context"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
)

// A subagent a restart cut off leaves a result saying so, and the roster tells
// the lead to check its log before repeating the work. An agent that never
// started, and a lead, leave none.
func TestRestartLeavesInterruptedResultForRunningSubagents(t *testing.T) {
	ctx := context.Background()
	store := domain.NewMemoryStore()

	first := domain.NewEngine(store, nil)
	first.Start(ctx)
	for _, cmd := range []contracts.Command{
		{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1"},
		{ID: "m1", Type: contracts.CmdTurnStart, ThreadID: "t1", Text: "go"},
		{ID: "d1", Type: contracts.CmdTaskDispatch, ThreadID: "t1", Dispatch: &contracts.DispatchTask{AgentID: "lead", Name: "orchestrator", Role: contracts.RoleOrchestrator, Task: "go"}},
		{ID: "d2", Type: contracts.CmdTaskDispatch, ThreadID: "t1", Dispatch: &contracts.DispatchTask{AgentID: "a-run", Name: "builder", Role: contracts.RoleExecutor, ParentAgentID: "lead", Task: "build"}},
		{ID: "d3", Type: contracts.CmdTaskDispatch, ThreadID: "t1", Dispatch: &contracts.DispatchTask{AgentID: "a-wait", Name: "docs", Role: contracts.RoleExecutor, ParentAgentID: "lead", Task: "document"}},
		{ID: "s1", Type: contracts.CmdAgentStatusSet, ThreadID: "t1", Status: &contracts.AgentStatusChanged{AgentID: "lead", Status: contracts.AgentRunning}},
		{ID: "s2", Type: contracts.CmdAgentStatusSet, ThreadID: "t1", Status: &contracts.AgentStatusChanged{AgentID: "a-run", Status: contracts.AgentRunning}},
	} {
		if err := first.Dispatch(ctx, cmd); err != nil {
			t.Fatalf("dispatch %s: %v", cmd.Type, err)
		}
	}
	first.Close()

	second := domain.NewEngine(store, nil)
	second.Start(ctx)
	t.Cleanup(second.Close)
	runner := orchestrator.NewRunner(orchestrator.Deps{Engine: second, Logs: logstore.New(t.TempDir())})
	disp := NewDispatcher(DispatcherDeps{Engine: second, Runner: runner})
	// An earlier run of the same name left a result; the cut run replaces it.
	runner.Notebook("t1").Append("result_builder", "old result", "a-old")
	if err := disp.CancelStaleAgents(ctx); err != nil {
		t.Fatal(err)
	}

	nb := runner.Notebook("t1")
	got := nb.Get("result_builder")
	if len(got) != 1 || !strings.Contains(got[0].Value, "[interrupted:") || !strings.Contains(got[0].Value, "agent-logs") {
		t.Fatalf("result_builder = %+v, want one interrupted marker", got)
	}
	if len(nb.Get("result_docs")) != 0 || len(nb.Get("result_orchestrator")) != 0 {
		t.Fatalf("a pending subagent or the lead left a result: docs=%v lead=%v", nb.Get("result_docs"), nb.Get("result_orchestrator"))
	}
	st, err := second.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if v := st.Shared["result_builder"]; !strings.Contains(v, "[interrupted:") {
		t.Fatalf("shared result_builder = %q", v)
	}
	roster := runner.Roster(st)
	if !strings.Contains(roster, "daemon restarted; it may have been cut off mid-run") {
		t.Fatalf("roster lacks the check-before-repeating hint:\n%s", roster)
	}
}
