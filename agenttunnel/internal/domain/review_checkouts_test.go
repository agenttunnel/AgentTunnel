package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A review's requests and its reviewer count are one decision: setting the
// reviewer count keeps the requests, and ending the review clears all of them.
func TestInterviewKeepsItsCheckoutsAndReviewerCount(t *testing.T) {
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

	second := []contracts.Checkout{{URL: "https://github.com/o/r/pull/8", Worktree: contracts.WorktreeRef{Path: "/wt/8", Branch: "b8", Base: "main"}}}
	on := true
	apply(Decide(contracts.Command{
		Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on,
		ReviewURL: "https://github.com/o/r/pull/7", Checkouts: second, ReviewAgents: ptrInt(3),
	}, s))
	if s.ReviewURL != "https://github.com/o/r/pull/7" || len(s.Checkouts) != 1 || s.Checkouts[0].URL != second[0].URL || s.ReviewAgents != 3 {
		t.Fatalf("review = %q checkouts %+v agents %d", s.ReviewURL, s.Checkouts, s.ReviewAgents)
	}
	if reqs := s.ReviewRequests(); reqs != nil {
		t.Fatalf("a review without a worktree lists requests %+v", reqs)
	}

	// Enabling again with no link or checkouts keeps them.
	apply(Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on}, s))
	if s.ReviewURL != "https://github.com/o/r/pull/7" || len(s.Checkouts) != 1 || s.ReviewAgents != 3 {
		t.Fatalf("setInterview without fields forgot the review: %q checkouts %+v agents %d", s.ReviewURL, s.Checkouts, s.ReviewAgents)
	}

	// An explicit count changes only the count.
	apply(Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on, ReviewAgents: ptrInt(2)}, s))
	if s.ReviewURL != "https://github.com/o/r/pull/7" || len(s.Checkouts) != 1 || s.ReviewAgents != 2 {
		t.Fatalf("setting the count changed the review: %q checkouts %+v agents %d", s.ReviewURL, s.Checkouts, s.ReviewAgents)
	}

	// Turning the review off keeps its checkouts and URL, so turning it back on
	// names every request again. Only the reviewer count goes.
	apply(setInterview(s, false))
	if s.Interview || s.ReviewURL != "https://github.com/o/r/pull/7" || len(s.Checkouts) != 1 || s.ReviewAgents != 0 {
		t.Fatalf("turning the review off lost %q checkouts %+v agents %d", s.ReviewURL, s.Checkouts, s.ReviewAgents)
	}
	apply(Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on}, s))
	if !s.Interview || s.ReviewURL != "https://github.com/o/r/pull/7" || len(s.Checkouts) != 1 {
		t.Fatalf("turning the review back on lost its requests: %q checkouts %+v", s.ReviewURL, s.Checkouts)
	}
	apply(setInterview(s, false))
}

// Ending solo mode turns the review off, but its checkouts are worktrees the
// thread owns, so they stay with the URL that names them.
func TestClearingSoloKeepsTheCheckouts(t *testing.T) {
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
		Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on, ReviewAgents: ptrInt(2),
		ReviewURL: "https://github.com/o/r/pull/7",
		Checkouts: []contracts.Checkout{{URL: "https://github.com/o/r/pull/8"}},
	}, s))
	apply(setSoloRuntime(s, contracts.LeadRuntime{}))
	if s.Interview || s.ReviewURL == "" || len(s.Checkouts) != 1 || s.ReviewAgents != 0 {
		t.Fatalf("clearing solo dropped the checkouts: interview %v url %q checkouts %+v agents %d", s.Interview, s.ReviewURL, s.Checkouts, s.ReviewAgents)
	}
}

// A review takes at most MaxReviewBatch requests in all, so at most
// MaxReviewBatch-1 checkouts beside its own worktree.
func TestReviewCheckoutsAreBounded(t *testing.T) {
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
	tooMany := make([]contracts.Checkout, contracts.MaxReviewBatch)
	if _, err := Decide(contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on, Checkouts: tooMany}, s); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("err = %v, want ErrInvalidCommand for %d checkouts", err, len(tooMany))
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

// A comment on one request of a review of several names that request, so the
// agent does not read it against another; a comment with no request reads as
// before.
func TestReviewRequestNamesTheRequestOfEachComment(t *testing.T) {
	text := ReviewRequest([]contracts.ReviewCommentAdded{
		{File: "b.go", Line: 12, Body: "on eight", PR: 8},
		{File: "b.go", Line: 12, Body: "no request"},
	})
	for _, want := range []string{"- PR #8 b.go:12: on eight", "\n- b.go:12: no request"} {
		if !strings.Contains(text, want) {
			t.Fatalf("review request lacks %q:\n%s", want, text)
		}
	}
}
