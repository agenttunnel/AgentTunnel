package domain

import (
	"errors"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A review's request, batch and reviewer count are one decision: setting the
// reviewer count keeps the request, and ending the review clears all three.
func TestInterviewKeepsItsBatchAndReviewerCount(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	apply := func(evs []contracts.EventPayload, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if err := Project(s, contracts.Event{Payload: ev}); err != nil {
				t.Fatal(err)
			}
		}
	}
	apply(setSoloRuntime(s, contracts.LeadRuntime{Harness: contracts.HarnessClaude}))

	on := true
	apply(Decide(contracts.Command{
		Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on,
		ReviewURL: "https://github.com/o/r/pull/7", ReviewBatch: "t1", ReviewAgents: ptrInt(3),
	}, s))
	if s.ReviewURL != "https://github.com/o/r/pull/7" || s.ReviewBatch != "t1" || s.ReviewAgents != 3 {
		t.Fatalf("review = %q batch %q agents %d", s.ReviewURL, s.ReviewBatch, s.ReviewAgents)
	}

	// Enabling again with no link, batch or count keeps all three.
	apply(Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on}, s))
	if s.ReviewURL != "https://github.com/o/r/pull/7" || s.ReviewBatch != "t1" || s.ReviewAgents != 3 {
		t.Fatalf("setInterview without fields forgot the review: %q batch %q agents %d", s.ReviewURL, s.ReviewBatch, s.ReviewAgents)
	}

	// An explicit count changes only the count.
	apply(Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on, ReviewAgents: ptrInt(2)}, s))
	if s.ReviewURL != "https://github.com/o/r/pull/7" || s.ReviewBatch != "t1" || s.ReviewAgents != 2 {
		t.Fatalf("setting the count changed the review: %q batch %q agents %d", s.ReviewURL, s.ReviewBatch, s.ReviewAgents)
	}

	apply(setInterview(s, false))
	if s.ReviewURL != "" || s.ReviewBatch != "" || s.ReviewAgents != 0 {
		t.Fatalf("ending the review kept %q batch %q agents %d", s.ReviewURL, s.ReviewBatch, s.ReviewAgents)
	}
}

// Ending solo mode ends the review too, batch and reviewer count included.
func TestClearingSoloEndsTheBatch(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	apply := func(evs []contracts.EventPayload, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if err := Project(s, contracts.Event{Payload: ev}); err != nil {
				t.Fatal(err)
			}
		}
	}
	apply(setSoloRuntime(s, contracts.LeadRuntime{Harness: contracts.HarnessClaude}))
	on := true
	apply(Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on, ReviewBatch: "t1", ReviewAgents: ptrInt(2)}, s))
	apply(setSoloRuntime(s, contracts.LeadRuntime{}))
	if s.Interview || s.ReviewBatch != "" || s.ReviewAgents != 0 {
		t.Fatalf("clearing solo kept interview %v batch %q agents %d", s.Interview, s.ReviewBatch, s.ReviewAgents)
	}
}

// The reviewer count is 0 to MaxReviewAgents; anything else is refused before
// an event is written.
func TestReviewAgentsRange(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	evs, err := setSoloRuntime(s, contracts.LeadRuntime{Harness: contracts.HarnessClaude})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if err := Project(s, contracts.Event{Payload: ev}); err != nil {
			t.Fatal(err)
		}
	}
	on := true
	for _, n := range []int{0, 1, contracts.MaxReviewAgents} {
		if _, err := Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on, ReviewAgents: ptrInt(n)}, s); err != nil {
			t.Fatalf("%d reviewers: %v", n, err)
		}
	}
	for _, n := range []int{-1, contracts.MaxReviewAgents + 1} {
		if _, err := Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on, ReviewAgents: ptrInt(n)}, s); !errors.Is(err, ErrInvalidCommand) {
			t.Fatalf("%d reviewers: err = %v, want ErrInvalidCommand", n, err)
		}
	}
}

func ptrInt(v int) *int { return &v }
