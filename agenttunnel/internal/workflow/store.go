package workflow

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"sync"
	"time"
)

// ErrNotFound reports a workflow or run id with nothing stored under it.
var ErrNotFound = errors.New("not found")

// Store keeps workflow definitions and runs as JSON files: definitions as
// dir/<id>.json, runs as dir/runs/<id>.json. Every write goes to a temporary
// file that is renamed into place, so a crash never leaves a half-written file.
type Store struct {
	dir string
	now func() time.Time

	mu sync.Mutex
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Open returns the store rooted at dir, creating it when missing.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "runs"), 0o755); err != nil {
		return nil, err
	}
	return &Store{dir: dir, now: time.Now}, nil
}

// List returns every saved workflow, most recently changed first.
func (s *Store) List() ([]Workflow, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var out []Workflow
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		var w Workflow
		if err := readJSON(filepath.Join(s.dir, e.Name()), &w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// Get returns the workflow with id.
func (s *Store) Get(id string) (Workflow, error) {
	var w Workflow
	if !idRe.MatchString(id) {
		return w, fmt.Errorf("workflow %q: %w", id, ErrNotFound)
	}
	if err := readJSON(filepath.Join(s.dir, id+".json"), &w); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return w, fmt.Errorf("workflow %q: %w", id, ErrNotFound)
		}
		return w, err
	}
	return w, nil
}

// Save validates w and stores it, assigning an id to a new workflow and
// stamping its UpdatedAt. It returns the stored copy.
func (s *Store) Save(w Workflow) (Workflow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(w)
}

func (s *Store) saveLocked(w Workflow) (Workflow, error) {
	if err := Validate(w); err != nil {
		return w, err
	}
	if w.ID == "" {
		w.ID = newID("wf")
	}
	if !idRe.MatchString(w.ID) {
		return w, fmt.Errorf("workflow id %q is not allowed", w.ID)
	}
	if w.Name == "" {
		w.Name = "Untitled workflow"
	}
	w.UpdatedAt = s.now().UTC()
	return w, writeJSON(filepath.Join(s.dir, w.ID+".json"), w)
}

// SeedOnce saves w as a starting point the first time the store is used. A
// store that was seeded before, or that already holds workflows, is left as the
// user has it, so deleting the template does not bring it back.
func (s *Store) SeedOnce(w Workflow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	marker := filepath.Join(s.dir, ".seeded")
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			return os.WriteFile(marker, nil, 0o644)
		}
	}
	if _, err := s.saveLocked(w); err != nil {
		return err
	}
	return os.WriteFile(marker, nil, 0o644)
}

// Delete removes a workflow definition. Runs keep their own copy, so their
// history survives it.
func (s *Store) Delete(id string) error {
	if !idRe.MatchString(id) {
		return fmt.Errorf("workflow %q: %w", id, ErrNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(filepath.Join(s.dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("workflow %q: %w", id, ErrNotFound)
	}
	return err
}

// SaveRun stores a run's state. A run with no id gets one.
func (s *Store) SaveRun(r *Run) error {
	if r.ID == "" {
		r.ID = newID("run")
	}
	if !idRe.MatchString(r.ID) {
		return fmt.Errorf("run id %q is not allowed", r.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeJSON(s.runPath(r.ID), r)
}

// GetRun returns the run with id.
func (s *Store) GetRun(id string) (*Run, error) {
	if !idRe.MatchString(id) {
		return nil, fmt.Errorf("run %q: %w", id, ErrNotFound)
	}
	var r Run
	if err := readJSON(s.runPath(id), &r); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("run %q: %w", id, ErrNotFound)
		}
		return nil, err
	}
	return &r, nil
}

// Runs returns every stored run, most recently started first.
func (s *Store) Runs() ([]*Run, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, "runs"))
	if err != nil {
		return nil, err
	}
	var out []*Run
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		var r Run
		if err := readJSON(filepath.Join(s.dir, "runs", e.Name()), &r); err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	slices.SortFunc(out, func(a, b *Run) int { return b.StartedAt.Compare(a.StartedAt) })
	return out, nil
}

func (s *Store) runPath(id string) string {
	return filepath.Join(s.dir, "runs", id+".json")
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// writeJSON writes v to a temporary sibling and renames it over path.
func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
