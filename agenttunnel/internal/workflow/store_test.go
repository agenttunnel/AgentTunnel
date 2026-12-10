package workflow

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStoreRoundTripsAndStampsWorkflows(t *testing.T) {
	s := openStore(t)
	clock := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }

	saved, err := s.Save(authExample())
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !strings.HasPrefix(saved.ID, "wf-") || saved.Name != "Untitled workflow" || !saved.UpdatedAt.Equal(clock) {
		t.Fatalf("saved = id %q name %q updated %v", saved.ID, saved.Name, saved.UpdatedAt)
	}
	got, err := s.Get(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, saved) {
		t.Fatalf("round trip changed the workflow:\n got %+v\nwant %+v", got, saved)
	}

	list, err := s.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %d, %v", len(list), err)
	}
	if err := s.Delete(saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(saved.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestStoreRefusesInvalidWorkflowsAndPathLikeIDs(t *testing.T) {
	s := openStore(t)
	if _, err := s.Save(Workflow{ID: "ok", Nodes: []Node{node("d", KindDesign)}}); err == nil {
		t.Fatal("a workflow with no prompt was saved")
	}
	if _, err := s.Save(Workflow{ID: "../escape", Nodes: []Node{node("p", KindPrompt)}}); err == nil {
		t.Fatal("a path-like id was saved")
	}
	if _, err := s.Get("../escape"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get path-like = %v", err)
	}
	if err := s.Delete("../escape"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete path-like = %v", err)
	}
}

func TestRunKeepsItsOwnCopyOfTheDefinition(t *testing.T) {
	s := openStore(t)
	saved, err := s.Save(authExample())
	if err != nil {
		t.Fatal(err)
	}
	run, err := NewRun(saved, "", "p1", false, "build it", nil, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	Start(run)
	if err := s.SaveRun(run); err != nil {
		t.Fatal(err)
	}

	// Edit the saved definition after the run started: the run must not move.
	edited := Workflow{
		ID:    saved.ID,
		Nodes: []Node{node("p", KindPrompt), node("solo", KindImplement)},
		Edges: []Edge{edge("p", "solo")},
	}
	if _, err := s.Save(edited); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Def.Nodes) != len(authExample().Nodes) || got.Nodes["d"].Status != StatusRunning {
		t.Fatalf("run lost its copy: %d nodes, design %s", len(got.Def.Nodes), got.Nodes["d"].Status)
	}
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("Runs = %v, %v", runs, err)
	}
	if _, err := s.GetRun("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRun missing = %v", err)
	}
}

// The built-in template is valid, and it is seeded once: deleting it keeps it gone.
func TestSeedOnceAddsTheTemplateOnlyOnce(t *testing.T) {
	if err := Validate(Template()); err != nil {
		t.Fatalf("template does not validate: %v", err)
	}
	s := openStore(t)
	if err := s.SeedOnce(Template()); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("after seeding: %d workflows, %v", len(list), err)
	}
	if err := s.Delete(list[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedOnce(Template()); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List(); len(list) != 0 {
		t.Fatalf("a deleted template came back: %d workflows", len(list))
	}
}
