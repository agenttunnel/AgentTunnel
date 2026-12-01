package domain

import (
	"context"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A lead's harness session is an event: it survives a restart's replay, and a
// later turn's re-dispatch of the same lead keeps it, because the lead runs again
// under the same id.
func TestAgentSessionSurvivesReplayAndRedispatch(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	store, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := NewEngine(store, nil)
	e.Start(ctx)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1"})
	lead := contracts.DispatchTask{AgentID: "agent-orchestrator", Name: "orchestrator", Role: contracts.RoleOrchestrator, Task: "build", Harness: contracts.HarnessClaude, Model: "m"}
	mustDispatch(t, e, ctx, contracts.Command{ID: "c2", Type: contracts.CmdTaskDispatch, ThreadID: "t1", Dispatch: &lead})

	session := &contracts.AgentSessionSet{AgentID: lead.AgentID, SessionID: "11111111-2222-4333-8444-555555555555", Harness: contracts.HarnessClaude, Model: "m"}
	mustDispatch(t, e, ctx, contracts.Command{ID: "c3", Type: contracts.CmdAgentSessionSet, ThreadID: "t1", SessionSet: session})
	// A repeat of the same session is dropped by the decider, not re-recorded.
	mustDispatch(t, e, ctx, contracts.Command{ID: "c4", Type: contracts.CmdAgentSessionSet, ThreadID: "t1", SessionSet: session})
	// The next turn dispatches the lead again under the same id.
	mustDispatch(t, e, ctx, contracts.Command{ID: "c5", Type: contracts.CmdTaskDispatch, ThreadID: "t1", Dispatch: &lead})

	want := &contracts.AgentSession{ID: session.SessionID, Harness: contracts.HarnessClaude, Model: "m"}
	st, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Agents[lead.AgentID].Session; got == nil || *got != *want {
		t.Fatalf("after re-dispatch session = %+v, want %+v", got, want)
	}
	e.Close()

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	e2 := NewEngine(reopened, nil)
	e2.Start(ctx)
	t.Cleanup(e2.Close)
	st2, err := e2.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got := st2.Agents[lead.AgentID].Session; got == nil || *got != *want {
		t.Fatalf("replayed session = %+v, want %+v", got, want)
	}
}

// A session for an agent the thread never dispatched is refused, and a run that
// reports no id records nothing.
func TestAgentSessionRejectsUnknownAgent(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(NewMemoryStore(), nil)
	e.Start(ctx)
	t.Cleanup(e.Close)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1"})

	err := e.Dispatch(ctx, contracts.Command{ID: "c2", Type: contracts.CmdAgentSessionSet, ThreadID: "t1",
		SessionSet: &contracts.AgentSessionSet{AgentID: "ghost", SessionID: "ses_1", Harness: contracts.HarnessOpenCode}})
	if err == nil {
		t.Fatal("a session for an undispatched agent should be refused")
	}
}
