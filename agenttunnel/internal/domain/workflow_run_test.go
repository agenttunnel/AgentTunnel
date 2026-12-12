package domain

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestDecideWorkflowRunSet(t *testing.T) {
	evs, err := Decide(contracts.Command{Type: contracts.CmdWorkflowRunSet, ThreadID: "t1", WorkflowRun: "run-1"}, liveThread("t1"))
	if err != nil {
		t.Fatalf("workflow run set: %v", err)
	}
	if set, ok := evs[0].(contracts.WorkflowRunSet); !ok || set.RunID != "run-1" {
		t.Fatalf("want WorkflowRunSet{run-1}, got %+v", evs)
	}
	if _, err := Decide(contracts.Command{Type: contracts.CmdWorkflowRunSet, ThreadID: "t1", WorkflowRun: "run-1"}, NewThreadState("t1")); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("missing thread: err = %v, want ErrThreadNotFound", err)
	}
	if _, err := Decide(contracts.Command{Type: contracts.CmdWorkflowRunSet, ThreadID: "t1"}, liveThread("t1")); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("blank run id: err = %v, want ErrInvalidCommand", err)
	}
}

// A run set on a thread is what makes the thread real: a blank thread the
// composer started a run from was never on disk, and the boot sweep drops
// threads whose only events are their creation.
func TestWorkflowRunThreadIsDurableAndKeptBySweep(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "threads")

	store1, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	e1 := NewEngine(store1, nil)
	e1.Start(ctx)
	mustDispatch(t, e1, ctx, contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "New thread"})
	mustDispatch(t, e1, ctx, contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "ghost", Title: "New thread"})
	mustDispatch(t, e1, ctx, contracts.Command{Type: contracts.CmdWorkflowRunSet, ThreadID: "t1", WorkflowRun: "run-1"})
	// A later run on the same thread takes over.
	mustDispatch(t, e1, ctx, contracts.Command{Type: contracts.CmdWorkflowRunSet, ThreadID: "t1", WorkflowRun: "run-2"})
	e1.Close()

	// Only the run thread reached the disk: the thread nothing happened in
	// stays provisional, so there is no log for the sweep to reclaim.
	ids, err := store1.Threads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "t1" {
		t.Fatalf("logs on disk = %v, want only t1", ids)
	}
	removed, err := store1.DropEmptyThreads()
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(removed) != 0 {
		t.Fatalf("removed = %v, want nothing: the run thread holds its run", removed)
	}

	// Reopen and replay: the run id comes back from the log alone.
	store2, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	e2 := NewEngine(store2, nil)
	e2.Start(ctx)
	t.Cleanup(e2.Close)
	st, err := e2.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Exists || st.WorkflowRun != "run-2" {
		t.Fatalf("after restart: exists=%v workflowRun=%q, want run-2", st.Exists, st.WorkflowRun)
	}
}
