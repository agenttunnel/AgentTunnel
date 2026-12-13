package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestDecideGroupSet(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true

	evs, err := Decide(contracts.Command{Type: contracts.CmdGroupSet, ThreadID: "t1", Group: "  Auth refactor  "}, s)
	if err != nil {
		t.Fatalf("group set: %v", err)
	}
	if got := evs[0].(contracts.GroupSet).Group; got != "Auth refactor" {
		t.Fatalf("group = %q", got)
	}

	// An empty label is the way out of a group.
	evs, err = Decide(contracts.Command{Type: contracts.CmdGroupSet, ThreadID: "t1", Group: "  "}, s)
	if err != nil {
		t.Fatalf("clearing group: %v", err)
	}
	if got := evs[0].(contracts.GroupSet).Group; got != "" {
		t.Fatalf("cleared group = %q", got)
	}

	long := strings.Repeat("g", maxGroupRunes+1)
	if _, err := Decide(contracts.Command{Type: contracts.CmdGroupSet, ThreadID: "t1", Group: long}, s); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("over-long group should be rejected, got %v", err)
	}

	if _, err := Decide(contracts.Command{Type: contracts.CmdGroupSet, Group: "x"}, NewThreadState("t9")); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("group on a missing thread should fail, got %v", err)
	}
}

func TestProjectGroupSet(t *testing.T) {
	s := NewThreadState("t1")
	if err := Project(s, contracts.Event{Seq: 1, ThreadID: "t1", Payload: contracts.ThreadCreated{Title: contracts.DefaultThreadTitle}}); err != nil {
		t.Fatal(err)
	}
	if err := Project(s, contracts.Event{Seq: 2, ThreadID: "t1", Payload: contracts.GroupSet{Group: "Auth refactor"}}); err != nil {
		t.Fatal(err)
	}
	if s.Group != "Auth refactor" {
		t.Fatalf("group after set = %q", s.Group)
	}
	if err := Project(s, contracts.Event{Seq: 3, ThreadID: "t1", Payload: contracts.GroupSet{Group: ""}}); err != nil {
		t.Fatal(err)
	}
	if s.Group != "" {
		t.Fatalf("group after clear = %q", s.Group)
	}
}
