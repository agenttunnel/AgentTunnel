package domain

import (
	"context"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A lead's harness session is an event: it survives a restart's replay, and a
// later turn's re-dispatch of the same lead keeps it, because the lead runs again
// under the same id. The session records the harness, model and static prompt
// fingerprint of the run that produced it.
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

	observed := contracts.AgentSessionObserved{AgentID: lead.AgentID, Session: "11111111-2222-4333-8444-555555555555", Harness: contracts.HarnessClaude, Model: "m", StaticHash: "fp"}
	mustDispatch(t, e, ctx, contracts.Command{ID: "c3", Type: contracts.CmdAgentSessionObserve, ThreadID: "t1", SessionObserved: &observed})
	// A repeat of the same run's session is dropped by the decider, not re-recorded.
	mustDispatch(t, e, ctx, contracts.Command{ID: "c4", Type: contracts.CmdAgentSessionObserve, ThreadID: "t1", SessionObserved: &observed})
	// The next turn dispatches the lead again under the same id.
	mustDispatch(t, e, ctx, contracts.Command{ID: "c5", Type: contracts.CmdTaskDispatch, ThreadID: "t1", Dispatch: &lead})

	assertLeadSession := func(where string, st *ThreadState) {
		t.Helper()
		a := st.Agents[lead.AgentID]
		if a.HarnessSession != observed.Session || a.SessionHarness != contracts.HarnessClaude || a.SessionModel != "m" || a.SessionStaticHash != "fp" {
			t.Fatalf("%s: session = %q on %s/%s (%s), want %q on claude/m (fp)", where, a.HarnessSession, a.SessionHarness, a.SessionModel, a.SessionStaticHash, observed.Session)
		}
	}
	st, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	assertLeadSession("after re-dispatch", st)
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
	assertLeadSession("replayed", st2)
}

// A session for an agent the thread never dispatched is refused, and a run that
// reports no id records nothing.
func TestAgentSessionRejectsUnknownAgent(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(NewMemoryStore(), nil)
	e.Start(ctx)
	t.Cleanup(e.Close)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1"})

	err := e.Dispatch(ctx, contracts.Command{ID: "c2", Type: contracts.CmdAgentSessionObserve, ThreadID: "t1",
		SessionObserved: &contracts.AgentSessionObserved{AgentID: "ghost", Session: "ses_1", Harness: contracts.HarnessOpenCode}})
	if err == nil {
		t.Fatal("a session for an undispatched agent should be refused")
	}
	mustDispatch(t, e, ctx, contracts.Command{ID: "c3", Type: contracts.CmdTaskDispatch, ThreadID: "t1",
		Dispatch: &contracts.DispatchTask{AgentID: "agent-solo", Name: "solo", Role: contracts.RoleExecutor, Task: "t", Harness: contracts.HarnessOpenCode}})
	mustDispatch(t, e, ctx, contracts.Command{ID: "c4", Type: contracts.CmdAgentSessionObserve, ThreadID: "t1",
		SessionObserved: &contracts.AgentSessionObserved{AgentID: "agent-solo", Session: "", Harness: contracts.HarnessOpenCode}})
	st, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Agents["agent-solo"].HarnessSession; got != "" {
		t.Fatalf("a run that reports no id recorded %q", got)
	}
}

// TestObservedSessionTracksLatestRun checks that an agent keeps the harness
// session of its latest run, that a repeated id is not a new event, and that
// an observation for an unknown agent is refused.
func TestObservedSessionTracksLatestRun(t *testing.T) {
	e, ctx := newTestEngine(t)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c-s1", Type: contracts.CmdThreadCreate, ThreadID: "s1"})
	dispatchOn(t, e, "s1", "agent-solo", "", contracts.HarnessClaude)

	observe := func(agent, session string) error {
		return e.Dispatch(ctx, contracts.Command{
			ID: "ss-" + agent + session, Type: contracts.CmdAgentSessionObserve, ThreadID: "s1",
			SessionObserved: &contracts.AgentSessionObserved{AgentID: contracts.AgentID(agent), Session: session},
		})
	}
	mustDispatch(t, e, ctx, contracts.Command{
		ID: "ss-first", Type: contracts.CmdAgentSessionObserve, ThreadID: "s1",
		SessionObserved: &contracts.AgentSessionObserved{AgentID: "agent-solo", Session: "run-1"},
	})
	if err := observe("agent-solo", "run-1"); err != nil {
		t.Fatalf("repeat observe: %v", err)
	}
	if err := observe("agent-ghost", "run-1"); err == nil {
		t.Fatal("observing an unknown agent should be refused")
	}

	st, err := e.State(ctx, "s1")
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if got := st.Agents["agent-solo"].HarnessSession; got != "run-1" {
		t.Fatalf("HarnessSession = %q, want run-1", got)
	}

	mustDispatch(t, e, ctx, contracts.Command{
		ID: "ss-second", Type: contracts.CmdAgentSessionObserve, ThreadID: "s1",
		SessionObserved: &contracts.AgentSessionObserved{AgentID: "agent-solo", Session: "run-2"},
	})
	st, err = e.State(ctx, "s1")
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if got := st.Agents["agent-solo"].HarnessSession; got != "run-2" {
		t.Fatalf("HarnessSession after a new run = %q, want run-2", got)
	}
}
