package domain

import (
	"context"
	"errors"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A General thread is created with no project, and the flag must survive the
// provisional create, the materialize on the first turn, and a replay from disk.
func TestGeneralFlagSurvivesProvisionalCreateMaterializeAndReplay(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	e := NewEngine(store, nil)
	e.Start(ctx)

	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", General: true})
	st, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Exists || !st.Provisional || !st.General {
		t.Fatalf("provisional general = exists %v provisional %v general %v", st.Exists, st.Provisional, st.General)
	}

	mustDispatch(t, e, ctx, contracts.Command{ID: "m1", Type: contracts.CmdTurnStart, ThreadID: "t1", Text: "look at my home folder"})
	events, err := e.Events(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	created, ok := events[0].Payload.(contracts.ThreadCreated)
	if !ok || !created.General {
		t.Fatalf("durable creation = %#v, want General set", events[0].Payload)
	}

	e.Close()
	e2 := NewEngine(store, nil)
	e2.Start(ctx)
	t.Cleanup(e2.Close)
	st, err = e2.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Exists || st.Provisional || !st.General || st.ProjectID != "" {
		t.Fatalf("replayed = exists %v provisional %v general %v project %q", st.Exists, st.Provisional, st.General, st.ProjectID)
	}
}

// A draft skips the provisional path, so the flag must reach the decider too.
func TestGeneralDraftKeepsFlag(t *testing.T) {
	e, ctx := newTestEngine(t)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", General: true, Draft: true})
	st, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !st.General || !st.Draft {
		t.Fatalf("draft general = general %v draft %v", st.General, st.Draft)
	}
}

// A General thread takes no project, worktree or issue. The provisional path
// skips the decider, so it must refuse these on its own.
func TestGeneralRejectsProjectWorktreeAndIssue(t *testing.T) {
	bad := map[string]contracts.Command{
		"project":       {Type: contracts.CmdThreadCreate, ProjectID: "p1"},
		"worktree":      {Type: contracts.CmdThreadCreate, Worktree: &contracts.WorktreeRef{Path: "/tmp/wt", Branch: "b"}},
		"issue":         {Type: contracts.CmdThreadCreate, Issue: &contracts.IssueRef{Provider: "github", IID: 1, URL: "https://example.test/1"}},
		"draft project": {Type: contracts.CmdThreadCreate, Draft: true, ProjectID: "p1"},
	}
	for name, cmd := range bad {
		t.Run(name, func(t *testing.T) {
			e, ctx := newTestEngine(t)
			cmd.ID, cmd.ThreadID, cmd.General = "c1", "t1", true
			if err := e.Dispatch(ctx, cmd); !errors.Is(err, ErrInvalidCommand) {
				t.Fatalf("dispatch err = %v, want ErrInvalidCommand", err)
			}
			st, err := e.State(ctx, "t1")
			if err != nil {
				t.Fatal(err)
			}
			if st.Exists {
				t.Fatal("a rejected General create must leave no thread behind")
			}
		})
	}
}

// Attaching a worktree, or turning on a PR interview, is refused on a General
// thread whatever its other state.
func TestGeneralRejectsWorktreeAttachAndInterview(t *testing.T) {
	s := &ThreadState{ID: "t1", Exists: true, General: true}
	on := true
	cases := map[string]contracts.Command{
		"worktree attach": {Type: contracts.CmdWorktreeAttach, ThreadID: "t1", Worktree: &contracts.WorktreeRef{Path: "/tmp/wt", Branch: "b"}},
		"interview":       {Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on},
	}
	for name, cmd := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Decide(cmd, s); !errors.Is(err, ErrInvalidCommand) {
				t.Fatalf("decide err = %v, want ErrInvalidCommand", err)
			}
		})
	}
}

// A fork of a General thread stays General, and a General fork may not name a
// project.
func TestGeneralForkKeepsFlag(t *testing.T) {
	e, ctx := newTestEngine(t)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c0", Type: contracts.CmdThreadCreate, ThreadID: "src", General: true, Title: "Home"})
	msg := contracts.MessageSent{MessageID: "m1", Author: "user", Text: "hello"}
	mustDispatch(t, e, ctx, contracts.Command{ID: "a1", Type: contracts.CmdMessageAppend, ThreadID: "src", Message: &msg})

	mustDispatch(t, e, ctx, contracts.Command{
		ID: "f1", Type: contracts.CmdThreadFork, ThreadID: "fork", General: true, Title: "Home (branch)",
		Transcript: []contracts.MessageSent{msg},
	})
	fork, err := e.State(ctx, "fork")
	if err != nil {
		t.Fatal(err)
	}
	if !fork.General || fork.ProjectID != "" {
		t.Fatalf("fork = general %v project %q, want a General thread", fork.General, fork.ProjectID)
	}

	if err := e.Dispatch(ctx, contracts.Command{
		ID: "f2", Type: contracts.CmdThreadFork, ThreadID: "bad", General: true, ProjectID: "p1",
		Transcript: []contracts.MessageSent{msg},
	}); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("general fork with a project err = %v, want ErrInvalidCommand", err)
	}
}
