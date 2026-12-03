package domain

import (
	"errors"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func setPlanRuntimes(s *ThreadState, rts ...contracts.LeadRuntime) ([]contracts.EventPayload, error) {
	return Decide(contracts.Command{
		Type: contracts.CmdPlanRuntimeSet, ThreadID: "t1",
		PlanRuntime: &contracts.PlanRuntimeSet{Runtimes: rts},
	}, s)
}

func project(t *testing.T, s *ThreadState, evs []contracts.EventPayload) {
	t.Helper()
	for _, ev := range evs {
		if err := Project(s, contracts.Event{Payload: ev}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDecidePlanRuntimeSetAndClear(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	claude := contracts.LeadRuntime{Harness: contracts.HarnessClaude, Model: "m", Variant: "high"}
	codex := contracts.LeadRuntime{Harness: contracts.HarnessCodex}

	evs, err := setPlanRuntimes(s, claude, codex)
	if err != nil {
		t.Fatalf("setting a two-planner panel: %v", err)
	}
	project(t, s, evs)
	if !s.Planning() || len(s.PlanRuntimes) != 2 || s.PlanRuntimes[0] != claude || s.PlanRuntimes[1] != codex {
		t.Fatalf("projected panel = %+v", s.PlanRuntimes)
	}

	// An empty list clears plan mode.
	evs, err = setPlanRuntimes(s)
	if err != nil {
		t.Fatalf("clearing the panel: %v", err)
	}
	project(t, s, evs)
	if s.Planning() {
		t.Fatalf("an empty panel should clear plan mode, got %+v", s.PlanRuntimes)
	}
}

func TestDecidePlanRuntimeSetRejectsBadPayloadAndThread(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	if _, err := setPlanRuntimes(s, contracts.LeadRuntime{Harness: "not-a-harness"}); err == nil {
		t.Fatal("an unknown harness should be rejected")
	}
	if _, err := setPlanRuntimes(s, contracts.LeadRuntime{}); err == nil {
		t.Fatal("a planner with no harness should be rejected")
	}
	tooMany := make([]contracts.LeadRuntime, contracts.MaxPlanners+1)
	for i := range tooMany {
		tooMany[i] = contracts.LeadRuntime{Harness: contracts.HarnessClaude}
	}
	if _, err := setPlanRuntimes(s, tooMany...); err == nil {
		t.Fatal("a panel past the planner limit should be rejected")
	}
	if _, err := Decide(contracts.Command{Type: contracts.CmdPlanRuntimeSet, ThreadID: "t1"}, s); err == nil {
		t.Fatal("a plan command without a payload should be rejected")
	}
	_, err := Decide(contracts.Command{
		Type: contracts.CmdPlanRuntimeSet, ThreadID: "missing",
		PlanRuntime: &contracts.PlanRuntimeSet{Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessClaude}}},
	}, NewThreadState("missing"))
	if !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("unknown thread: err = %v, want ErrThreadNotFound", err)
	}
}

// Plan and solo are exclusive: choosing one clears the other, and a plan
// thread has one lead.
func TestPlanAndSoloExcludeEachOther(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	s.Leads = 3
	claude := contracts.LeadRuntime{Harness: contracts.HarnessClaude}

	evs, err := setPlanRuntimes(s, claude)
	if err != nil {
		t.Fatal(err)
	}
	project(t, s, evs)
	if s.LeadCount() != 1 || !s.Planning() {
		t.Fatalf("plan should normalize the team to one lead: leads=%d planning=%v", s.LeadCount(), s.Planning())
	}

	// Solo on a plan thread replaces plan mode.
	evs, err = setSoloRuntime(s, claude)
	if err != nil {
		t.Fatal(err)
	}
	project(t, s, evs)
	if s.Planning() || !s.Solo() {
		t.Fatalf("solo should replace plan: planning=%v solo=%v", s.Planning(), s.Solo())
	}

	// And plan on a solo thread replaces solo.
	evs, err = setPlanRuntimes(s, claude)
	if err != nil {
		t.Fatal(err)
	}
	project(t, s, evs)
	if s.Solo() || !s.Planning() {
		t.Fatalf("plan should replace solo: planning=%v solo=%v", s.Planning(), s.Solo())
	}

	if _, err := setLeads(t, s, 3); err == nil {
		t.Fatal("widening the team on a plan thread should be rejected")
	}
}

// Clearing the panel stays clear after a replay, and a snapshot does not share
// the live panel.
func TestPlanRuntimesSnapshotAndReplay(t *testing.T) {
	e, ctx := newTestEngine(t)
	mustDispatch(t, e, ctx, contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t1"})
	mustDispatch(t, e, ctx, contracts.Command{
		Type: contracts.CmdPlanRuntimeSet, ThreadID: "t1",
		PlanRuntime: &contracts.PlanRuntimeSet{Runtimes: []contracts.LeadRuntime{
			{Harness: contracts.HarnessClaude, Model: "a"}, {Harness: contracts.HarnessCodex, Model: "b"},
		}},
	})
	live, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	live.PlanRuntimes[0].Model = "mutated"
	again, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if again.PlanRuntimes[0].Model != "a" {
		t.Fatalf("snapshot shares the live panel: %+v", again.PlanRuntimes)
	}

	events, err := e.Events(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	replayed := NewThreadState("t1")
	for _, ev := range events {
		if err := Project(replayed, ev); err != nil {
			t.Fatal(err)
		}
	}
	if len(replayed.PlanRuntimes) != 2 || replayed.PlanRuntimes[1].Model != "b" {
		t.Fatalf("replayed panel = %+v", replayed.PlanRuntimes)
	}
}
