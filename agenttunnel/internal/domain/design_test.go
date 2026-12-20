package domain

import (
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func setDesignRuntime(s *ThreadState, rt contracts.LeadRuntime) ([]contracts.EventPayload, error) {
	return Decide(contracts.Command{
		Type: contracts.CmdDesignRuntimeSet, ThreadID: "t1",
		DesignRuntime: &contracts.DesignRuntimeSet{Runtime: rt},
	}, s)
}

func TestDecideDesignRuntimeSetAndClear(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	want := contracts.LeadRuntime{Harness: contracts.HarnessClaude, Model: "m"}

	evs, err := setDesignRuntime(s, want)
	if err != nil {
		t.Fatalf("turning design on: %v", err)
	}
	if len(evs) != 1 || evs[0].(contracts.DesignRuntimeSet).Runtime != want {
		t.Fatalf("want one DesignRuntimeSet, got %#v", evs)
	}
	project(t, s, evs)
	if !s.Designing() || s.DesignRuntime == nil || *s.DesignRuntime != want {
		t.Fatalf("projected design runtime = %+v, want %+v", s.DesignRuntime, want)
	}
	if s.Mode() != contracts.ModeDesign {
		t.Fatalf("mode = %s, want design", s.Mode())
	}

	evs, err = setDesignRuntime(s, contracts.LeadRuntime{})
	if err != nil {
		t.Fatalf("turning design off: %v", err)
	}
	project(t, s, evs)
	if s.Designing() || s.DesignRuntime != nil {
		t.Fatal("an empty runtime should clear design mode")
	}
	if s.Mode() != contracts.ModeImplement {
		t.Fatalf("mode after design off = %s, want implement", s.Mode())
	}
}

func TestDecideDesignRuntimeSetRejectsBadPayloadAndThread(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	if _, err := setDesignRuntime(s, contracts.LeadRuntime{Harness: "not-a-harness"}); err == nil {
		t.Fatal("an unknown harness should be rejected")
	}
	if _, err := Decide(contracts.Command{Type: contracts.CmdDesignRuntimeSet, ThreadID: "t1"}, s); err == nil {
		t.Fatal("a design command without a payload should be rejected")
	}
	_, err := Decide(contracts.Command{
		Type: contracts.CmdDesignRuntimeSet, ThreadID: "missing",
		DesignRuntime: &contracts.DesignRuntimeSet{Runtime: contracts.LeadRuntime{Harness: contracts.HarnessClaude}},
	}, NewThreadState("missing"))
	if err == nil {
		t.Fatal("design on an unknown thread should be rejected")
	}
}

// Design turned on over a multi-lead team normalizes the team to one lead.
func TestDecideDesignRuntimeSetNormalizesMultiLeadTeam(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	s.Leads = 3
	evs, err := setDesignRuntime(s, contracts.LeadRuntime{Harness: contracts.HarnessClaude})
	if err != nil {
		t.Fatalf("design over a three-lead team: %v", err)
	}
	if len(evs) != 2 || evs[0].(contracts.LeadsSet).Count != 1 {
		t.Fatalf("want LeadsSet{1} then DesignRuntimeSet, got %#v", evs)
	}
	project(t, s, evs)
	if s.LeadCount() != 1 || !s.Designing() {
		t.Fatalf("projected leads = %d, designing = %v", s.LeadCount(), s.Designing())
	}
}

func TestDecideLeadsSetRefusedOnDesignThread(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	s.DesignRuntime = &contracts.LeadRuntime{Harness: contracts.HarnessClaude}
	if _, err := setLeads(t, s, 3); err == nil {
		t.Fatal("widening the team on a design thread should be rejected")
	}
	if _, err := setLeads(t, s, 1); err != nil {
		t.Fatalf("a one-lead team is design-compatible: %v", err)
	}
	s.DesignRuntime = nil
	if _, err := setLeads(t, s, 3); err != nil {
		t.Fatalf("widening the team after design is cleared should be accepted: %v", err)
	}
}

// Plan and design are exclusive: whichever is turned on last wins.
func TestDesignAndPlanNewerWins(t *testing.T) {
	rt := contracts.LeadRuntime{Harness: contracts.HarnessClaude, Model: "m"}

	s := NewThreadState("t1")
	s.Exists = true
	evs, err := setPlanRuntimes(s, rt)
	if err != nil {
		t.Fatal(err)
	}
	project(t, s, evs)

	evs, err = setDesignRuntime(s, rt)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("design over plan should clear plan, got %#v", evs)
	}
	if _, ok := evs[0].(contracts.PlanRuntimeSet); !ok {
		t.Fatalf("first payload should clear plan, got %#v", evs[0])
	}
	project(t, s, evs)
	if !s.Designing() || s.Planning() || s.Mode() != contracts.ModeDesign {
		t.Fatalf("after design: designing=%v planning=%v mode=%s", s.Designing(), s.Planning(), s.Mode())
	}

	evs, err = setPlanRuntimes(s, rt)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("plan over design should clear design, got %#v", evs)
	}
	if _, ok := evs[0].(contracts.DesignRuntimeSet); !ok {
		t.Fatalf("first payload should clear design, got %#v", evs[0])
	}
	project(t, s, evs)
	if s.Designing() || !s.Planning() || s.Mode() != contracts.ModePlan {
		t.Fatalf("after plan: designing=%v planning=%v mode=%s", s.Designing(), s.Planning(), s.Mode())
	}
}

// Solo and design are exclusive: whichever is turned on last wins.
func TestDesignAndSoloNewerWins(t *testing.T) {
	rt := contracts.LeadRuntime{Harness: contracts.HarnessClaude, Model: "m"}

	s := NewThreadState("t1")
	s.Exists = true
	evs, err := setDesignRuntime(s, rt)
	if err != nil {
		t.Fatal(err)
	}
	project(t, s, evs)

	evs, err = setSoloRuntime(s, rt)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("solo over design should clear design, got %#v", evs)
	}
	if _, ok := evs[0].(contracts.DesignRuntimeSet); !ok {
		t.Fatalf("first payload should clear design, got %#v", evs[0])
	}
	project(t, s, evs)
	if s.Designing() || !s.Solo() {
		t.Fatalf("after solo: designing=%v solo=%v", s.Designing(), s.Solo())
	}

	// And design over solo clears solo.
	evs, err = setDesignRuntime(s, rt)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("design over solo should clear solo, got %#v", evs)
	}
	if _, ok := evs[0].(contracts.SoloRuntimeSet); !ok {
		t.Fatalf("first payload should clear solo, got %#v", evs[0])
	}
	project(t, s, evs)
	if !s.Designing() || s.Solo() {
		t.Fatalf("after design: designing=%v solo=%v", s.Designing(), s.Solo())
	}
}

// The designer count rides the set event: setting it projects, clearing
// design resets it, and out-of-range counts are refused.
func TestDecideDesignRuntimeSetDesignerCount(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	set := func(n int) ([]contracts.EventPayload, error) {
		return Decide(contracts.Command{
			Type: contracts.CmdDesignRuntimeSet, ThreadID: "t1",
			DesignRuntime: &contracts.DesignRuntimeSet{
				Runtime:   contracts.LeadRuntime{Harness: contracts.HarnessClaude, Model: "m"},
				Designers: n,
			},
		}, s)
	}

	evs, err := set(3)
	if err != nil {
		t.Fatalf("setting three designers: %v", err)
	}
	project(t, s, evs)
	if s.DesignerCount() != 3 {
		t.Fatalf("designer count = %d, want 3", s.DesignerCount())
	}

	if _, err := set(contracts.MaxDesigners + 1); err == nil {
		t.Fatal("more than MaxDesigners should be rejected")
	}
	if _, err := set(-1); err == nil {
		t.Fatal("a negative designer count should be rejected")
	}

	evs, err = setDesignRuntime(s, contracts.LeadRuntime{})
	if err != nil {
		t.Fatalf("clearing design: %v", err)
	}
	project(t, s, evs)
	if s.Designers != 0 {
		t.Fatalf("clearing design left designer count %d", s.Designers)
	}
}

// A legacy design event — runtime only, no count — replays as one designer.
func TestDesignRuntimeSetLegacyEventCountsOne(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	evs, err := setDesignRuntime(s, contracts.LeadRuntime{Harness: contracts.HarnessClaude, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	project(t, s, evs)
	if !s.Designing() || s.DesignerCount() != 1 {
		t.Fatalf("designing = %v, count = %d, want designing with one designer", s.Designing(), s.DesignerCount())
	}
}

// A design thread's snapshot must not share its runtime with the live state.
func TestSnapshotDoesNotShareDesignRuntime(t *testing.T) {
	s := NewThreadState("t1")
	s.DesignRuntime = &contracts.LeadRuntime{Harness: contracts.HarnessClaude, Model: "a"}
	c := s.Clone()
	c.DesignRuntime.Model = "mutated"
	if s.DesignRuntime.Model != "a" {
		t.Fatalf("clone shares the live design runtime: %+v", s.DesignRuntime)
	}
}
