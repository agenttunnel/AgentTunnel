package transport

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
	"github.com/agenttunnel/agenttunnel-go/internal/usage"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// The workflow schedule tests drive the wall-clock half of the scheduler with
// a hand-fired status tick and a controllable clock: no sleeps, and every
// expectation is either an observable event (a run notification, an audit
// line) or a state read made after one.

// wsClock is the fake clock a schedule fire reads. It is mutex-guarded: the
// scheduler goroutine reads it while the test advances it.
type wsClock struct {
	mu sync.Mutex
	t  time.Time
}

func newWSClock() *wsClock {
	return &wsClock{t: time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)}
}

func (c *wsClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *wsClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// wsTicker stands in for the status ticker: fire() delivers one tick.
type wsTicker struct {
	ch chan time.Time
}

func newWSTicker() *wsTicker {
	return &wsTicker{ch: make(chan time.Time, 32)}
}

func (t *wsTicker) statusTick(time.Duration) (<-chan time.Time, func()) {
	return t.ch, func() {}
}

func (t *wsTicker) fire() {
	t.ch <- time.Time{}
}

// wsFixture is a full turn pipeline — engine, scripted harness, dispatcher —
// with a workflow store, a fake clock and a hand-fired scheduler tick.
type wsFixture struct {
	t      *testing.T
	eng    *domain.Engine
	disp   *Dispatcher
	store  *workflow.Store
	clock  *wsClock
	ticker *wsTicker
	tap    *runTap
	audit  chan string
}

// wfAuditKind is the audit kind the fixture waits on when a fire is skipped.
const wfAuditKind = "workflow.schedule."

func newWorkflowScheduleFixture(t *testing.T, stateDir string) *wsFixture {
	t.Helper()
	ctx := context.Background()
	eng := domain.NewEngine(domain.NewMemoryStore(), nil)
	eng.Start(ctx)
	t.Cleanup(eng.Close)

	f := &wsFixture{
		t: t, eng: eng, clock: newWSClock(), ticker: newWSTicker(),
		tap: newRunTap(), audit: make(chan string, 64),
	}
	driver := providers.NewGenericDriver(contracts.HarnessOpenCode, "sh", func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		script := `printf '{"type":"text","text":"ok"}\n'`
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script, "sh", spec.Prompt}, PromptVia: "arg"}, nil
	}, providers.JSONLineTranslator{})
	settingsDir := t.TempDir()
	prefs, err := settings.Open(filepath.Join(settingsDir, "settings.json"), settingsDir)
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	wfStore, err := workflow.Open(stateDir)
	if err != nil {
		t.Fatalf("workflow store: %v", err)
	}
	arts := openArtifactStore(t)
	f.store = wfStore
	runner := orchestrator.NewRunner(orchestrator.Deps{
		Engine:    eng,
		Registry:  providers.NewRegistry(driver),
		Roles:     contracts.NewRoleRegistry(contracts.BuiltinRoles()...),
		Logs:      logstore.New(t.TempDir()),
		Ledger:    usage.NewLedger(),
		Mailbox:   contextstore.NewMailbox(),
		Inherited: contextstore.NewInheritedContext(t.TempDir()),
		Settings:  prefs,
		Tools:     toolbox.New(),
		Artifacts: arts,
		Cfg:       orchestrator.Config{MaxPasses: 1, MaxConcurrency: 2},
	})
	f.disp = NewDispatcher(DispatcherDeps{
		Engine: eng, Runner: runner, Orchestrator: orchestrator.New(runner),
		Registry: providers.NewRegistry(driver), Roles: contracts.NewRoleRegistry(contracts.BuiltinRoles()...),
		Logs: logstore.New(t.TempDir()), Settings: prefs,
		Workflows: wfStore, Artifacts: arts, BaseCtx: ctx,
		Clock: f.clock.Now, StatusTick: f.ticker.statusTick,
		Audit: func(kind string, _ map[string]any) {
			if len(f.audit) < cap(f.audit) {
				f.audit <- kind
			}
		},
	})
	f.disp.SetWorkflowNotifier(f.tap.push)
	return f
}

// setWorkflows turns the experimental workflows setting on or off.
func (f *wsFixture) setWorkflows(on bool) {
	f.t.Helper()
	f.disp.settings.SetWorkflows(on)
}

// startScheduler starts both halves of the scheduler — event triggers and
// workflow cron fires — plus the workflow runner a fired run needs.
func (f *wsFixture) startScheduler() func() {
	stopEvents := f.disp.StartScheduler(context.Background())
	stopRuns := f.disp.StartWorkflows(context.Background())
	return func() {
		stopRuns()
		stopEvents()
	}
}

// wsSchedule saves a schedule over the RPC surface: the path a client takes.
func (f *wsFixture) wsSchedule(workflowID, cron, task string, inputs map[string]string) workflow.Schedule {
	f.t.Helper()
	params, err := json.Marshal(map[string]any{
		"workflowId": workflowID, "cron": cron, "task": task,
		"inputs": inputs, "general": true,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	out, err := f.disp.Handle(context.Background(), Request{Method: "workflow.schedule", Params: params})
	if err != nil {
		f.t.Fatalf("workflow.schedule: %v", err)
	}
	sc, ok := out.(workflow.Schedule)
	if !ok {
		f.t.Fatalf("workflow.schedule result = %T, want a schedule", out)
	}
	return sc
}

func (f *wsFixture) wsUnschedule(id string) error {
	f.t.Helper()
	params, err := json.Marshal(map[string]any{"scheduleId": id})
	if err != nil {
		f.t.Fatal(err)
	}
	_, err = f.disp.Handle(context.Background(), Request{Method: "workflow.unschedule", Params: params})
	return err
}

func (f *wsFixture) wsSchedules() []workflow.Schedule {
	f.t.Helper()
	params, err := json.Marshal(map[string]any{})
	if err != nil {
		f.t.Fatal(err)
	}
	out, err := f.disp.Handle(context.Background(), Request{Method: "workflow.schedules", Params: params})
	if err != nil {
		f.t.Fatalf("workflow.schedules: %v", err)
	}
	list, ok := out.([]workflow.Schedule)
	if !ok {
		f.t.Fatalf("workflow.schedules result = %T, want a list", out)
	}
	return list
}

// waitAudit blocks until the next workflow schedule audit kind that has the
// prefix, e.g. "fired" or "skipped".
func (f *wsFixture) waitAudit(kind string) {
	f.t.Helper()
	prefix := wfAuditKind + kind
	deadline := time.After(10 * time.Second)
	for {
		select {
		case got := <-f.audit:
			if got == prefix {
				return
			}
		case <-deadline:
			f.t.Fatalf("no %s audit line arrived", prefix)
		}
	}
}

// runTap is the fixture's tap on the runner's notifier: every run id the
// runner reports is recorded, in order, and waiters block on a position
// rather than owning a subscription — a later waiter never replaces an
// earlier one's channel.
type runTap struct {
	mu   sync.Mutex
	ids  []string
	wake chan struct{}
}

func newRunTap() *runTap { return &runTap{wake: make(chan struct{})} }

func (t *runTap) push(id string) {
	t.mu.Lock()
	t.ids = append(t.ids, id)
	wake := t.wake
	t.wake = make(chan struct{})
	t.mu.Unlock()
	close(wake)
}

func (t *runTap) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.ids)
}

// wait blocks until more than pos ids exist, or the timeout passes.
func (t *runTap) wait(pos int, timeout time.Duration) bool {
	deadline := time.After(timeout)
	for {
		t.mu.Lock()
		if len(t.ids) > pos {
			t.mu.Unlock()
			return true
		}
		wake := t.wake
		t.mu.Unlock()
		select {
		case <-wake:
		case <-deadline:
			return false
		}
	}
}

func (t *runTap) at(pos int) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ids[pos]
}

// nextRunID waits for the run id the next report after position pos carries.
func (f *wsFixture) nextRunID(pos int) string {
	f.t.Helper()
	if !f.tap.wait(pos, 10*time.Second) {
		f.t.Fatalf("no workflow run notification arrived after position %d", pos)
	}
	return f.tap.at(pos)
}

// waitRun reads a run from the store until cond holds on it, waking on the
// runner's reports rather than polling.
func (f *wsFixture) waitRun(runID string, cond func(*workflow.Run) bool) *workflow.Run {
	f.t.Helper()
	for {
		pos := f.tap.count()
		r, err := f.store.GetRun(runID)
		if err != nil {
			f.t.Fatal(err)
		}
		if cond(r) {
			return r
		}
		if !f.tap.wait(pos, 15*time.Second) {
			f.t.Fatalf("run %s never settled", runID)
		}
	}
}

// gatedWorkflow pauses at a human gate after one design stage, so a run of it
// stays active until it is decided. ungated variant runs to done.
func wsWorkflow(name string, gated bool) workflow.Workflow {
	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	nodes := []workflow.Node{
		{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
		{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design", Runtimes: opencode},
	}
	edges := []workflow.Edge{{From: "p", To: "d"}}
	if gated {
		nodes = append(nodes, workflow.Node{ID: "h", Key: "gate", Kind: workflow.KindHuman, Label: "Gate"})
		edges = append(edges, workflow.Edge{From: "d", To: "h"})
	} else {
		nodes = append(nodes, workflow.Node{ID: "i", Key: "impl", Kind: workflow.KindImplement, Label: "Build", Runtimes: opencode})
		edges = append(edges, workflow.Edge{From: "d", To: "i"})
	}
	return workflow.Workflow{Name: name, Nodes: nodes, Edges: edges}
}

// A due tick starts a run whose task is the schedule's template with its
// inputs substituted, and the fire time advances before anything runs: a
// tick before the fire time starts nothing, and the fire lands on the tick
// that passes it.
func TestWorkflowScheduleFiresRenderedTaskOnDueTick(t *testing.T) {
	f := newWorkflowScheduleFixture(t, t.TempDir())
	f.setWorkflows(true)
	def, err := f.store.Save(workflow.Workflow{
		Name:   "sweep",
		Inputs: []workflow.Input{{Name: "area", Default: "backend"}},
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}} in the {{input.area}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design",
				Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	stop := f.startScheduler()
	defer stop()

	sc := f.wsSchedule(def.ID, "0 10 * * *", "sweep the {{input.area}}", map[string]string{"area": "frontend"})
	if want := f.clock.Now().Add(time.Hour); !sc.NextAt.Equal(want) {
		t.Fatalf("nextAt = %s, want the same day's 10:00 %s", sc.NextAt, want)
	}

	// A tick before the fire time starts nothing. Ticks are processed in
	// order, so the run the next tick starts is also proof this one was
	// read and found not due.
	f.clock.Advance(30 * time.Minute)
	f.ticker.fire()
	// The fire: 10:30 has passed the 10:00 slot.
	pos := f.tap.count()
	f.clock.Advance(30 * time.Minute)
	f.ticker.fire()
	runID := f.nextRunID(pos)

	run := f.waitRun(runID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	if run.Task != "sweep the frontend" {
		t.Fatalf("run task = %q, want the template with the input substituted", run.Task)
	}
	if run.Inputs["area"] != "frontend" {
		t.Fatalf("run inputs = %v, want the schedule's value to reach the run", run.Inputs)
	}
	if !run.General {
		t.Fatalf("the fired run is not a general run")
	}
	if run.Nodes["d"].ThreadID == "" {
		t.Fatal("the fired run never started its design stage")
	}

	after := f.wsSchedules()
	if len(after) != 1 {
		t.Fatalf("schedules = %d, want the one", len(after))
	}
	got := after[0]
	if got.LastRunID != runID || !got.LastAt.Equal(f.clock.Now()) {
		t.Fatalf("schedule after the fire = %+v, want the run recorded at the tick's time (%s)", got, f.clock.Now())
	}
	if want := time.Date(2026, 6, 2, 10, 0, 0, 0, f.clock.Now().Location()); !got.NextAt.Equal(want) {
		t.Fatalf("nextAt after the fire = %s, want the next day's 10:00 %s", got.NextAt, want)
	}
	if got.LastError != "" {
		t.Fatalf("lastError = %q, want a clean fire", got.LastError)
	}
	runs, err := f.store.Runs()
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs after one fire = %d (%v), want exactly one: the not-due tick started nothing", len(runs), err)
	}
	_ = ctx
}

// While the previous run from a schedule is still active — here paused at a
// human gate — a fire wakes the runner instead of stacking a second run, and
// records why. Once the gate is decided, the next slot starts a fresh run.
func TestWorkflowScheduleDoesNotStackRunsOnAnActiveOne(t *testing.T) {
	f := newWorkflowScheduleFixture(t, t.TempDir())
	f.setWorkflows(true)
	def, err := f.store.Save(wsWorkflow("gated", true))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	stop := f.startScheduler()
	defer stop()

	sc := f.wsSchedule(def.ID, "* * * * *", "again", nil)
	pos := f.tap.count()
	f.clock.Advance(time.Minute) // past the first minute slot
	f.ticker.fire()
	first := f.nextRunID(pos)
	paused := f.waitRun(first, func(r *workflow.Run) bool { return r.Nodes["h"].Status == workflow.StatusWaiting })

	f.clock.Advance(time.Minute) // the next slot
	f.ticker.fire()
	f.waitAudit("skipped")
	runs, err := f.store.Runs()
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs while the first is active = %d (%v), want no second run", len(runs), err)
	}
	cur := f.wsSchedules()[0]
	if cur.LastError == "" || !pausedAtGate(paused) {
		t.Fatalf("skip left lastError = %q, want the still-active reason", cur.LastError)
	}

	// The gate decided, the run finishes; the next slot then starts a new run.
	if _, err := f.disp.WorkflowDecide(ctx, first, "h", workflow.Decision{Action: workflow.DecideApprove}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	f.waitRun(first, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	pos = f.tap.count()
	f.clock.Advance(time.Minute)
	f.ticker.fire()
	second := f.nextRunID(pos)
	if second == first {
		t.Fatalf("the second slot reused run %s", second)
	}
	// The new run plays out like the first: it reaches the gate.
	f.waitRun(second, func(r *workflow.Run) bool { return r.Nodes["h"].Status == workflow.StatusWaiting })
	if _, err := f.disp.WorkflowDecide(ctx, second, "h", workflow.Decision{Action: workflow.DecideApprove}); err != nil {
		t.Fatalf("approve the second: %v", err)
	}
	f.waitRun(second, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	runs, err = f.store.Runs()
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs after the second slot = %d (%v), want two", len(runs), err)
	}
	cur = f.wsSchedules()[0]
	if cur.LastRunID != second || cur.LastError != "" {
		t.Fatalf("schedule = %+v, want the second run recorded cleanly", cur)
	}
	_ = sc
}

func pausedAtGate(r *workflow.Run) bool {
	return r.Nodes["h"].Status == workflow.StatusWaiting
}

// An unscheduled entry never fires again: a due tick that starts another
// schedule's run proves the unscheduled one was read in the same pass and
// did nothing.
func TestUnscheduledScheduleStopsFiring(t *testing.T) {
	f := newWorkflowScheduleFixture(t, t.TempDir())
	f.setWorkflows(true)
	def, err := f.store.Save(wsWorkflow("plain", false))
	if err != nil {
		t.Fatal(err)
	}
	stop := f.startScheduler()
	defer stop()

	keep := f.wsSchedule(def.ID, "* * * * *", "keep firing", nil)
	dead := f.wsSchedule(def.ID, "* * * * *", "unschedule me", nil)
	if err := f.wsUnschedule(dead.ID); err != nil {
		t.Fatalf("unschedule: %v", err)
	}
	if err := f.wsUnschedule(dead.ID); err == nil || !contains(err.Error(), "not found") {
		t.Fatalf("second unschedule err = %v, want not found", err)
	}

	pos := f.tap.count()
	f.clock.Advance(time.Minute)
	f.ticker.fire()
	runID := f.nextRunID(pos)
	f.waitRun(runID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	runs, err := f.store.Runs()
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %d (%v), want only the kept schedule's", len(runs), err)
	}
	if runs[0].ID != runID {
		t.Fatalf("the one run = %s, want the kept schedule's %s", runs[0].ID, runID)
	}
	left := f.wsSchedules()
	if len(left) != 1 || left[0].ID != keep.ID {
		t.Fatalf("schedules after the unschedule = %+v, want only %s", left, keep.ID)
	}
}

// A schedule saved while the setting was on and fired while it is off is
// skipped with a recorded reason; turning the setting back on lets the next
// slot fire.
func TestWorkflowScheduleSkippedWhileSettingOff(t *testing.T) {
	f := newWorkflowScheduleFixture(t, t.TempDir())
	f.setWorkflows(true)
	def, err := f.store.Save(wsWorkflow("plain", false))
	if err != nil {
		t.Fatal(err)
	}
	f.wsSchedule(def.ID, "* * * * *", "gated fire", nil)
	// The setting goes off between the schedule being saved and its slot.
	f.setWorkflows(false)
	stop := f.startScheduler()
	defer stop()

	f.clock.Advance(time.Minute)
	f.ticker.fire()
	f.waitAudit("skipped")
	cur := f.wsSchedules()[0]
	if !contains(cur.LastError, "experimental") {
		t.Fatalf("lastError = %q, want the experimental refusal", cur.LastError)
	}
	runs, err := f.store.Runs()
	if err != nil || len(runs) != 0 {
		t.Fatalf("runs while off = %d (%v), want none", len(runs), err)
	}

	// Back on: the next slot fires and records the run.
	f.setWorkflows(true)
	pos := f.tap.count()
	f.clock.Advance(time.Minute)
	f.ticker.fire()
	runID := f.nextRunID(pos)
	f.waitRun(runID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
}

// A schedule survives a daemon restart with the dispatchers swapped under it,
// and downtime coalesces: two missed slots produce one catch-up run, fired
// once on the first tick, with the fire time advanced past every miss.
func TestWorkflowScheduleFiresOnceAfterRestart(t *testing.T) {
	dir := t.TempDir()
	// The first daemon only saves the schedule; nothing is started, so no
	// tick can fire while its scheduler exists.
	first := newWorkflowScheduleFixture(t, dir)
	first.setWorkflows(true)
	def, err := first.store.Save(wsWorkflow("plain", false))
	if err != nil {
		t.Fatal(err)
	}
	sc := first.wsSchedule(def.ID, "*/30 * * * *", "catch up", nil)
	if !sc.NextAt.Equal(first.clock.Now().Add(30 * time.Minute)) {
		t.Fatalf("nextAt = %s, want the first half-hour slot", sc.NextAt)
	}

	// The restarted daemon builds its dispatcher over the same store, the way
	// daemon assembly does.
	second := newWorkflowScheduleFixture(t, dir)
	second.setWorkflows(true)
	stop := second.startScheduler()
	defer stop()

	// Four slots (30m each) were missed while the first daemon was down.
	second.clock.Advance(2 * time.Hour)
	pos := second.tap.count()
	second.ticker.fire()
	runID := second.nextRunID(pos)
	second.waitRun(runID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	runs, err := second.store.Runs()
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs after downtime = %d (%v), want the missed slots coalesced into one", len(runs), err)
	}
	cur := second.wsSchedules()[0]
	if cur.ID != sc.ID || cur.LastRunID != runID {
		t.Fatalf("schedule after restart = %+v, want the same entry with the catch-up run", cur)
	}
	want := second.clock.Now().Add(30 * time.Minute)
	if !cur.NextAt.Equal(want) {
		t.Fatalf("nextAt after the catch-up = %s, want the next slot %s", cur.NextAt, want)
	}
	// Ticks at the same clock find the next slot still ahead: exactly one
	// catch-up fire, no matter how many ticks pass.
	second.ticker.fire()
	second.ticker.fire()
	if again, _ := second.store.Runs(); len(again) != 1 {
		t.Fatalf("runs after re-ticks = %d, want the one catch-up fire", len(again))
	}
}

func contains(s, sub string) bool {
	return strings.Contains(s, sub)
}

// The scheduling RPCs validate through the same errors PrepareSchedule
// reports, the gate refuses new schedules while the setting is off, and
// reading stays open.
func TestWorkflowScheduleRPCValidationAndGate(t *testing.T) {
	f := newWorkflowScheduleFixture(t, t.TempDir())
	def, err := f.store.Save(wsWorkflow("plain", false))
	if err != nil {
		t.Fatal(err)
	}

	// The gate: scheduling is an entry point that starts agent work.
	if _, err := f.disp.Handle(context.Background(), mustRequest(t, "workflow.schedule", map[string]any{
		"workflowId": def.ID, "cron": "* * * * *", "task": "go", "general": true,
	})); err == nil || !contains(err.Error(), "experimental") {
		t.Fatalf("schedule with the setting off err = %v, want the experimental refusal", err)
	}
	// Reading and unscheduling stay open so a schedule can come down with
	// the setting off.
	if got := f.wsSchedules(); len(got) != 0 {
		t.Fatalf("schedules = %v, want none", got)
	}
	if err := f.wsUnschedule("sch-none"); err == nil || !contains(err.Error(), "not found") {
		t.Fatalf("unschedule a missing entry err = %v, want not found", err)
	}

	f.setWorkflows(true)
	if _, err := f.disp.Handle(context.Background(), mustRequest(t, "workflow.schedule", map[string]any{
		"workflowId": def.ID, "cron": "nonsense", "task": "go", "general": true,
	})); err == nil || !contains(err.Error(), "five fields") {
		t.Fatalf("bad cron err = %v", err)
	}
	if _, err := f.disp.Handle(context.Background(), mustRequest(t, "workflow.schedule", map[string]any{
		"workflowId": def.ID, "cron": "* * * * *", "task": "run {{task}}", "general": true,
	})); err == nil || !contains(err.Error(), "declared input") {
		t.Fatalf("circular task ref err = %v", err)
	}
	if _, err := f.disp.Handle(context.Background(), mustRequest(t, "workflow.schedule", map[string]any{
		"workflowId": def.ID, "cron": "* * * * *", "task": "go",
	})); err == nil || !contains(err.Error(), "project") {
		t.Fatalf("no target err = %v, want the project-or-general refusal", err)
	}
	if _, err := f.disp.Handle(context.Background(), mustRequest(t, "workflow.schedule", map[string]any{
		"workflowId": "wf-missing", "cron": "* * * * *", "task": "go", "general": true,
	})); err == nil || !contains(err.Error(), "not found") {
		t.Fatalf("unknown workflow err = %v", err)
	}

	sc := f.wsSchedule(def.ID, "0 9 * * 1", "weekly tick", nil)
	if sc.ID == "" || !sc.NextAt.After(sc.CreatedAt) {
		t.Fatalf("saved schedule = %+v, want an id and a future fire time", sc)
	}
	if got := f.wsSchedules(); len(got) != 1 || got[0].ID != sc.ID || got[0].WorkflowID != def.ID {
		t.Fatalf("schedules = %+v, want the saved entry", got)
	}

	// A schedule whose workflow is deleted goes with it.
	if _, err := f.disp.Handle(context.Background(), mustRequest(t, "workflow.delete", map[string]any{"id": def.ID})); err != nil {
		t.Fatalf("delete workflow: %v", err)
	}
	if got := f.wsSchedules(); len(got) != 0 {
		t.Fatalf("schedules after the workflow delete = %+v, want none", got)
	}
}

func mustRequest(t *testing.T, method string, params any) Request {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return Request{Method: method, Params: raw}
}
