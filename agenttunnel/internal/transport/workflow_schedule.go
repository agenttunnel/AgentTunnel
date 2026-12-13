package transport

import (
	"context"
	"errors"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// The workflow scheduler fires the cron entries a user saved against a
// workflow. It is the time half of the thread scheduler in schedule.go: the
// dependency triggers there and the wall-clock triggers here share one
// runtime, one lifecycle and one stop function.
//
// Firing polls wall-clock time on the status ticker rather than arming a
// timer per schedule on purpose: a timer that misses a fire while a laptop
// sleeps stays missed, while the next tick after waking catches an overdue
// entry up (once — the fire time has already advanced by then, so downtime
// coalesces into one run, not one per missed slot).

// wfScheduleTick is how often the scheduler looks for due schedules. It sets
// how late a fire can be, never whether it happens.
const wfScheduleTick = 30 * time.Second

// wfScheduleLoop runs until ctx is done, firing every schedule whose time has
// come once per tick.
func (d *Dispatcher) wfScheduleLoop(ctx context.Context) {
	tick, stop := d.statusTick(wfScheduleTick)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-tick:
			if !ok {
				return
			}
			d.wfFireDue(ctx)
		}
	}
}

// wfFireDue fires every due schedule. It runs in the scheduler's own goroutine,
// never inside the engine event loop, so a dispatch it makes cannot deadlock
// the event stream.
func (d *Dispatcher) wfFireDue(ctx context.Context) {
	schedules, err := d.workflows.Schedules()
	if err != nil {
		d.auditLog("workflow.schedule.list.failed", map[string]any{"error": err.Error()})
		return
	}
	now := d.clock()
	for _, sc := range schedules {
		// A zero NextAt is a schedule whose cron no longer parses: disarmed
		// rather than retried every tick.
		if sc.NextAt.IsZero() || sc.NextAt.After(now) {
			continue
		}
		d.wfFireSchedule(ctx, sc, now)
	}
}

// wfFireSchedule runs one fire of a due schedule. The next fire time is
// advanced and saved before anything starts, so a crash after this point
// costs the missed slot, never a second run for the same one. An unschedule
// racing the fire answers ErrNotFound and the fire stops there.
func (d *Dispatcher) wfFireSchedule(ctx context.Context, sc workflow.Schedule, now time.Time) {
	spec, err := workflow.ParseCron(sc.Cron)
	if err != nil {
		d.wfScheduleSkipped(sc, err.Error())
		// Disarm it: the stored cron cannot be parsed, so every later tick
		// would report the same failure.
		_, _ = d.workflows.UpdateSchedule(sc.ID, func(cur *workflow.Schedule) error {
			cur.NextAt = time.Time{}
			return nil
		})
		return
	}
	advanced, err := d.workflows.UpdateSchedule(sc.ID, func(cur *workflow.Schedule) error {
		cur.NextAt = spec.Next(now)
		return nil
	})
	if err != nil {
		if errors.Is(err, workflow.ErrNotFound) {
			return
		}
		d.auditLog("workflow.schedule.advance.failed", map[string]any{
			"scheduleId": sc.ID, "error": err.Error(),
		})
		return
	}

	if d.settings != nil && !d.settings.Workflows() {
		d.wfScheduleSkipped(advanced, "workflows are experimental; enable them in Settings")
		return
	}

	// One run at a time per schedule: while the previous run is still active
	// the fire wakes the runner — so a wedged run gets a nudge — rather than
	// stacking a second run beside it.
	if active := d.wfRunActive(advanced.LastRunID); active {
		d.wfWake()
		d.wfScheduleSkipped(advanced, "the previous run from this schedule is still active")
		return
	}

	run, err := d.wfStartScheduled(ctx, advanced)
	if err != nil {
		d.wfScheduleSkipped(advanced, err.Error())
		return
	}
	if _, err := d.workflows.UpdateSchedule(sc.ID, func(cur *workflow.Schedule) error {
		cur.LastAt = now
		cur.LastRunID = run.ID
		cur.LastError = ""
		return nil
	}); err != nil {
		// The run exists and advances on its own; only the bookkeeping
		// failed, and the audit log still shows the fire.
		d.auditLog("workflow.schedule.record.failed", map[string]any{
			"scheduleId": sc.ID, "runId": run.ID, "error": err.Error(),
		})
	}
	d.auditLog("workflow.schedule.fired", map[string]any{
		"scheduleId": sc.ID, "runId": run.ID, "workflowId": sc.WorkflowID,
	})
}

// wfRunActive reports whether the run with id is still in flight, taking the
// runner's lock only for the check.
func (d *Dispatcher) wfRunActive(id string) bool {
	if id == "" {
		return false
	}
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	r, err := d.wfRunOf(id)
	return err == nil && r.Status == workflow.RunActive
}

// wfStartScheduled renders the schedule's task and starts its run. The
// definition is read at fire time, so edits between fires take effect on the
// next one.
func (d *Dispatcher) wfStartScheduled(ctx context.Context, sc workflow.Schedule) (*workflow.Run, error) {
	def, err := d.workflows.Get(sc.WorkflowID)
	if err != nil {
		return nil, err
	}
	task, inputs, err := workflow.RenderScheduleTask(def, sc)
	if err != nil {
		return nil, err
	}
	return d.WorkflowBegin(ctx, WorkflowStart{
		Def: def, Task: task, Inputs: inputs, ProjectID: sc.ProjectID, General: sc.General,
	})
}

// wfScheduleSkipped records why a fire produced no run. The fire time has
// already advanced, so the schedule tries again at its next slot.
func (d *Dispatcher) wfScheduleSkipped(sc workflow.Schedule, reason string) {
	_, _ = d.workflows.UpdateSchedule(sc.ID, func(cur *workflow.Schedule) error {
		cur.LastError = reason
		return nil
	})
	d.auditLog("workflow.schedule.skipped", map[string]any{
		"scheduleId": sc.ID, "reason": reason,
	})
}

// wfWake nudges the workflow runner that a run may have work to read.
func (d *Dispatcher) wfWake() {
	d.wf.mu.Lock()
	wake := d.wf.wake
	d.wf.mu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}
