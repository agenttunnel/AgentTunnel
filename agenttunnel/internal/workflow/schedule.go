package workflow

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Schedule is a saved cron entry that starts a workflow run. Task and Inputs
// are the run's task template and its values; the transport renders the task
// with the inputs substituted each time the cron fires.
type Schedule struct {
	ID         string            `json:"id"`
	WorkflowID string            `json:"workflowId"`
	Cron       string            `json:"cron"`
	Task       string            `json:"task"`
	Inputs     map[string]string `json:"inputs,omitempty"`
	// ProjectID and General say where the run happens, the way they do for a
	// hand-started one. Exactly one shape is set.
	ProjectID string    `json:"projectId,omitempty"`
	General   bool      `json:"general,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// NextAt is the next fire time; the transport advances it before each run
	// starts, so a fire is attempted at most once. Zero means the schedule is
	// broken (its cron no longer parses) and never fires.
	NextAt time.Time `json:"nextAt"`
	// LastAt, LastRunID and LastError report the most recent fire.
	LastAt    time.Time `json:"lastAt,omitzero"`
	LastRunID string    `json:"lastRunId,omitempty"`
	LastError string    `json:"lastError,omitempty"`
}

// PrepareSchedule validates a schedule against the workflow it runs and stamps
// what cannot be known at fire time: the workflow id, the creation time and
// the first fire time. A schedule needs a place to run (a project, or the
// general flag), a cron that will eventually fire, and a task template whose
// {{refs}} may only read declared inputs — {{task}} and stage variables belong
// to a run, not to the shell that starts it.
func PrepareSchedule(def Workflow, s Schedule, now time.Time) (Schedule, error) {
	if err := Validate(def); err != nil {
		return s, err
	}
	if s.ProjectID == "" && !s.General {
		return s, errors.New("a scheduled run needs a project, or the general flag")
	}
	spec, err := ParseCron(s.Cron)
	if err != nil {
		return s, err
	}
	next := spec.Next(now)
	if next.IsZero() {
		return s, fmt.Errorf("cron %q never fires", s.Cron)
	}
	s.Task = strings.TrimSpace(s.Task)
	if s.Task == "" {
		return s, errors.New("a scheduled run needs a task template")
	}
	declared := map[string]bool{}
	for _, in := range def.Inputs {
		declared[in.Name] = true
	}
	for name := range s.Inputs {
		if !declared[name] {
			return s, fmt.Errorf("the workflow has no input %q", name)
		}
	}
	for _, ref := range RenderRefs(s.Task) {
		name, ok := strings.CutPrefix(ref, "input.")
		if !ok || name == "" || !declared[name] {
			return s, fmt.Errorf("the task template may only read {{input.name}} of a declared input, not {{%s}}", ref)
		}
	}
	if _, _, err := RenderScheduleTask(def, s); err != nil {
		return s, err
	}
	s.WorkflowID = def.ID
	s.CreatedAt = now
	s.NextAt = next
	s.ID, s.LastAt, s.LastRunID, s.LastError = "", time.Time{}, "", ""
	return s, nil
}

// RenderScheduleTask resolves a schedule's task: the template with input
// values substituted — defaults filling the blanks — and the same resolved
// inputs a hand-started run records.
func RenderScheduleTask(def Workflow, s Schedule) (string, map[string]string, error) {
	inputs, err := resolveInputs(def, s.Inputs)
	if err != nil {
		return "", nil, err
	}
	vars := make(map[string]string, len(inputs))
	for name, v := range inputs {
		vars["input."+name] = v
	}
	task := strings.TrimSpace(Render(s.Task, vars))
	if task == "" {
		return "", nil, errors.New("the task template renders to an empty task")
	}
	return task, inputs, nil
}
