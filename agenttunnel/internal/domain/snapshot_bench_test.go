package domain

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// benchEventCount is the synthetic history: ~50k events on one thread, the
// shape a long-lived agent thread takes on. The mix mirrors real traffic —
// mostly agent messages, a user turn every 500 events.
const benchEventCount = 50_000

// benchThread writes the synthetic history and returns a store over it.
func benchThread(tb testing.TB) *FileStore {
	tb.Helper()
	dir := filepath.Join(tb.TempDir(), "threads")
	s, err := NewFileStore(dir)
	if err != nil {
		tb.Fatalf("open: %v", err)
	}
	payloads := make([]contracts.EventPayload, 0, benchEventCount+1)
	payloads = append(payloads, contracts.ThreadCreated{Title: "bench"})
	for i := 0; i < benchEventCount; i++ {
		author := "agent-7"
		if i%500 == 0 {
			author = "user"
		}
		payloads = append(payloads, contracts.MessageSent{
			MessageID: fmt.Sprintf("m%d", i), Author: author,
			Text: fmt.Sprintf("message %d: the agent explains what it is doing and why, roughly a hundred characters of transcript.", i),
		})
	}
	if _, err := s.Append(context.Background(), "bench", payloads, func() time.Time { return time.Unix(0, 0).UTC() }); err != nil {
		tb.Fatalf("append: %v", err)
	}
	return s
}

func benchRestore(tb testing.TB, s *FileStore, wantMessages int) *ThreadState {
	tb.Helper()
	st, err := s.Restore(context.Background(), "bench")
	if err != nil {
		tb.Fatalf("restore: %v", err)
	}
	if len(st.Messages) != wantMessages {
		tb.Fatalf("messages = %d, want %d", len(st.Messages), wantMessages)
	}
	return st
}

// BenchmarkThreadReplayFullLog is the cold start a snapshot replaces: the
// whole JSONL log unparses and projects, every time. Cadence is disabled so
// the measurement is pure replay, not the snapshot it would write.
func BenchmarkThreadReplayFullLog(b *testing.B) {
	orig := snapshotCadence
	snapshotCadence = 1 << 62
	defer func() { snapshotCadence = orig }()

	s := benchThread(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchRestore(b, s, benchEventCount)
	}
}

// BenchmarkThreadReplayFromSnapshot is the cold start with a fold point: load
// the snapshot, seek to its offset, fold nothing (the log has not grown since
// it was written). This is the steady-state restart of a long-lived thread.
func BenchmarkThreadReplayFromSnapshot(b *testing.B) {
	s := benchThread(b)
	benchRestore(b, s, benchEventCount) // primes the fold point at the log's end
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchRestore(b, s, benchEventCount)
	}
}

// BenchmarkThreadReplayFromSnapshotWithTail folds a live-sized tail: the log
// grew by a turn's worth of events (100) after the fold point, as it would
// have between two restarts.
func BenchmarkThreadReplayFromSnapshotWithTail(b *testing.B) {
	s := benchThread(b)
	benchRestore(b, s, benchEventCount)
	clock := func() time.Time { return time.Unix(0, 0).UTC() }
	for i := 0; i < 100; i++ {
		if _, err := s.Append(context.Background(), "bench", []contracts.EventPayload{
			contracts.MessageSent{MessageID: fmt.Sprintf("t%d", i), Author: "agent-7", Text: "a message in the tail"},
		}, clock); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchRestore(b, s, benchEventCount+100)
	}
}

// TestBenchmarkSetupKeepsFidelity pins that the benchmark's synthetic thread
// restores identically from its snapshot and from a full replay, so the numbers
// measure a correct path.
func TestBenchmarkSetupKeepsFidelity(t *testing.T) {
	s := benchThread(t)
	benchRestore(t, s, benchEventCount)
	if !reflect.DeepEqual(benchRestore(t, s, benchEventCount), replayAll(t, s, "bench")) {
		t.Fatal("snapshot restore of the bench thread diverged from full replay")
	}
}
