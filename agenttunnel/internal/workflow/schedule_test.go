package workflow

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// scheduledWorkflow is the smallest valid workflow two stages can carry input
// defaults through.
func scheduledWorkflow() Workflow {
	return Workflow{
		Name:   "weekly",
		Inputs: []Input{{Name: "area", Default: "backend"}, {Name: "depth"}},
		Nodes: []Node{
			{ID: "p", Key: "p", Kind: KindPrompt, Prompt: "Task: {{task}} about {{input.area}}"},
			{ID: "d", Key: "design", Kind: KindDesign, Label: "Design"},
		},
		Edges: []Edge{{From: "p", To: "d"}},
	}
}

func TestPrepareSchedule(t *testing.T) {
	now := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	saved, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	def, err := saved.Save(scheduledWorkflow())
	if err != nil {
		t.Fatal(err)
	}

	sc, err := PrepareSchedule(def, Schedule{
		Cron: "0 9 * * 1", Task: "triage {{input.area}} at {{input.depth}}",
		Inputs: map[string]string{"area": "frontend"}, General: true,
	}, now)
	if err != nil {
		t.Fatalf("PrepareSchedule: %v", err)
	}
	if sc.WorkflowID != def.ID || sc.ID != "" {
		t.Fatalf("prepared schedule = %+v, want the workflow stamped and no id yet", sc)
	}
	if want := now.Add(7 * 24 * time.Hour); !sc.NextAt.Equal(want) {
		t.Fatalf("nextAt = %s, want the next Monday %s", sc.NextAt, want)
	}
	if !sc.CreatedAt.Equal(now) {
		t.Fatalf("createdAt = %s, want %s", sc.CreatedAt, now)
	}

	task, inputs, err := RenderScheduleTask(def, sc)
	if err != nil {
		t.Fatalf("RenderScheduleTask: %v", err)
	}
	// The outer whitespace the empty ref leaves behind is trimmed; the ref
	// itself renders blank, not as a leftover {{...}}.
	if task != "triage frontend at" {
		t.Fatalf("rendered task = %q, want the blank default to leave nothing behind", task)
	}
	if inputs["area"] != "frontend" || inputs["depth"] != "" {
		t.Fatalf("resolved inputs = %v, want the given value and the default", inputs)
	}
}

func TestPrepareScheduleRefuses(t *testing.T) {
	now := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	base := Schedule{Cron: "0 9 * * *", Task: "go", General: true}
	cases := []struct {
		name string
		def  Workflow
		mut  func(*Schedule)
		want string
	}{
		{name: "no project and not general", def: scheduledWorkflow(),
			mut: func(s *Schedule) { s.General = false }, want: "project"},
		{name: "unparseable cron", def: scheduledWorkflow(),
			mut: func(s *Schedule) { s.Cron = "nonsense" }, want: "five fields"},
		{name: "cron that never fires", def: scheduledWorkflow(),
			mut: func(s *Schedule) { s.Cron = "0 0 31 2 *" }, want: "never fires"},
		{name: "blank task", def: scheduledWorkflow(),
			mut: func(s *Schedule) { s.Task = "  " }, want: "task template"},
		{name: "undeclared input value", def: scheduledWorkflow(),
			mut: func(s *Schedule) { s.Inputs = map[string]string{"nope": "x"} }, want: `no input "nope"`},
		{name: "the task ref is circular", def: scheduledWorkflow(),
			mut: func(s *Schedule) { s.Task = "run {{task}}" }, want: "declared input"},
		{name: "a stage variable is not in scope", def: scheduledWorkflow(),
			mut: func(s *Schedule) { s.Task = "use {{design.risk}}" }, want: "declared input"},
		{name: "undeclared input ref", def: scheduledWorkflow(),
			mut: func(s *Schedule) { s.Task = "use {{input.nope}}" }, want: "declared input"},
		{name: "renders empty", def: Workflow{
			Name:   "blank",
			Inputs: []Input{{Name: "blank"}},
			Nodes: []Node{
				{ID: "p", Key: "p", Kind: KindPrompt, Prompt: "Task: {{task}}"},
				{ID: "d", Key: "design", Kind: KindDesign, Label: "Design"},
			},
			Edges: []Edge{{From: "p", To: "d"}},
		},
			mut:  func(s *Schedule) { s.Task = "{{input.blank}}" },
			want: "empty task"},
		{name: "the workflow itself is invalid", def: Workflow{Name: "x"},
			want: "at least one node"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := base
			if tc.mut != nil {
				tc.mut(&sc)
			}
			_, err := PrepareSchedule(tc.def, sc, now)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestScheduleStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A fresh store lists no schedules.
	if got, err := store.Schedules(); err != nil || got != nil {
		t.Fatalf("schedules on a fresh store = %v, %v, want none", got, err)
	}
	def, err := store.Save(scheduledWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	sc, err := PrepareSchedule(def, Schedule{
		Cron: "0 9 * * *", Task: "go", ProjectID: "proj",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.SaveSchedule(sc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(saved.ID, "sch-") || saved.NextAt != sc.NextAt {
		t.Fatalf("saved schedule = %+v, want an id and the prepared fire time", saved)
	}

	// A second store over the same directory sees the same entry.
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Schedules()
	if err != nil || len(got) != 1 || got[0].ID != saved.ID || got[0].Task != "go" {
		t.Fatalf("reopened schedules = %v, %v, want the saved entry", got, err)
	}
	one, err := reopened.Schedule(saved.ID)
	if err != nil || one.Cron != sc.Cron {
		t.Fatalf("Schedule(%s) = %+v, %v", saved.ID, one, err)
	}

	// Updating under the lock advances the fire time; a failing fn writes
	// nothing.
	updated, err := reopened.UpdateSchedule(saved.ID, func(cur *Schedule) error {
		cur.NextAt = cur.NextAt.Add(time.Hour)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.NextAt.Equal(sc.NextAt.Add(time.Hour)) {
		t.Fatalf("updated nextAt = %s", updated.NextAt)
	}
	if _, err := reopened.UpdateSchedule(saved.ID, func(*Schedule) error {
		return errors.New("abort")
	}); err == nil || err.Error() != "abort" {
		t.Fatalf("aborted update err = %v", err)
	}
	after, _ := reopened.Schedule(saved.ID)
	if !after.NextAt.Equal(updated.NextAt) {
		t.Fatalf("nextAt = %s after an aborted update, want %s", after.NextAt, updated.NextAt)
	}

	// Unscheduling removes the entry; a fire racing it gets ErrNotFound.
	if err := reopened.DeleteSchedule(saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.UpdateSchedule(saved.ID, func(*Schedule) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update after delete err = %v, want ErrNotFound", err)
	}
	if err := reopened.DeleteSchedule(saved.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete err = %v, want ErrNotFound", err)
	}
	for _, bad := range []string{"", "no/such", "UPPER", ".hidden"} {
		if _, err := reopened.Schedule(bad); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Schedule(%q) err = %v, want ErrNotFound", bad, err)
		}
	}
}

func TestDeletingAWorkflowRemovesItsSchedules(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	keep := scheduledWorkflow()
	keep.Name = "keep"
	gone := scheduledWorkflow()
	gone.Name = "gone"
	keep, err = store.Save(keep)
	if err != nil {
		t.Fatal(err)
	}
	gone, err = store.Save(gone)
	if err != nil {
		t.Fatal(err)
	}
	for _, def := range []Workflow{keep, gone} {
		sc, err := PrepareSchedule(def, Schedule{Cron: "0 9 * * *", Task: "go", General: true}, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.SaveSchedule(sc); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Delete(gone.ID); err != nil {
		t.Fatal(err)
	}
	left, err := store.Schedules()
	if err != nil || len(left) != 1 || left[0].WorkflowID != keep.ID {
		t.Fatalf("schedules after the workflow delete = %v, %v, want only the kept workflow's", left, err)
	}
}

// Schedules list oldest first, so a steady reader sees new entries append.
func TestSchedulesListOldestFirst(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	def := scheduledWorkflow()
	base := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	for i := range 3 {
		sc, err := PrepareSchedule(def, Schedule{Cron: "0 9 * * *", Task: "go", General: true, CreatedAt: base}, base.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		saved, err := store.SaveSchedule(sc)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			// Two entries with one creation time still order stably, by id.
			if _, err := store.SaveSchedule(sc); err != nil {
				t.Fatal(err)
			}
			_ = saved
		}
	}
	got, err := store.Schedules()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("schedules = %d, want 4", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i].CreatedAt.Before(got[i-1].CreatedAt) {
			t.Fatalf("schedules out of order: %s after %s", got[i].CreatedAt, got[i-1].CreatedAt)
		}
	}
}
