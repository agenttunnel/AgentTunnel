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
	"strings"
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
	if err := os.MkdirAll(filepath.Join(dir, "schedules"), 0o755); err != nil {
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

// Delete removes a workflow definition and the schedules that run it. Runs
// keep their own copy, so their history survives it.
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
	if err != nil {
		return err
	}
	for _, sc := range s.schedulesLocked() {
		if sc.WorkflowID == id {
			if err := os.Remove(s.schedulePath(sc.ID)); err != nil {
				return err
			}
		}
	}
	return nil
}

// SaveSchedule stores a schedule, assigning an id to a new one. The caller has
// already run PrepareSchedule; the store only writes what it was handed.
func (s *Store) SaveSchedule(sc Schedule) (Schedule, error) {
	if sc.ID == "" {
		sc.ID = newID("sch")
	}
	if !idRe.MatchString(sc.ID) {
		return sc, fmt.Errorf("schedule id %q is not allowed", sc.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return sc, writeJSON(s.schedulePath(sc.ID), sc)
}

// Schedule returns the schedule with id.
func (s *Store) Schedule(id string) (Schedule, error) {
	var sc Schedule
	if !idRe.MatchString(id) {
		return sc, fmt.Errorf("schedule %q: %w", id, ErrNotFound)
	}
	sc, err := readSchedule(s.schedulePath(id))
	if err != nil {
		return sc, err
	}
	return sc, nil
}

// Schedules returns every saved schedule, oldest first.
func (s *Store) Schedules() ([]Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.schedulesLocked(), nil
}

// schedulesLocked lists every schedule, oldest first. The caller holds mu.
func (s *Store) schedulesLocked() []Schedule {
	entries, err := os.ReadDir(filepath.Join(s.dir, "schedules"))
	if err != nil {
		// A store with no schedule yet has no directory to read.
		return nil
	}
	var out []Schedule
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		sc, err := readSchedule(filepath.Join(s.dir, "schedules", e.Name()))
		if err != nil {
			continue
		}
		out = append(out, sc)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.CreatedAt.Equal(b.CreatedAt) {
			return strings.Compare(a.ID, b.ID) < 0
		}
		return a.CreatedAt.Before(b.CreatedAt)
	})
	return out
}

// UpdateSchedule read-modify-writes one schedule under the store lock. The
// store hands fn the current entry; fn returning an error aborts with nothing
// written. An entry deleted under the update answers ErrNotFound, so a fire
// racing an unschedule can never resurrect its entry.
func (s *Store) UpdateSchedule(id string, fn func(*Schedule) error) (Schedule, error) {
	if !idRe.MatchString(id) {
		return Schedule{}, fmt.Errorf("schedule %q: %w", id, ErrNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, err := readSchedule(s.schedulePath(id))
	if err != nil {
		return Schedule{}, err
	}
	if err := fn(&sc); err != nil {
		return Schedule{}, err
	}
	return sc, writeJSON(s.schedulePath(id), sc)
}

// DeleteSchedule removes one schedule. Its workflow and runs are untouched.
func (s *Store) DeleteSchedule(id string) error {
	if !idRe.MatchString(id) {
		return fmt.Errorf("schedule %q: %w", id, ErrNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(s.schedulePath(id))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("schedule %q: %w", id, ErrNotFound)
	}
	return err
}

func (s *Store) schedulePath(id string) string {
	return filepath.Join(s.dir, "schedules", id+".json")
}

func readSchedule(path string) (Schedule, error) {
	var sc Schedule
	if err := readJSON(path, &sc); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return sc, ErrNotFound
		}
		return sc, err
	}
	return sc, nil
}

// NewRunID returns an id for a run its caller has not saved yet, so the run
// can be named before it is stored.
func (s *Store) NewRunID() string { return newID("run") }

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
