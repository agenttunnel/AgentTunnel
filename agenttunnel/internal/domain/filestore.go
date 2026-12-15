package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// FileStore is an append-only JSONL event store: one file per thread under dir.
// It is the durable counterpart to MemoryStore, so a thread's history survives a
// restart and the read model can be rebuilt by replaying it. The log is the
// source of truth; derived fold-point snapshots (see SnapshotStore) live beside
// it in snapshots/ and only spare a cold start the full replay.
type FileStore struct {
	dir string

	mu  sync.Mutex
	seq map[contracts.ThreadID]int64
}

// NewFileStore opens (creating if needed) an event store rooted at dir.
func NewFileStore(dir string) (*FileStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &FileStore{dir: dir, seq: map[contracts.ThreadID]int64{}}, nil
}

func (s *FileStore) path(id contracts.ThreadID) string {
	return filepath.Join(s.dir, string(id)+".jsonl")
}

// Append writes events to the thread's log, assigning monotonic sequence numbers
// and syncing to disk before returning.
func (s *FileStore) Append(_ context.Context, threadID contracts.ThreadID, payloads []contracts.EventPayload, clock Clock) ([]contracts.Event, error) {
	if clock == nil {
		clock = time.Now
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.seq[threadID]; !ok {
		existing, err := s.loadLocked(threadID)
		if err != nil {
			return nil, err
		}
		var max int64
		for _, e := range existing {
			if e.Seq > max {
				max = e.Seq
			}
		}
		s.seq[threadID] = max
	}

	var buf bytes.Buffer
	out := make([]contracts.Event, 0, len(payloads))
	for _, payload := range payloads {
		s.seq[threadID]++
		ev := contracts.Event{Seq: s.seq[threadID], ThreadID: threadID, At: clock(), Payload: payload}
		data, err := json.Marshal(ev)
		if err != nil {
			return nil, err
		}
		buf.Write(data)
		buf.WriteByte('\n')
		out = append(out, ev)
	}

	f, err := os.OpenFile(s.path(threadID), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Write(buf.Bytes()); err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	return out, nil
}

// Load reads a thread's events. A torn final line (from an interrupted write) is
// skipped rather than failing the whole log.
func (s *FileStore) Load(_ context.Context, threadID contracts.ThreadID) ([]contracts.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked(threadID)
}

// snapshotCadence is how many appended events a thread accumulates between
// fold-point snapshots: crossing a multiple of it triggers a write. Event count
// is the natural unit — it is monotonic, already tracked per thread, and linear
// in replay cost. 4096 keeps a cold replay bounded by one fold window while
// amortizing the snapshot's marshalling and fsync across many turns; threads
// that never reach it replay fast enough to skip snapshots entirely. A var so
// tests can shrink it.
var snapshotCadence int64 = 4096

// crossedCadence reports whether the seq range (from, to] crosses a cadence
// boundary, which is when a snapshot is due.
func crossedCadence(from, to int64) bool {
	return from/snapshotCadence != to/snapshotCadence
}

// snapshotFormatVersion gates the snapshot envelope; a mismatched version is
// ignored rather than decoded, so a future format change degrades to a full
// replay instead of a misread fold point.
const snapshotFormatVersion = 1

// threadSnapshot is the envelope persisted at snapshots/<id>.json. AfterSeq is
// the newest event the embedded state already covers; Offset is the byte offset
// of the first event after it — the log is append-only, so the bytes from
// Offset to EOF are exactly the tail, and events are still filtered by Seq
// defensively. Handoff and Sessions carry what the state's JSON tags hide from
// the wire (ThreadState.Handoff and Agent.Session*) but a full replay recovers
// from the log, so folding without them would diverge.
type threadSnapshot struct {
	Version  int                                    `json:"version"`
	ThreadID contracts.ThreadID                     `json:"threadId"`
	AfterSeq int64                                  `json:"afterSeq"`
	Offset   int64                                  `json:"offset"`
	State    *ThreadState                           `json:"state"`
	Handoff  string                                 `json:"handoff,omitempty"`
	Sessions map[contracts.AgentID]agentSessionInfo `json:"sessions,omitempty"`
}

// agentSessionInfo is the resumable harness session of one agent, kept in the
// snapshot for the same reason as Handoff.
type agentSessionInfo struct {
	Harness    contracts.Harness `json:"harness,omitempty"`
	Model      string            `json:"model,omitempty"`
	StaticHash string            `json:"staticHash,omitempty"`
	Covers     string            `json:"covers,omitempty"`
}

func (s *FileStore) snapshotPath(id contracts.ThreadID) string {
	return filepath.Join(s.dir, "snapshots", string(id)+".json")
}

// Restore builds a thread's read model from a fold-point snapshot plus the
// events after it. The JSONL log stays the source of truth: a snapshot that is
// missing, torn, foreign, wrong-versioned, or ahead of a shorter log is
// ignored and the full log replays instead — never a lost event. A thread with
// no log yields a fresh empty state, so Restore is a drop-in for Load+Project.
func (s *FileStore) Restore(_ context.Context, threadID contracts.ThreadID) (*ThreadState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snap := s.readSnapshotLocked(threadID)
	if snap != nil {
		// The snapshot only folds when the log still backs it: present, and at
		// least as long as it was when the snapshot was written. Only the tail
		// is read — the snapshot's offset is where the events after it begin.
		if fi, err := os.Stat(s.path(threadID)); err == nil && fi.Size() >= snap.Offset {
			st := snap.State
			st.Handoff = snap.Handoff
			for id, sess := range snap.Sessions {
				if a, ok := st.Agents[id]; ok {
					a.SessionHarness, a.SessionModel = sess.Harness, sess.Model
					a.SessionStaticHash, a.SessionCovers = sess.StaticHash, sess.Covers
					st.Agents[id] = a
				}
			}
			reseedStateMaps(st)
			tail, err := readFrom(s.path(threadID), snap.Offset)
			if err != nil {
				return nil, err
			}
			last, err := foldInto(st, tail, snap.AfterSeq)
			if err != nil {
				return nil, err
			}
			if last < snap.AfterSeq {
				last = snap.AfterSeq
			}
			s.refreshSnapshotLocked(threadID, st, snap.AfterSeq, last)
			return st, nil
		}
	}

	events, err := s.loadLocked(threadID)
	if err != nil {
		return nil, err
	}
	st := NewThreadState(threadID)
	var last int64
	for _, ev := range events {
		if err := Project(st, ev); err != nil {
			return nil, err
		}
		if ev.Seq > last {
			last = ev.Seq
		}
	}
	s.refreshSnapshotLocked(threadID, st, 0, last)
	return st, nil
}

// reseedStateMaps restores what a JSON round trip drops: empty maps behind
// omitempty that a replayed state gets from NewThreadState — and that the
// projector writes to without nil checks (RoleRuntimes above all). A restored
// state must be indistinguishable from a replayed one, nil-vs-empty included.
func reseedStateMaps(st *ThreadState) {
	if st.Agents == nil {
		st.Agents = make(map[contracts.AgentID]contracts.Agent)
	}
	if st.Usage == nil {
		st.Usage = make(map[contracts.AgentID]contracts.AgentUsage)
	}
	if st.Steps == nil {
		st.Steps = make(map[contracts.AgentID][]UsageStep)
	}
	if st.Shared == nil {
		st.Shared = make(map[string]string)
	}
	if st.SharedAuthors == nil {
		st.SharedAuthors = make(map[string]contracts.AgentID)
	}
	if st.RoleRuntimes == nil {
		st.RoleRuntimes = make(map[string]contracts.LeadRuntime)
	}
	for i := range st.Turns {
		if st.Turns[i].Agents == nil {
			st.Turns[i].Agents = make(map[contracts.AgentID]contracts.TokenUsage)
		}
	}
}

// readFrom returns the bytes of path from offset on. The tail after a fold
// point is all a snapshot needs of the log, so the head is never read.
func readFrom(path string, offset int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// foldInto projects the event lines in data whose Seq exceeds afterSeq onto st,
// skipping torn lines the way loadLocked does and re-projecting nothing that
// the snapshot already covers. It returns the newest Seq seen, or afterSeq.
func foldInto(st *ThreadState, data []byte, afterSeq int64) (int64, error) {
	last := afterSeq
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev contracts.Event
		if err := json.Unmarshal(line, &ev); err != nil {
			continue // torn tail: skip it rather than lose the thread
		}
		if ev.Seq <= afterSeq {
			continue
		}
		if err := Project(st, ev); err != nil {
			return last, err
		}
		if ev.Seq > last {
			last = ev.Seq
		}
	}
	return last, nil
}

// refreshSnapshotLocked rewrites the fold point when the replay crossed a
// cadence boundary since the one on disk — the same rule the engine applies on
// append — so a deleted or torn snapshot is rebuilt by the traffic that would
// have written it. Best-effort: a snapshot is a hint, not a promise.
func (s *FileStore) refreshSnapshotLocked(threadID contracts.ThreadID, st *ThreadState, had, now int64) {
	if !crossedCadence(had, now) {
		return
	}
	_ = s.saveSnapshotLocked(threadID, st, now)
}

// SaveSnapshot persists state as the thread's fold point at afterSeq. It is
// written atomically — temp file, fsync, rename — so an interrupted write
// leaves the previous snapshot (or none) rather than a torn one. The caller is
// responsible for the state being stable while it marshals.
func (s *FileStore) SaveSnapshot(_ context.Context, threadID contracts.ThreadID, state *ThreadState, afterSeq int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveSnapshotLocked(threadID, state, afterSeq)
}

func (s *FileStore) saveSnapshotLocked(threadID contracts.ThreadID, state *ThreadState, afterSeq int64) error {
	if state == nil || !state.Exists || afterSeq <= 0 {
		return nil
	}
	snap := threadSnapshot{
		Version:  snapshotFormatVersion,
		ThreadID: threadID,
		AfterSeq: afterSeq,
		State:    state,
		Handoff:  state.Handoff,
	}
	for id, a := range state.Agents {
		if a.SessionHarness == "" && a.SessionModel == "" && a.SessionStaticHash == "" && a.SessionCovers == "" {
			continue
		}
		if snap.Sessions == nil {
			snap.Sessions = map[contracts.AgentID]agentSessionInfo{}
		}
		snap.Sessions[id] = agentSessionInfo{
			Harness: a.SessionHarness, Model: a.SessionModel,
			StaticHash: a.SessionStaticHash, Covers: a.SessionCovers,
		}
	}
	// The offset is taken under the store lock, after the append that produced
	// afterSeq: appends extend the file in whole lines, so the bytes from here
	// are the tail. Events raced in past afterSeq are folded by the Seq filter.
	if fi, err := os.Stat(s.path(threadID)); err == nil {
		snap.Offset = fi.Size()
	}

	dir := filepath.Join(s.dir, "snapshots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, string(threadID)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // a no-op once the rename below succeeds
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		return err
	}
	if err := os.Rename(name, s.snapshotPath(threadID)); err != nil {
		return err
	}
	// The rename itself should survive a crash too; best-effort, like the log.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// readSnapshotLocked loads the thread's fold point, returning nil when there is
// none usable: absent, torn, another thread's, or a format from the future. A
// bad snapshot is ignored, never fatal — the log replays fine without it, and
// the next cadence crossing overwrites it.
func (s *FileStore) readSnapshotLocked(threadID contracts.ThreadID) *threadSnapshot {
	data, err := os.ReadFile(s.snapshotPath(threadID))
	if err != nil {
		return nil
	}
	var snap threadSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil
	}
	if snap.Version != snapshotFormatVersion || snap.ThreadID != threadID || snap.State == nil {
		return nil
	}
	if snap.AfterSeq < 0 || snap.Offset < 0 {
		return nil
	}
	return &snap
}

func (s *FileStore) loadLocked(threadID contracts.ThreadID) ([]contracts.Event, error) {
	data, err := os.ReadFile(s.path(threadID))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var out []contracts.Event
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev contracts.Event
		if err := json.Unmarshal(line, &ev); err != nil {
			continue // torn or unknown event: skip it rather than lose the thread
		}
		out = append(out, ev)
	}
	return out, nil
}

// Threads lists the threads with a durable log.
func (s *FileStore) Threads(_ context.Context) ([]contracts.ThreadID, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var out []contracts.ThreadID
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		out = append(out, contracts.ThreadID(strings.TrimSuffix(name, ".jsonl")))
	}
	return out, nil
}

// DropEmptyThreads removes the event logs of threads whose only events are
// their creation ones — threads that were created and never used. Creation is
// provisional now and writes nothing, but logs written by older versions keep
// these ghosts; this reclaims them. Returns the ids removed.
func (s *FileStore) DropEmptyThreads() ([]contracts.ThreadID, error) {
	ctx := context.Background()
	ids, err := s.Threads(ctx)
	if err != nil {
		return nil, err
	}
	var removed []contracts.ThreadID
	for _, id := range ids {
		events, err := s.Load(ctx, id)
		if err != nil {
			// A torn or unreadable log is not the caller's problem here; leave it.
			continue
		}
		empty := true
		for _, ev := range events {
			switch p := ev.Payload.(type) {
			case contracts.ThreadCreated:
				// A draft is the user's unfinished work, not a ghost.
				if p.Draft {
					empty = false
				}
			case contracts.PeerMailboxSet, contracts.AutopilotSet:
			case contracts.ThreadScheduled:
				// A scheduled thread has not run yet: creation plus the
				// schedule can be its whole log, and the scheduler still
				// needs to fire it.
				empty = false
			default:
				empty = false
			}
		}
		if !empty {
			continue
		}
		if err := os.Remove(s.path(id)); err == nil {
			// A fold point is derived state, but it must not outlive its log:
			// a snapshot of a swept log is garbage.
			os.Remove(s.snapshotPath(id))
			removed = append(removed, id)
		}
	}
	return removed, nil
}
