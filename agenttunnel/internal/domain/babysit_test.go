package domain

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestDecideDispatchCarriesBabysit(t *testing.T) {
	s := existingThread()
	evs, err := Decide(contracts.Command{
		Type:     contracts.CmdTaskDispatch,
		ThreadID: "t1",
		Dispatch: &contracts.DispatchTask{
			AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter,
			Task: "watch the implementer", Babysit: "implementer",
		},
	}, s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := evs[0].(contracts.TaskDispatched).Babysit; got != "implementer" {
		t.Fatalf("babysit = %q, want implementer", got)
	}
}

func projectBabysitPayloads(t *testing.T, s *ThreadState, payloads ...contracts.EventPayload) {
	t.Helper()
	for _, p := range payloads {
		if err := Project(s, contracts.Event{ThreadID: "t1", Payload: p}); err != nil {
			t.Fatalf("project %T: %v", p, err)
		}
	}
}

func TestProjectBabysitterPairsWithExecutorDispatchedFirst(t *testing.T) {
	s := existingThread()
	projectBabysitPayloads(t, s,
		contracts.TaskDispatched{AgentID: "agent-impl", Name: "implementer", Role: contracts.RoleExecutor, Task: "build"},
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "implementer"},
	)
	if got := s.Agents["agent-watch"].Babysit; got != "implementer" {
		t.Fatalf("babysitter babysit = %q, want implementer", got)
	}
	if got := s.Agents["agent-impl"].Babysit; got != "watcher" {
		t.Fatalf("executor babysit = %q, want watcher", got)
	}
}

func TestProjectBabysitterPairsWithExecutorDispatchedLater(t *testing.T) {
	s := existingThread()
	projectBabysitPayloads(t, s,
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "implementer"},
		contracts.TaskDispatched{AgentID: "agent-impl", Name: "implementer", Role: contracts.RoleExecutor, Task: "build"},
	)
	if got := s.Agents["agent-watch"].Babysit; got != "implementer" {
		t.Fatalf("babysitter babysit = %q, want implementer", got)
	}
	if got := s.Agents["agent-impl"].Babysit; got != "watcher" {
		t.Fatalf("executor babysit = %q, want watcher", got)
	}
}

func TestProjectBabysitterResolvesByAgentID(t *testing.T) {
	// Both unnamed: the dispatch names the executor by id, and the reciprocal
	// falls back to the babysitter's id.
	s := existingThread()
	projectBabysitPayloads(t, s,
		contracts.TaskDispatched{AgentID: "agent-impl", Role: contracts.RoleExecutor, Task: "build"},
		contracts.TaskDispatched{AgentID: "agent-watch", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "agent-impl"},
	)
	if got := s.Agents["agent-impl"].Babysit; got != "agent-watch" {
		t.Fatalf("executor babysit = %q, want agent-watch", got)
	}
	if got := s.Agents["agent-watch"].Babysit; got != "agent-impl" {
		t.Fatalf("babysitter babysit = %q, want agent-impl", got)
	}

	// A named executor dispatched with a different name still resolves by id.
	s2 := existingThread()
	projectBabysitPayloads(t, s2,
		contracts.TaskDispatched{AgentID: "agent-impl", Name: "implementer", Role: contracts.RoleExecutor, Task: "build"},
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "agent-impl"},
	)
	if got := s2.Agents["agent-impl"].Babysit; got != "watcher" {
		t.Fatalf("executor resolved by id: babysit = %q, want watcher", got)
	}

	// The babysitter first, naming the executor by id before it exists.
	s3 := existingThread()
	projectBabysitPayloads(t, s3,
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "agent-impl"},
		contracts.TaskDispatched{AgentID: "agent-impl", Name: "implementer", Role: contracts.RoleExecutor, Task: "build"},
	)
	if got := s3.Agents["agent-impl"].Babysit; got != "watcher" {
		t.Fatalf("late executor resolved by id: babysit = %q, want watcher", got)
	}
}

func TestProjectBabysitterPairingCarriesAcrossRedispatch(t *testing.T) {
	s := existingThread()
	projectBabysitPayloads(t, s,
		contracts.TaskDispatched{AgentID: "agent-impl", Name: "implementer", Role: contracts.RoleExecutor, Task: "build"},
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "implementer"},
		// A later pass re-dispatches both without naming the pair again.
		contracts.TaskDispatched{AgentID: "agent-impl", Name: "implementer", Role: contracts.RoleExecutor, Task: "build again"},
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch again"},
	)
	if got := s.Agents["agent-impl"].Babysit; got != "watcher" {
		t.Fatalf("re-dispatched executor babysit = %q, want watcher", got)
	}
	if got := s.Agents["agent-watch"].Babysit; got != "implementer" {
		t.Fatalf("re-dispatched babysitter babysit = %q, want implementer", got)
	}
}

// A babysitter's ref resolves against the latest agent carrying the name,
// the same rule ResolveLogTarget uses — not the first ever to hold it.
func TestProjectBabysitterNameResolvesToLatestAgent(t *testing.T) {
	s := existingThread()
	projectBabysitPayloads(t, s,
		contracts.TaskDispatched{AgentID: "agent-impl1", Name: "implementer", Role: contracts.RoleExecutor, Task: "first build"},
		contracts.TaskDispatched{AgentID: "agent-impl2", Name: "implementer", Role: contracts.RoleExecutor, Task: "second build"},
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "implementer"},
	)
	if got := s.Agents["agent-impl2"].Babysit; got != "watcher" {
		t.Fatalf("latest implementer babysit = %q, want watcher", got)
	}
	if got := s.Agents["agent-impl1"].Babysit; got != "" {
		t.Fatalf("earlier implementer babysit = %q, want unpaired", got)
	}
}

// A babysitter pairs only with an executor: a ref naming a babysitter or a
// reviewer records no pairing on either row, in either dispatch order.
func TestProjectBabysitterOnlyPairsWithExecutor(t *testing.T) {
	// Babysitter -> babysitter, target first.
	s := existingThread()
	projectBabysitPayloads(t, s,
		contracts.TaskDispatched{AgentID: "agent-other", Name: "other", Role: contracts.RoleBabysitter, Task: "other watch"},
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "other"},
	)
	if got := s.Agents["agent-watch"].Babysit; got != "" {
		t.Fatalf("babysitter->babysitter babysit = %q, want unpaired", got)
	}
	if got := s.Agents["agent-other"].Babysit; got != "" {
		t.Fatalf("target babysitter babysit = %q, want unpaired", got)
	}

	// Babysitter -> reviewer, target first.
	s2 := existingThread()
	projectBabysitPayloads(t, s2,
		contracts.TaskDispatched{AgentID: "agent-rev", Name: "reviewer-one", Role: contracts.RoleReviewer, Task: "review"},
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "reviewer-one"},
	)
	if got := s2.Agents["agent-watch"].Babysit; got != "" {
		t.Fatalf("babysitter->reviewer babysit = %q, want unpaired", got)
	}
	if got := s2.Agents["agent-rev"].Babysit; got != "" {
		t.Fatalf("reviewer babysit = %q, want unpaired", got)
	}

	// Babysitter first, reviewer arrives later under the named name: the
	// reverse scan must not pair them either.
	s3 := existingThread()
	projectBabysitPayloads(t, s3,
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "worker"},
		contracts.TaskDispatched{AgentID: "agent-rev", Name: "worker", Role: contracts.RoleReviewer, Task: "review"},
	)
	if got := s3.Agents["agent-rev"].Babysit; got != "" {
		t.Fatalf("late reviewer babysit = %q, want unpaired", got)
	}
}

// A babysitter already paired with one executor is not re-paired onto a
// later agent that reuses the name it was waiting for: the reverse scan
// consumes it.
func TestProjectBabysitterNameReuseDoesNotStealPair(t *testing.T) {
	s := existingThread()
	projectBabysitPayloads(t, s,
		contracts.TaskDispatched{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "implementer"},
		contracts.TaskDispatched{AgentID: "agent-impl1", Name: "implementer", Role: contracts.RoleExecutor, Task: "first build"},
		contracts.TaskDispatched{AgentID: "agent-impl2", Name: "implementer", Role: contracts.RoleExecutor, Task: "second build"},
	)
	if got := s.Agents["agent-impl1"].Babysit; got != "watcher" {
		t.Fatalf("first implementer babysit = %q, want watcher", got)
	}
	if got := s.Agents["agent-impl2"].Babysit; got != "" {
		t.Fatalf("second implementer babysit = %q, want unpaired (pair already consumed)", got)
	}
}

func TestProjectBabysitterPairingSurvivesReplay(t *testing.T) {
	withCadence(t, 2)
	dir, store := newTestFileStore(t)
	ctx := context.Background()
	e := NewEngine(store, nil)
	e.SetClock(func() time.Time { return time.Unix(0, 0).UTC() })
	e.Start(ctx)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "T"})
	mustDispatch(t, e, ctx, contracts.Command{ID: "c2", Type: contracts.CmdTaskDispatch, ThreadID: "t1",
		Dispatch: &contracts.DispatchTask{AgentID: "agent-impl", Name: "implementer", Role: contracts.RoleExecutor, Task: "build"}})
	mustDispatch(t, e, ctx, contracts.Command{ID: "c3", Type: contracts.CmdTaskDispatch, ThreadID: "t1",
		Dispatch: &contracts.DispatchTask{AgentID: "agent-watch", Name: "watcher", Role: contracts.RoleBabysitter, Task: "watch", Babysit: "implementer"}})

	st, err := e.State(ctx, "t1")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if st.Agents["agent-impl"].Babysit != "watcher" || st.Agents["agent-watch"].Babysit != "implementer" {
		t.Fatalf("live pairing = impl %q, watch %q", st.Agents["agent-impl"].Babysit, st.Agents["agent-watch"].Babysit)
	}
	e.Close()

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	restored, err := reopened.Restore(ctx, "t1")
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.Agents["agent-impl"].Babysit != "watcher" || restored.Agents["agent-watch"].Babysit != "implementer" {
		t.Fatalf("restored pairing = impl %q, watch %q", restored.Agents["agent-impl"].Babysit, restored.Agents["agent-watch"].Babysit)
	}
	if full := replayAll(t, reopened, "t1"); !reflect.DeepEqual(restored, full) {
		t.Fatal("restored pairing diverged from full replay")
	}
}
