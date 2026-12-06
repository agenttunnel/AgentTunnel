package domain

import (
	"context"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// Each turn keeps when every agent ran, including a lead dispatched again each
// turn and a subagent that outlives the turn that dispatched it.
func TestAgentRunsAreTrackedPerTurn(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(NewMemoryStore(), nil)
	var now time.Time
	e.SetClock(func() time.Time { return now })
	e.Start(ctx)
	t.Cleanup(e.Close)

	at := func(sec int) time.Time { return time.Unix(int64(sec), 0).UTC() }
	dispatch := func(id, parent string, role contracts.RoleID, sec int) {
		now = at(sec)
		mustDispatch(t, e, ctx, contracts.Command{
			ID:       "d-" + id + "-" + now.String(),
			Type:     contracts.CmdTaskDispatch,
			ThreadID: "t1",
			Dispatch: &contracts.DispatchTask{
				AgentID:       contracts.AgentID(id),
				ParentAgentID: contracts.AgentID(parent),
				Role:          role,
				Task:          "work",
			},
		})
	}
	finish := func(id string, status contracts.AgentStatus, sec int) {
		now = at(sec)
		mustDispatch(t, e, ctx, contracts.Command{
			ID:       "s-" + id + "-" + now.String(),
			Type:     contracts.CmdAgentStatusSet,
			ThreadID: "t1",
			Status:   &contracts.AgentStatusChanged{AgentID: contracts.AgentID(id), Status: status},
		})
	}
	turn := func(id string, sec int) {
		now = at(sec)
		mustDispatch(t, e, ctx, contracts.Command{ID: id, Type: contracts.CmdTurnStart, ThreadID: "t1", Text: id})
	}

	now = at(1)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1"})

	// Turn 1: the lead runs two subagents; exec-c is still running when turn 2 opens.
	turn("m1", 100)
	dispatch("orch", "", contracts.RoleOrchestrator, 100)
	dispatch("exec-a", "orch", contracts.RoleExecutor, 110)
	dispatch("exec-c", "orch", contracts.RoleExecutor, 110)
	finish("exec-a", contracts.AgentSucceeded, 130)
	finish("orch", contracts.AgentSucceeded, 140)

	// Turn 2: the lead is dispatched again under the same id.
	turn("m2", 200)
	dispatch("orch", "", contracts.RoleOrchestrator, 200)
	dispatch("exec-b", "orch", contracts.RoleExecutor, 210)
	finish("exec-b", contracts.AgentFailed, 260)
	finish("exec-c", contracts.AgentSucceeded, 250)

	state, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	byTurn := map[int]TurnUsage{}
	for _, tu := range state.Turns {
		byTurn[tu.Turn] = tu
	}

	want := map[int]map[contracts.AgentID]AgentRun{
		1: {
			"orch":   {StartedAt: at(100), EndedAt: at(140)},
			"exec-a": {StartedAt: at(110), EndedAt: at(130)},
			"exec-c": {StartedAt: at(110), EndedAt: at(250)},
		},
		2: {
			"orch":   {StartedAt: at(200)},
			"exec-b": {StartedAt: at(210), EndedAt: at(260)},
		},
	}
	for n, runs := range want {
		got := byTurn[n].Runs
		if len(got) != len(runs) {
			t.Errorf("turn %d runs = %+v, want %d agents", n, got, len(runs))
		}
		for id, w := range runs {
			g, ok := got[id]
			if !ok {
				t.Errorf("turn %d has no run for %s", n, id)
				continue
			}
			if !g.StartedAt.Equal(w.StartedAt) || !g.EndedAt.Equal(w.EndedAt) {
				t.Errorf("turn %d %s = %+v, want %+v", n, id, g, w)
			}
		}
	}

	// Snapshots must not share the per-turn run maps.
	clone := state.Clone()
	clone.Turns[0].Runs["orch"] = AgentRun{}
	again, _ := e.State(ctx, "t1")
	if again.Turns[0].Runs["orch"].EndedAt.IsZero() {
		t.Fatal("clone shares per-turn run maps with the read model")
	}
}
