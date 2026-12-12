package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// withCadence shrinks the snapshot cadence for one test, restoring it after.
func withCadence(t *testing.T, n int64) {
	t.Helper()
	orig := snapshotCadence
	snapshotCadence = n
	t.Cleanup(func() { snapshotCadence = orig })
}

func newTestFileStore(t *testing.T) (string, *FileStore) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "threads")
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return dir, s
}

func newFileEngine(t *testing.T, dir string) (*Engine, context.Context) {
	t.Helper()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	ctx := context.Background()
	e := NewEngine(s, nil)
	e.SetClock(func() time.Time { return time.Unix(0, 0).UTC() })
	e.Start(ctx)
	t.Cleanup(e.Close)
	return e, ctx
}

// replayAll is the classic rebuild: Load the whole log and project it. It is
// what Restore must equal, whatever path Restore took to get there.
func replayAll(t *testing.T, s *FileStore, id contracts.ThreadID) *ThreadState {
	t.Helper()
	events, err := s.Load(context.Background(), id)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	st := NewThreadState(id)
	for _, ev := range events {
		if err := Project(st, ev); err != nil {
			t.Fatalf("project %s: %v", ev.Type(), err)
		}
	}
	return st
}

func sendTurns(t *testing.T, e *Engine, ctx context.Context, id contracts.ThreadID, from, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		mustDispatch(t, e, ctx, contracts.Command{
			ID: fmt.Sprintf("m%d", from+i), Type: contracts.CmdTurnStart, ThreadID: id,
			Text: fmt.Sprintf("message %d", from+i),
		})
	}
}

// A restore that used the snapshot plus its tail must be indistinguishable
// from replaying the whole log. The thread keeps growing after its snapshot,
// so the fold path carries real events.
func TestSnapshotRestoreMatchesFullReplay(t *testing.T) {
	withCadence(t, 4)
	dir, _ := newTestFileStore(t)

	e, ctx := newFileEngine(t, dir)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Long thread"})
	sendTurns(t, e, ctx, "t1", 1, 9)
	e.Close()

	if _, err := os.Stat(filepath.Join(dir, "snapshots", "t1.json")); err != nil {
		t.Fatalf("no snapshot after crossing the cadence: %v", err)
	}

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reopened.Restore(context.Background(), "t1")
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !reflect.DeepEqual(restored, replayAll(t, reopened, "t1")) {
		t.Fatalf("snapshot restore diverged from full replay:\nrestored: %+v\nreplayed: %+v", restored, replayAll(t, reopened, "t1"))
	}
}

// The engine may write a snapshot mid-session and keep appending after it; a
// restarted engine must serve the same state over the snapshot plus the tail.
func TestEngineRestoresFromSnapshotAcrossRestart(t *testing.T) {
	withCadence(t, 4)
	dir, _ := newTestFileStore(t)

	e1, ctx := newFileEngine(t, dir)
	mustDispatch(t, e1, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Durable"})
	sendTurns(t, e1, ctx, "t1", 1, 9)
	before, err := e1.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	e1.Close()

	e2, ctx2 := newFileEngine(t, dir)
	after, err := e2.State(ctx2, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("state after restart diverged:\nbefore: %+v\nafter: %+v", before, after)
	}
	if len(after.Messages) != len(before.Messages) || after.Title != "Durable" {
		t.Fatalf("restart lost content: %d messages, title %q", len(after.Messages), after.Title)
	}
}

// Deleting a snapshot must cost nothing but replay: the state rebuilds, and
// the traffic that wrote it rewrites the fold point.
func TestDeletedSnapshotFallsBackAndRebuilds(t *testing.T) {
	withCadence(t, 4)
	dir, _ := newTestFileStore(t)

	e, ctx := newFileEngine(t, dir)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Rebuild"})
	sendTurns(t, e, ctx, "t1", 1, 9)
	e.Close()

	snap := filepath.Join(dir, "snapshots", "t1.json")
	if err := os.Remove(snap); err != nil {
		t.Fatalf("delete snapshot: %v", err)
	}

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reopened.Restore(context.Background(), "t1")
	if err != nil {
		t.Fatalf("restore without snapshot: %v", err)
	}
	if !reflect.DeepEqual(restored, replayAll(t, reopened, "t1")) {
		t.Fatal("restore without snapshot diverged from full replay")
	}
	if _, err := os.Stat(snap); err != nil {
		t.Fatalf("snapshot not rebuilt by the replay: %v", err)
	}
}

func TestCorruptSnapshotFallsBackToFullReplay(t *testing.T) {
	withCadence(t, 4)
	dir, _ := newTestFileStore(t)

	e, ctx := newFileEngine(t, dir)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Torn"})
	sendTurns(t, e, ctx, "t1", 1, 9)
	e.Close()

	snap := filepath.Join(dir, "snapshots", "t1.json")
	if err := os.WriteFile(snap, []byte(`{"version":1,"threadId":"t1","afterSeq":12,"offs`), 0o644); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reopened.Restore(context.Background(), "t1")
	if err != nil {
		t.Fatalf("restore over a torn snapshot: %v", err)
	}
	if !reflect.DeepEqual(restored, replayAll(t, reopened, "t1")) {
		t.Fatal("restore over a torn snapshot diverged from full replay")
	}
}

// A snapshot from a future format is ignored, not guessed at.
func TestFutureSnapshotVersionIsIgnored(t *testing.T) {
	withCadence(t, 4)
	dir, s := newTestFileStore(t)

	e, ctx := newFileEngine(t, dir)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Old"})
	sendTurns(t, e, ctx, "t1", 1, 9)
	e.Close()

	snap := filepath.Join(dir, "snapshots", "t1.json")
	if err := os.WriteFile(snap, []byte(`{"version":99,"threadId":"t1","afterSeq":12,"offset":400,"state":{"id":"t1","exists":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	restored, err := s.Restore(context.Background(), "t1")
	if err != nil {
		t.Fatalf("restore over a future snapshot: %v", err)
	}
	if !reflect.DeepEqual(restored, replayAll(t, s, "t1")) {
		t.Fatal("future snapshot should have been ignored")
	}
}

// A snapshot whose offset is past the end of the log cannot fold: the log is
// the truth, so the whole thing replays.
func TestSnapshotAheadOfLogReplaysInFull(t *testing.T) {
	withCadence(t, 4)
	dir, _ := newTestFileStore(t)

	e, ctx := newFileEngine(t, dir)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Offset"})
	sendTurns(t, e, ctx, "t1", 1, 9)
	e.Close()

	snap, err := os.ReadFile(filepath.Join(dir, "snapshots", "t1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var env threadSnapshot
	if err := json.Unmarshal(snap, &env); err != nil {
		t.Fatal(err)
	}
	env.Offset = 1 << 40
	rewritten, _ := json.Marshal(env)
	if err := os.WriteFile(filepath.Join(dir, "snapshots", "t1.json"), rewritten, 0o644); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reopened.Restore(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored, replayAll(t, reopened, "t1")) {
		t.Fatal("a snapshot ahead of its log should fall back to a full replay")
	}
}

// The tail after a snapshot is folded with the same torn-line tolerance as the
// log itself: an interrupted append costs its event, not the thread.
func TestRestoreSkipsTornTailAfterSnapshot(t *testing.T) {
	withCadence(t, 4)
	dir, _ := newTestFileStore(t)

	e, ctx := newFileEngine(t, dir)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Torn tail"})
	sendTurns(t, e, ctx, "t1", 1, 9)
	e.Close()

	f, err := os.OpenFile(filepath.Join(dir, "t1.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":900,"threadId":"t1","ty`)
	f.Close()

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reopened.Restore(context.Background(), "t1")
	if err != nil {
		t.Fatalf("restore should tolerate a torn tail: %v", err)
	}
	if !reflect.DeepEqual(restored, replayAll(t, reopened, "t1")) {
		t.Fatal("torn tail should be skipped, not folded")
	}
}

// Handoff and resumable sessions live behind json:"-" on the wire, but a full
// replay recovers them from the log — so the snapshot carries them explicitly,
// and a restore that used it must still hold them.
func TestSnapshotCarriesHandoffAndSessions(t *testing.T) {
	withCadence(t, 4)
	dir, s := newTestFileStore(t)
	ctx := context.Background()
	clock := func() time.Time { return time.Unix(0, 0).UTC() }

	payloads := []contracts.EventPayload{
		contracts.ThreadCreated{Title: "fork", Handoff: "## Team handoff\n- the team knew things"},
		contracts.PeerMailboxSet{Enabled: true},
		contracts.TaskDispatched{AgentID: "agent-hub", Name: "hub", Harness: contracts.HarnessClaude, Model: "m"},
		contracts.AgentSessionObserved{AgentID: "agent-hub", Session: "sess-1", Harness: contracts.HarnessClaude, Model: "m", StaticHash: "fp", Covers: "m9"},
	}
	for i := 0; i < 6; i++ {
		payloads = append(payloads, contracts.MessageSent{MessageID: fmt.Sprintf("m%d", i), Author: "user", Text: "hi"})
	}
	events, err := s.Append(ctx, "t1", payloads, clock)
	if err != nil {
		t.Fatal(err)
	}

	want := replayAll(t, s, "t1")
	if want.Handoff == "" {
		t.Fatal("test setup: handoff did not project")
	}
	last := events[len(events)-1].Seq
	if err := s.SaveSnapshot(ctx, "t1", want, last); err != nil {
		t.Fatalf("save: %v", err)
	}
	want.Messages = append(want.Messages, Message{ID: "m6", Author: "user", Text: "tail", Turn: 6, At: clock()}) // keep the model honest below

	// A tail lands after the fold point; the snapshot's Handoff and session
	// must survive into the restored state alongside it.
	if _, err := s.Append(ctx, "t1", []contracts.EventPayload{
		contracts.MessageSent{MessageID: "m6", Author: "user", Text: "tail"},
	}, clock); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Restore(ctx, "t1")
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got.Handoff != "## Team handoff\n- the team knew things" {
		t.Fatalf("handoff lost: %q", got.Handoff)
	}
	a := got.Agents["agent-hub"]
	if a.HarnessSession != "sess-1" || a.SessionHarness != contracts.HarnessClaude || a.SessionModel != "m" || a.SessionStaticHash != "fp" || a.SessionCovers != "m9" {
		t.Fatalf("session lost: %+v", contracts.AgentSession{ID: a.HarnessSession, Harness: a.SessionHarness, Model: a.SessionModel, StaticHash: a.SessionStaticHash, Covers: a.SessionCovers})
	}
	lastMsg := got.Messages[len(got.Messages)-1]
	if lastMsg.ID != "m6" {
		t.Fatalf("tail not folded: last message %+v", lastMsg)
	}
	if !reflect.DeepEqual(got, replayAll(t, reopened, "t1")) {
		t.Fatal("restored handoff/thread diverged from full replay")
	}
}

// A swept ghost must not leave a fold point behind, and a thread worth
// keeping keeps everything, snapshot included.
func TestDropEmptyThreadsRemovesStaleSnapshots(t *testing.T) {
	withCadence(t, 4)
	dir, s := newTestFileStore(t)
	ctx := context.Background()
	clock := func() time.Time { return time.Unix(0, 0).UTC() }

	if _, err := s.Append(ctx, "ghost", []contracts.EventPayload{
		contracts.ThreadCreated{Title: "unused"},
		contracts.PeerMailboxSet{Enabled: true},
	}, clock); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, "real", []contracts.EventPayload{
		contracts.ThreadCreated{Title: "kept", Draft: true},
		contracts.PeerMailboxSet{Enabled: true},
	}, clock); err != nil {
		t.Fatal(err)
	}
	// A stale fold point planted for the ghost, as an older version or a
	// crash could leave.
	snapDir := filepath.Join(dir, "snapshots")
	if err := os.MkdirAll(snapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ghostSnap := filepath.Join(snapDir, "ghost.json")
	if err := os.WriteFile(ghostSnap, []byte(`{"version":1,"threadId":"ghost","afterSeq":2,"offset":200,"state":{"id":"ghost","exists":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := s.DropEmptyThreads()
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0] != "ghost" {
		t.Fatalf("removed = %v, want the ghost", removed)
	}
	if _, err := os.Stat(ghostSnap); !os.IsNotExist(err) {
		t.Fatalf("ghost snapshot survived its log: %v", err)
	}
	if evs, err := s.Load(ctx, "real"); err != nil || len(evs) != 2 {
		t.Fatalf("kept thread's log: %d events, err %v", len(evs), err)
	}
}

// Regression: a snapshot decodes omitempty'd RoleRuntimes to nil, while the
// projector writes to that map without a nil check — a restored state must be
// indistinguishable from a replayed one. A role runtime set after a
// snapshot-only restore must project, not panic, and survive another restart.
func TestRoleRuntimeSetAfterSnapshotRestore(t *testing.T) {
	withCadence(t, 4)
	dir, _ := newTestFileStore(t)

	e, ctx := newFileEngine(t, dir)
	mustDispatch(t, e, ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Roles"})
	sendTurns(t, e, ctx, "t1", 1, 9) // crosses the cadence: snapshot with no role runtimes yet
	e.Close()

	e2, ctx2 := newFileEngine(t, dir) // restores from the snapshot
	mustDispatch(t, e2, ctx2, contracts.Command{
		Type: contracts.CmdRoleRuntimeSet, ThreadID: "t1",
		RoleRuntime: &contracts.RoleRuntimeSet{
			Role: contracts.RoleExecutor, Runtime: contracts.LeadRuntime{Model: "model-a"},
		},
	})
	st, err := e2.State(ctx2, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := st.RoleRuntimeFor(contracts.RoleExecutor); m.Model != "model-a" {
		t.Fatalf("executor model = %q, want model-a", m.Model)
	}
	e2.Close()

	e3, ctx3 := newFileEngine(t, dir) // folds the set from the snapshot's tail
	st3, err := e3.State(ctx3, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := st3.RoleRuntimeFor(contracts.RoleExecutor); m.Model != "model-a" {
		t.Fatalf("executor model after restart = %q, want model-a", m.Model)
	}
}

// A thread that never had a log restores to an empty state, exactly as the
// classic Load-and-project path did.
func TestRestoreOfThreadWithoutLog(t *testing.T) {
	_, s := newTestFileStore(t)
	st, err := s.Restore(context.Background(), "nope")
	if err != nil {
		t.Fatal(err)
	}
	if st == nil || st.Exists {
		t.Fatalf("restore of a logless thread = %+v, want an empty state", st)
	}
}
