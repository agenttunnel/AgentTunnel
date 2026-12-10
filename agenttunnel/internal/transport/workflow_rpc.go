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

// workflowRPC serves the workflow.* methods. Saving, duplicating and starting a
// run are the gated entry points. Reading, deleting, deciding and stopping stay
// open, so a run already in flight keeps moving when the setting is turned off.
func (d *Dispatcher) workflowRPC(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if d.workflows == nil {
		return nil, errors.New("workflows are unavailable")
	}
	gated := method == "workflow.save" || method == "workflow.duplicate" || method == "workflow.run"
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
			WorkflowID string            `json:"workflowId"`
			ProjectID  string            `json:"projectId"`
			General    bool              `json:"general"`
			Task       string            `json:"task"`
			Inputs     map[string]string `json:"inputs"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if p.ProjectID == "" && !p.General {
			return nil, errors.New("a run needs a project, or the general flag")
		}
		def, err := d.workflows.Get(p.WorkflowID)
		if err != nil {
			return nil, err
		}
		r, err := d.WorkflowBegin(ctx, def, p.ProjectID, p.General, p.Task, p.Inputs)
		if err != nil {
			return nil, err
		}
		return r, nil

	case "workflow.runs":
		return d.workflows.Runs()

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

	case "workflow.stop":
		var p struct {
			RunID string `json:"runId"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return d.WorkflowStop(p.RunID)
	}
	return nil, fmt.Errorf("unknown workflow method %q", method)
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
