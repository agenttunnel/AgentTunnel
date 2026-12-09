package logstore

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

const defaultMaxEntries = 2000

// Store keeps each thread's output entries in a bounded in-memory buffer and
// mirrors every entry to that thread's JSONL file, so a thread's output survives
// a restart. Entries are keyed by thread, not agent: the team lead's id is fixed
// across threads, so an agent-keyed log would mix threads together.
type Store struct {
	dir string
	max int

	mu      sync.Mutex
	buffers map[contracts.ThreadID][]contracts.LogEntry
	loaded  map[contracts.ThreadID]bool
}

// New creates a log store rooted at dir.
func New(dir string) *Store {
	return &Store{
		dir:     dir,
		max:     defaultMaxEntries,
		buffers: map[contracts.ThreadID][]contracts.LogEntry{},
		loaded:  map[contracts.ThreadID]bool{},
	}
}

func (s *Store) fileFor(thread contracts.ThreadID) string {
	return filepath.Join(s.dir, "thread-output", sanitize(string(thread))+".log")
}

// sanitize makes an id safe to use as a file name. Ids are derived from
// model-supplied task names, so anything that could escape the directory (path
// separators, "..") is replaced.
func sanitize(id string) string {
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "_"
	}
	return out
}

// ensureLoaded fills a thread's buffer from its file the first time the thread
// is touched in this process, so the buffer always holds the newest entries
// including those written before a restart. Caller holds s.mu.
func (s *Store) ensureLoaded(thread contracts.ThreadID) {
	if s.loaded[thread] {
		return
	}
	s.loaded[thread] = true
	entries, _ := s.readFile(thread)
	if len(entries) > s.max {
		entries = entries[len(entries)-s.max:]
	}
	s.buffers[thread] = entries
}

// Append records an entry in memory (bounded) and on disk (append-only).
func (s *Store) Append(thread contracts.ThreadID, e contracts.LogEntry) error {
	s.mu.Lock()
	s.ensureLoaded(thread)
	buf := append(s.buffers[thread], e)
	if len(buf) > s.max {
		buf = buf[len(buf)-s.max:]
	}
	s.buffers[thread] = buf
	s.mu.Unlock()
	return s.appendFile(thread, e)
}

func (s *Store) appendFile(thread contracts.ThreadID, e contracts.LogEntry) error {
	path := s.fileFor(thread)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return err
}

// Entries returns a copy of a thread's bounded log, oldest first.
func (s *Store) Entries(thread contracts.ThreadID) []contracts.LogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoaded(thread)
	return append([]contracts.LogEntry(nil), s.buffers[thread]...)
}

// AgentEntries returns one agent's full output history within a thread, oldest
// first. It reads the thread's file rather than the bounded buffer, so a busy
// thread's other agents cannot evict this agent's older lines.
func (s *Store) AgentEntries(thread contracts.ThreadID, agent contracts.AgentID) []contracts.LogEntry {
	entries, _ := s.readFile(thread)
	var out []contracts.LogEntry
	for _, e := range entries {
		if e.AgentID == agent {
			out = append(out, e)
		}
	}
	return out
}

// AllAgentEntries returns every line a thread's agent has logged, past the
// buffer's bound, for writing the thread out as a harness session.
func (s *Store) AllAgentEntries(thread contracts.ThreadID, agent contracts.AgentID) []contracts.LogEntry {
	all, err := s.readFile(thread)
	if err != nil {
		return s.AgentEntries(thread, agent)
	}
	return slices.DeleteFunc(all, func(e contracts.LogEntry) bool { return e.AgentID != agent })
}

// Copy gives a new thread everything another has logged, as a fork of it.
func (s *Store) Copy(from, to contracts.ThreadID) error {
	data, err := os.ReadFile(s.fileFor(from))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	path := s.fileFor(to)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	// The buffer reloads from the file the next time the thread is read.
	delete(s.loaded, to)
	delete(s.buffers, to)
	return nil
}

// readFile reads a thread's persisted JSONL log.
func (s *Store) readFile(thread contracts.ThreadID) ([]contracts.LogEntry, error) {
	data, err := os.ReadFile(s.fileFor(thread))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []contracts.LogEntry
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e contracts.LogEntry
		if err := json.Unmarshal(line, &e); err != nil {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}
