package domain

import (
	"context"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// The pipeline link is fixed at creation and survives the provisional thread's
// materialization and a replay of its log.
func TestPipelineLinkSurvivesMaterializeAndReplay(t *testing.T) {
	store, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	e := NewEngine(store, nil)
	e.Start(ctx)
	shared := &contracts.WorktreeRef{Path: "/wt/build", Branch: "agenttunnel/build", Inherited: true}
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "review", PipelineFrom: "build", Worktree: shared})
	mustDispatch(t, e, ctx, contracts.Command{ID: "c2", Type: contracts.CmdTurnStart, ThreadID: "review", Text: "read it"})
	e.Close()

	e2 := NewEngine(store, nil)
	e2.Start(ctx)
	t.Cleanup(e2.Close)
	st, err := e2.State(ctx, "review")
	if err != nil || st.PipelineFrom != "build" || st.Mode() != contracts.ModeImplement {
		t.Fatalf("replayed state: from %q mode %q err %v", st.PipelineFrom, st.Mode(), err)
	}

	// A review shares its build's checkout like a subthread: it re-points an
	// inherited ref and may not take one of its own.
	moved := &contracts.WorktreeRef{Path: "/wt/build2", Branch: "agenttunnel/build", Inherited: true}
	mustDispatch(t, e2, ctx, contracts.Command{ID: "c3", Type: contracts.CmdWorktreeAttach, ThreadID: "review", Worktree: moved})
	own := &contracts.WorktreeRef{Path: "/wt/own", Branch: "agenttunnel/own"}
	if err := e2.Dispatch(ctx, contracts.Command{ID: "c4", Type: contracts.CmdWorktreeAttach, ThreadID: "review", Worktree: own}); err == nil {
		t.Fatal("a review sharing a checkout took one of its own")
	}
}
