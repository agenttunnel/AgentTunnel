package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// errWorkflowsOff is what a gated workflow entry point answers while the
// experimental setting is off.
var errWorkflowsOff = errors.New("workflows are experimental; enable them in Settings")

// workflowRPC serves the workflow.* methods. Saving, duplicating, starting a
// run, editing one and scheduling one are the gated entry points. Reading,
// deleting, deciding, stopping, asking and unscheduling stay open, so a run
// already in flight keeps moving and stays answerable when the setting is
// turned off, and a schedule can still be taken down.
func (d *Dispatcher) workflowRPC(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if d.workflows == nil {
		return nil, errors.New("workflows are unavailable")
	}
	gated := method == "workflow.save" || method == "workflow.duplicate" ||
		method == "workflow.run" || method == "workflow.runEdit" || method == "workflow.schedule"
	if gated && (d.settings == nil || !d.settings.Workflows()) {
		return nil, errWorkflowsOff
	}
	switch method {
	case "workflow.list":
		// A fresh store starts with the built-in template; it is seeded once.
		if err := d.workflows.SeedOnce(workflow.Template()); err != nil {
			d.auditLog("workflow.seed.failed", map[string]any{"error": err.Error()})
		}
		return d.workflows.List()

	case "workflow.get":
		var p struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return d.workflows.Get(p.ID)

	case "workflow.save":
		var w workflow.Workflow
		if err := decode(raw, &w); err != nil {
			return nil, err
		}
		return d.workflows.Save(w)

	case "workflow.delete":
		var p struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, d.workflows.Delete(p.ID)

	case "workflow.duplicate":
		var p struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		w, err := d.workflows.Get(p.ID)
		if err != nil {
			return nil, err
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = strings.TrimSpace(w.Name) + " copy"
		}
		w.ID = ""
		w.Name = name
		return d.workflows.Save(w)

	case "workflow.run":
		var p struct {
			WorkflowID string `json:"workflowId"`
			// ThreadID is the thread the run shows on: the composer it was
			// started from. Blank opens a new thread.
			ThreadID  string            `json:"threadId"`
			ProjectID string            `json:"projectId"`
			General   bool              `json:"general"`
			Task      string            `json:"task"`
			Inputs    map[string]string `json:"inputs"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if p.ThreadID == "" && p.ProjectID == "" && !p.General {
			return nil, errors.New("a run needs a project, the general flag, or the thread it shows on")
		}
		def, err := d.workflows.Get(p.WorkflowID)
		if err != nil {
			return nil, err
		}
		r, err := d.WorkflowBegin(ctx, WorkflowStart{
			Def: def, Task: p.Task, Inputs: p.Inputs,
			ThreadID: p.ThreadID, ProjectID: p.ProjectID, General: p.General,
		})
		if err != nil {
			return nil, err
		}
		return r, nil

	case "workflow.runs":
		// Active asks for the runs in flight only. The desktop's thread lists
		// read it on every change, so it must not carry the whole history.
		var p struct {
			Active bool `json:"active"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		runs, err := d.WorkflowRuns(p.Active)
		if err != nil {
			return nil, err
		}
		if runs == nil {
			runs = []*workflow.Run{}
		}
		return runs, nil

	case "workflow.runGet":
		var p struct {
			RunID string `json:"runId"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		d.wf.mu.Lock()
		defer d.wf.mu.Unlock()
		r, err := d.wfRunOf(p.RunID)
		if err != nil {
			return nil, err
		}
		return wfCopy(r), nil

	case "workflow.decide":
		var p struct {
			RunID  string `json:"runId"`
			NodeID string `json:"nodeId"`
			Action string `json:"action"`
			Text   string `json:"text"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		kind := workflow.DecisionKind(p.Action)
		switch kind {
		case workflow.DecideApprove, workflow.DecideRevise, workflow.DecideRetry, workflow.DecidePick:
		default:
			return nil, fmt.Errorf("unknown decision %q", p.Action)
		}
		return d.WorkflowDecide(ctx, p.RunID, p.NodeID, workflow.Decision{Action: kind, Text: p.Text})

	case "workflow.runEdit":
		// Def replaces the run's own copy of the workflow; the saved workflow
		// is untouched.
		var p struct {
			RunID string            `json:"runId"`
			Def   workflow.Workflow `json:"def"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return d.WorkflowEdit(ctx, p.RunID, p.Def)

	case "workflow.ask":
		// The run's monitor: a question is answered from a snapshot of the
		// run while it keeps moving. The run is detached under the runner's
		// lock, so the model call never blocks the runner driving the run on.
		var p struct {
			RunID    string `json:"runId"`
			Question string `json:"question"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.Question) == "" {
			return nil, errors.New("question is required")
		}
		if d.runner == nil {
			return nil, errors.New("workflow questions are unavailable")
		}
		d.wf.mu.Lock()
		r, err := d.wfRunOf(p.RunID)
		if err != nil {
			d.wf.mu.Unlock()
			return nil, err
		}
		snap := wfCopy(r)
		d.wf.mu.Unlock()
		answer, err := d.runner.WorkflowAsk(ctx, snap, p.Question)
		if err != nil {
			return nil, err
		}
		return map[string]any{"answer": answer}, nil

	case "workflow.stop":
		var p struct {
			RunID string `json:"runId"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return d.WorkflowStop(p.RunID)

	case "workflow.schedule":
		var p struct {
			WorkflowID string            `json:"workflowId"`
			Cron       string            `json:"cron"`
			Task       string            `json:"task"`
			Inputs     map[string]string `json:"inputs"`
			ProjectID  string            `json:"projectId"`
			General    bool              `json:"general"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		def, err := d.workflows.Get(p.WorkflowID)
		if err != nil {
			return nil, err
		}
		sc, err := workflow.PrepareSchedule(def, workflow.Schedule{
			Cron: p.Cron, Task: p.Task, Inputs: p.Inputs,
			ProjectID: p.ProjectID, General: p.General,
		}, d.clock())
		if err != nil {
			return nil, err
		}
		return d.workflows.SaveSchedule(sc)

	case "workflow.schedules":
		return d.workflows.Schedules()

	case "workflow.unschedule":
		var p struct {
			ScheduleID string `json:"scheduleId"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, d.workflows.DeleteSchedule(p.ScheduleID)
	}
	return nil, fmt.Errorf("unknown workflow method %q", method)
}

// route sends the workflow scheduling methods to the workflow dispatcher and
// every other method to the dispatch switch in handle. The switch is being
// restructured in parallel; new entry points reach Handle through here instead
// of extending its case list.
func (d *Dispatcher) route(ctx context.Context, req Request) (any, error) {
	switch req.Method {
	case "workflow.schedule", "workflow.unschedule", "workflow.schedules", "workflow.runEdit":
		return d.workflowRPC(ctx, req.Method, req.Params)
	case "cluster.list", "cluster.sync", "cluster.overview", "cluster.resources",
		"cluster.resource", "cluster.describe", "cluster.logs", "cluster.context", "cluster.kubectl":
		return d.clusterRPC(ctx, req)
	}
	return d.handle(ctx, req)
}

// WorkflowRuns lists runs, most recently started first. With active set, only
// the runs in flight. They come from the runner while it holds them; a runner
// that has not started, or failed to load, leaves the store to answer.
func (d *Dispatcher) WorkflowRuns(active bool) ([]*workflow.Run, error) {
	if !active {
		return d.workflows.Runs()
	}
	runs := d.wfActiveRuns()
	if len(runs) > 0 {
		return runs, nil
	}
	all, err := d.workflows.Runs()
	if err != nil {
		return nil, err
	}
	runs = runs[:0]
	for _, r := range all {
		if r.Status == workflow.RunActive {
			runs = append(runs, wfCopy(r))
		}
	}
	return runs, nil
}

// WorkflowStop ends a run. Its turns already in flight finish on their own.
func (d *Dispatcher) WorkflowStop(runID string) (*workflow.Run, error) {
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	r, err := d.wfRunOf(runID)
	if err != nil {
		return nil, err
	}
	workflow.Stop(r)
	d.wfPersist(r)
	return wfCopy(r), nil
}

// wfCopy returns a snapshot of a run. The runner keeps mutating its own copy
// under the lock, so anything handed out must be detached from it.
func wfCopy(r *workflow.Run) *workflow.Run {
	raw, err := json.Marshal(r)
	if err != nil {
		panic(err)
	}
	var out workflow.Run
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return &out
}
