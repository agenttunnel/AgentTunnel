package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// The Workflows tab: the environment's saved workflow graphs, the runs they
// have started, and the cron schedules that start more. Definitions open in
// $EDITOR as JSON (the canvas stays the desktop's), a run starts from a task
// prompt, and a run paused at a gate is decided here: approve, revise in the
// editor, retry a failed stage, or pick a compare winner.

const tuiViewWorkflows = "workflows"

// tuiWorkflowSection is one navigable block of the tab.
type tuiWorkflowSection int

const (
	tuiWFWorkflows tuiWorkflowSection = iota
	tuiWFRuns
	tuiWFSchedules
)

// tuiWorkflowsState is the Workflows tab's state: the three lists and the row
// the cursor sits on (section + index), so one j/k walk crosses them all.
type tuiWorkflowsState struct {
	tuiBase
	defs      []workflow.Workflow
	runs      []*workflow.Run
	schedules []workflow.Schedule

	section tuiWorkflowSection
	index   int // cursor within the section
}

// tuiWorkflowsOf returns the Workflows tab's state.
func tuiWorkflowsOf(m *tuiModel) *tuiWorkflowsState {
	return tuiStateOf[tuiWorkflowsState](m, tuiViewWorkflows)
}

// rowCount is how many selectable rows the active section holds.
func (st *tuiWorkflowsState) rowCount() int {
	switch st.section {
	case tuiWFWorkflows:
		return len(st.defs)
	case tuiWFRuns:
		return len(st.runs)
	default:
		return len(st.schedules)
	}
}

// clamp keeps the cursor inside the active section's rows.
func (st *tuiWorkflowsState) clamp() {
	n := st.rowCount()
	if st.index >= n {
		st.index = max(n-1, 0)
	}
	if st.index < 0 {
		st.index = 0
	}
}

// selectedDef is the workflow under the cursor, when in the workflows section.
func (st *tuiWorkflowsState) selectedDef() (workflow.Workflow, bool) {
	if st.section != tuiWFWorkflows || st.index < 0 || st.index >= len(st.defs) {
		return workflow.Workflow{}, false
	}
	return st.defs[st.index], true
}

// selectedRun is the run under the cursor, when in the runs section.
func (st *tuiWorkflowsState) selectedRun() (*workflow.Run, bool) {
	if st.section != tuiWFRuns || st.index < 0 || st.index >= len(st.runs) {
		return nil, false
	}
	return st.runs[st.index], true
}

// selectedSchedule is the schedule under the cursor, when in that section.
func (st *tuiWorkflowsState) selectedSchedule() (workflow.Schedule, bool) {
	if st.section != tuiWFSchedules || st.index < 0 || st.index >= len(st.schedules) {
		return workflow.Schedule{}, false
	}
	return st.schedules[st.index], true
}

// fetchJob reads the workflows, their runs and schedules in the background.
func (st *tuiWorkflowsState) fetchJob() tuiJob {
	base := &st.tuiBase
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		defs, err := fetchWorkflows(ctx, c)
		if err != nil {
			return tuiViewErrJob(base, err)
		}
		runs, err := fetchWorkflowRuns(ctx, c)
		if err != nil {
			return tuiViewErrJob(base, err)
		}
		var schedules []workflow.Schedule
		if err := c.Call(ctx, "workflow.schedules", nil, &schedules); err != nil {
			return tuiViewErrJob(base, err)
		}
		return func(m *tuiModel) {
			s := tuiWorkflowsOf(m)
			s.defs, s.runs, s.schedules = defs, runs, schedules
			s.clamp()
		}
	}
}

// key handles the Workflows keys. Enter edits the selected workflow in
// $EDITOR; runes act on the cursor's section. Two sections down from an empty
// lower one still moves, so the walk never dead-ends.
func (st *tuiWorkflowsState) key(m *tuiModel, k tuiKey) bool {
	st.touch(k)
	switch {
	case k.Kind == keyDown || (k.Kind == keyRune && k.Rune == 'j'):
		st.move(1)
		return true
	case k.Kind == keyUp || (k.Kind == keyRune && k.Rune == 'k'):
		st.move(-1)
		return true
	case k.Kind == keyPgDn:
		st.movePage(1)
		return true
	case k.Kind == keyPgUp:
		st.movePage(-1)
		return true
	case k.Kind == keyEnter:
		st.enter(m)
		return true
	case k.Kind == keyRune && k.Rune == 'r':
		tuiReloadJob(m, &st.tuiBase, st.fetchJob())
		return true
	case k.Kind == keyRune && k.Rune == 'n': // run the selected workflow
		st.startRun(m)
		return true
	case k.Kind == keyRune && k.Rune == 'e': // edit the selected workflow's JSON
		st.editDef(m)
		return true
	case k.Kind == keyRune && k.Rune == 'd':
		st.duplicate(m)
		return true
	case k.Kind == keyRune && k.Rune == 'D':
		st.deleteDef(k)
		return true
	case k.Kind == keyRune && k.Rune == 'a':
		st.approve()
		return true
	case k.Kind == keyRune && k.Rune == 'v':
		st.revise(m)
		return true
	case k.Kind == keyRune && k.Rune == 'R':
		st.retry()
		return true
	case k.Kind == keyRune && k.Rune == 'p':
		st.pick(m)
		return true
	case k.Kind == keyRune && k.Rune == 'x':
		st.stopRun()
		return true
	case k.Kind == keyRune && k.Rune == 's':
		st.schedule(m)
		return true
	case k.Kind == keyRune && k.Rune == 'u':
		st.unschedule(k)
		return true
	}
	return false
}

// move steps the cursor one row, crossing into the next or previous section
// at the ends.
func (st *tuiWorkflowsState) move(delta int) {
	st.index += delta
	for st.index >= st.rowCount() && st.section < tuiWFSchedules {
		st.index -= st.rowCount()
		st.section++
	}
	for st.index < 0 && st.section > tuiWFWorkflows {
		st.section--
		st.index += st.rowCount()
	}
	st.clamp()
}

// movePage jumps a page of rows within the section.
func (st *tuiWorkflowsState) movePage(dir int) {
	st.index = tuiMoveCursor(st.index, dir*8, st.rowCount())
}

// enter dispatches Enter by section: edit a workflow, open a run's thread.
func (st *tuiWorkflowsState) enter(m *tuiModel) {
	switch st.section {
	case tuiWFWorkflows:
		st.editDef(m)
	case tuiWFRuns:
		if run, ok := st.selectedRun(); ok && run.ThreadID != "" {
			m.openID = run.ThreadID
		} else if ok {
			st.say("this run has no thread to open")
		}
	case tuiWFSchedules:
		st.say("schedules have no detail to open; u removes one")
	}
}

// startRun prompts for the task and starts a run of the selected workflow in
// the focused thread's project (or the general folder).
func (st *tuiWorkflowsState) startRun(m *tuiModel) {
	def, ok := st.selectedDef()
	if !ok {
		st.say("put the cursor on a workflow to run it")
		return
	}
	projectID, general := "", false
	if row, focused := m.focusRow(); focused && row.thread.ProjectID != "" {
		projectID = row.thread.ProjectID
	} else {
		general = true
	}
	m.openPrompt("task for "+usageDash(def.Name), "", func(m *tuiModel, task string) {
		task = strings.TrimSpace(task)
		if task == "" {
			return
		}
		st.run("starting "+def.Name, func(ctx context.Context, c cliCaller) (string, error) {
			var run workflow.Run
			params := map[string]any{"workflowId": def.ID, "task": task}
			if general {
				params["general"] = true
			} else {
				params["projectId"] = projectID
			}
			if err := c.Call(ctx, "workflow.run", params, &run); err != nil {
				return "", err
			}
			return fmt.Sprintf("run %s started", run.ID), nil
		})
	})
}

// editDef opens the selected workflow's JSON in $EDITOR and saves it back
// through workflow.save, the daemon's validation standing guard.
func (st *tuiWorkflowsState) editDef(m *tuiModel) {
	def, ok := st.selectedDef()
	if !ok {
		st.say("put the cursor on a workflow to edit it")
		return
	}
	raw, err := json.MarshalIndent(def, "", "  ")
	if err != nil {
		st.say(err.Error())
		return
	}
	m.openEditor("the "+usageDash(def.Name)+" workflow", string(raw), func(m *tuiModel, saved string) {
		var edited workflow.Workflow
		if err := json.Unmarshal([]byte(saved), &edited); err != nil {
			m.notify("workflow save: invalid JSON: " + err.Error())
			return
		}
		if edited.ID == "" {
			edited.ID = def.ID
		}
		st.run("saving "+usageDash(def.Name), func(ctx context.Context, c cliCaller) (string, error) {
			var out workflow.Workflow
			if err := c.Call(ctx, "workflow.save", edited, &out); err != nil {
				return "", err
			}
			name := out.Name
			if name == "" {
				name = edited.Name
			}
			return "saved " + name, nil
		})
	})
}

// duplicate copies the selected workflow.
func (st *tuiWorkflowsState) duplicate(m *tuiModel) {
	def, ok := st.selectedDef()
	if !ok {
		st.say("put the cursor on a workflow to copy it")
		return
	}
	m.openPrompt("name for the copy of "+usageDash(def.Name), def.Name+" copy", func(m *tuiModel, value string) {
		name := strings.TrimSpace(value)
		st.run("copying "+usageDash(def.Name), func(ctx context.Context, c cliCaller) (string, error) {
			params := map[string]string{"id": def.ID}
			if name != "" {
				params["name"] = name
			}
			var dup workflow.Workflow
			if err := c.Call(ctx, "workflow.duplicate", params, &dup); err != nil {
				return "", err
			}
			return "copied as " + dup.Name, nil
		})
	})
}

// deleteDef deletes the selected workflow behind a confirming press.
func (st *tuiWorkflowsState) deleteDef(k tuiKey) {
	def, ok := st.selectedDef()
	if !ok {
		st.say("put the cursor on a workflow to delete it")
		return
	}
	if !st.confirm("delete-workflow", "press D again to delete "+usageDash(def.Name)+" (its runs stay)", k) {
		return
	}
	st.run("deleting "+usageDash(def.Name), func(ctx context.Context, c cliCaller) (string, error) {
		return "deleted " + usageDash(def.Name), c.Call(ctx, "workflow.delete", map[string]string{"id": def.ID}, nil)
	})
}

// decideAct sends one decision for a run's halted stage.
func (st *tuiWorkflowsState) decideAct(runID, nodeID, action, text string) {
	st.run(action+" "+runID, func(ctx context.Context, c cliCaller) (string, error) {
		params := map[string]string{"runId": runID, "nodeId": nodeID, "action": action}
		if text != "" {
			params["text"] = text
		}
		var run workflow.Run
		if err := c.Call(ctx, "workflow.decide", params, &run); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s: run is %s", action, workflowRunStatusLabel(&run)), nil
	})
}

// haltedRun is the run under the cursor with its halted stage, for the decide
// keys. The second value is false with the reason already said.
func (st *tuiWorkflowsState) haltedRun() (*workflow.Run, *workflow.NodeRun, string, bool) {
	run, ok := st.selectedRun()
	if !ok {
		st.say("put the cursor on a run to decide it")
		return nil, nil, "", false
	}
	nr, id, halted := workflowHaltedStage(run)
	if !halted {
		st.say("run " + run.ID + " is not waiting on a stage")
		return nil, nil, "", false
	}
	return run, nr, id, true
}

// approve approves a gate waiting at the selected run.
func (st *tuiWorkflowsState) approve() {
	run, nr, id, ok := st.haltedRun()
	if !ok {
		return
	}
	if nr.Status != workflow.StatusWaiting {
		st.say("stage " + workflowStageLabel(run, id) + " is not waiting for approval")
		return
	}
	st.decideAct(run.ID, id, string(workflow.DecideApprove), "")
}

// revise opens the editor for a gate's revision note.
func (st *tuiWorkflowsState) revise(m *tuiModel) {
	run, nr, id, ok := st.haltedRun()
	if !ok {
		return
	}
	if nr.Status != workflow.StatusWaiting {
		st.say("stage " + workflowStageLabel(run, id) + " is not waiting for a decision")
		return
	}
	runID := run.ID
	m.openEditor("what should change at "+workflowStageLabel(run, id), "", func(m *tuiModel, saved string) {
		text := strings.TrimSpace(saved)
		if text == "" {
			m.notify("a revision needs text; nothing sent")
			return
		}
		st.decideAct(runID, id, string(workflow.DecideRevise), text)
	})
}

// retry restarts a failed stage of the selected run.
func (st *tuiWorkflowsState) retry() {
	run, nr, id, ok := st.haltedRun()
	if !ok {
		return
	}
	if nr.Status != workflow.StatusFailed {
		st.say("stage " + workflowStageLabel(run, id) + " has not failed")
		return
	}
	st.decideAct(run.ID, id, string(workflow.DecideRetry), "")
}

// pick offers a waiting compare's candidates in a picker.
func (st *tuiWorkflowsState) pick(m *tuiModel) {
	run, nr, id, ok := st.haltedRun()
	if !ok {
		return
	}
	if nr.Status != workflow.StatusWaiting {
		st.say("stage " + workflowStageLabel(run, id) + " is not waiting for a pick")
		return
	}
	candidates := workflowCompareCandidates(run, id)
	if len(candidates) == 0 {
		st.say("compare stage " + workflowStageLabel(run, id) + " has no candidates")
		return
	}
	items := make([]tuiPickItem, 0, len(candidates))
	for _, key := range candidates {
		label := key
		if cand := run.NodeByKey(key); cand != nil && cand.Label != "" {
			label = cand.Label + " (" + key + ")"
		}
		items = append(items, tuiPickItem{label: label, value: key})
	}
	runID := run.ID
	m.openPicker("pick the winner at "+workflowStageLabel(run, id), items, func(m *tuiModel, key string) {
		st.decideAct(runID, id, string(workflow.DecidePick), key)
	})
}

// stopRun stops the selected run.
func (st *tuiWorkflowsState) stopRun() {
	run, ok := st.selectedRun()
	if !ok {
		st.say("put the cursor on a run to stop it")
		return
	}
	st.run("stopping "+run.ID, func(ctx context.Context, c cliCaller) (string, error) {
		var stopped workflow.Run
		if err := c.Call(ctx, "workflow.stop", map[string]string{"runId": run.ID}, &stopped); err != nil {
			return "", err
		}
		if stopped.Status == workflow.RunStopped {
			return "stopped " + run.ID, nil
		}
		return fmt.Sprintf("run %s is already %s", stopped.ID, stopped.Status), nil
	})
}

// schedule prompts for a cron and a task template, then saves the schedule.
func (st *tuiWorkflowsState) schedule(m *tuiModel) {
	def, ok := st.selectedDef()
	if !ok {
		st.say("put the cursor on a workflow to schedule it")
		return
	}
	projectID, general := "", false
	if row, focused := m.focusRow(); focused && row.thread.ProjectID != "" {
		projectID = row.thread.ProjectID
	} else {
		general = true
	}
	m.openPrompt("cron for "+usageDash(def.Name)+" (e.g. 0 9 * * 1-5)", "", func(m *tuiModel, cron string) {
		cron = strings.TrimSpace(cron)
		if cron == "" {
			return
		}
		m.openPrompt("task template ({{input.name}} only)", "", func(m *tuiModel, task string) {
			task = strings.TrimSpace(task)
			if task == "" {
				return
			}
			st.run("scheduling "+usageDash(def.Name), func(ctx context.Context, c cliCaller) (string, error) {
				params := map[string]any{"workflowId": def.ID, "cron": cron, "task": task}
				if general {
					params["general"] = true
				} else {
					params["projectId"] = projectID
				}
				var sc workflow.Schedule
				if err := c.Call(ctx, "workflow.schedule", params, &sc); err != nil {
					return "", err
				}
				return fmt.Sprintf("scheduled %s; next run %s", sc.ID, sc.NextAt.Format(time.RFC3339)), nil
			})
		})
	})
}

// unschedule removes the selected schedule behind a confirming press.
func (st *tuiWorkflowsState) unschedule(k tuiKey) {
	sc, ok := st.selectedSchedule()
	if !ok {
		st.say("put the cursor on a schedule to remove it")
		return
	}
	if !st.confirm("unschedule", "press u again to remove schedule "+sc.ID, k) {
		return
	}
	st.run("unscheduling "+sc.ID, func(ctx context.Context, c cliCaller) (string, error) {
		return "unscheduled " + sc.ID, c.Call(ctx, "workflow.unschedule", map[string]string{"scheduleId": sc.ID}, nil)
	})
}

// render lays out the three sections; the cursor's row is highlighted and a
// selected run's stages (with the gate note) follow it.
func (st *tuiWorkflowsState) render(cols, rows int) []tuiRow {
	var lines []tuiRow
	sel := -1
	add := func(r tuiRow) { lines = append(lines, r) }
	blank := func() { add(nil) }
	mark := func(section tuiWorkflowSection, idx int) {
		if section == st.section && idx == st.index {
			sel = len(lines)
		}
	}

	add(tuiHeading("Workflows"))
	if len(st.defs) == 0 {
		add(tuiFaint("  no workflows saved yet; draw one in the desktop app, or press e on an empty list after saving one"))
	}
	for i, def := range st.defs {
		mark(tuiWFWorkflows, i)
		add(tuiWorkflowDefRow(def))
	}
	blank()
	add(tuiHeading("Runs"))
	if len(st.runs) == 0 {
		add(tuiFaint("  no runs yet; press n on a workflow to start one"))
	}
	for i, run := range st.runs {
		mark(tuiWFRuns, i)
		add(tuiWorkflowRunRow(run))
		if i == st.index && st.section == tuiWFRuns {
			for _, stage := range tuiWorkflowStageRows(run) {
				add(stage)
			}
		}
	}
	blank()
	add(tuiHeading("Schedules"))
	if len(st.schedules) == 0 {
		add(tuiFaint("  no schedules; press s on a workflow to add one"))
	}
	for i, sc := range st.schedules {
		mark(tuiWFSchedules, i)
		add(tuiWorkflowScheduleRow(sc))
	}

	status := st.status()
	if st.ed.on {
		status = st.ed.row()
	}
	return tuiViewFrame(cols, rows, "Workflows", lines, sel, status)
}

// tuiWorkflowDefRow is one saved workflow: name, id, inputs, age.
func tuiWorkflowDefRow(def workflow.Workflow) tuiRow {
	inputs := workflowInputsColumn(def.Inputs)
	return tuiText("  "+usageDash(def.Name), tuiInk{fg: tuiColText}).
		join(tuiText("  "+def.ID, tuiInk{fg: tuiColDim}),
			tuiText("  inputs "+inputs, tuiInk{fg: tuiColFaint}),
			tuiText("  "+relativeAgo(def.UpdatedAt, time.Now()), tuiInk{fg: tuiColFaint}))
}

// tuiWorkflowRunRow is one run: id, workflow, derived status, task.
func tuiWorkflowRunRow(run *workflow.Run) tuiRow {
	status := workflowRunStatusLabel(run)
	ink := tuiInk{fg: tuiColDim}
	switch status {
	case "running":
		ink = tuiInk{fg: tuiColOK}
	case "waiting", "failed":
		ink = tuiInk{fg: tuiColWarn}
	}
	task := firstLine(run.Task)
	if len(task) > taskClip {
		task = task[:taskClip] + "…"
	}
	return tuiText("  "+run.ID, tuiInk{fg: tuiColText}).
		join(tuiText("  "+usageDash(run.Def.Name), tuiInk{fg: tuiColDim}),
			tuiText("  "+status, ink),
			tuiText("  "+relativeAgo(run.StartedAt, time.Now()), tuiInk{fg: tuiColFaint}),
			tuiText("  "+task, tuiInk{fg: tuiColFaint}))
}

// tuiWorkflowStageRows lists a run's stages under it, the halted one carrying
// the note a decision needs.
func tuiWorkflowStageRows(run *workflow.Run) []tuiRow {
	var out []tuiRow
	for _, n := range workflowNodesInOrder(run.Def) {
		if n.Kind == workflow.KindPrompt {
			continue
		}
		nr := run.Nodes[n.ID]
		if nr == nil {
			continue
		}
		ink := tuiInk{fg: tuiColDim}
		switch nr.Status {
		case workflow.StatusRunning:
			ink = tuiInk{fg: tuiColOK}
		case workflow.StatusWaiting, workflow.StatusFailed:
			ink = tuiInk{fg: tuiColWarn}
		case workflow.StatusDone:
			ink = tuiInk{fg: tuiColFaint}
		}
		row := tuiText("    "+nodeLabelFor(run.Def, n.ID), tuiInk{fg: tuiColText}).
			join(tuiText("  "+string(nr.Status), ink))
		if nr.ThreadID != "" {
			row = row.join(tuiText("  thread "+nr.ThreadID, tuiInk{fg: tuiColFaint}))
		}
		if nr.Note != "" {
			row = row.join(tuiText("  — "+firstLine(nr.Note), tuiInk{fg: tuiColWarn}))
		}
		out = append(out, row)
	}
	return out
}

// tuiWorkflowScheduleRow is one cron schedule.
func tuiWorkflowScheduleRow(sc workflow.Schedule) tuiRow {
	next := "-"
	if !sc.NextAt.IsZero() {
		next = sc.NextAt.Format(time.RFC3339)
	}
	row := tuiText("  "+sc.ID, tuiInk{fg: tuiColText}).
		join(tuiText("  workflow "+sc.WorkflowID, tuiInk{fg: tuiColDim}),
			tuiText("  cron "+usageDash(sc.Cron), tuiInk{fg: tuiColDim}),
			tuiText("  next "+next, tuiInk{fg: tuiColFaint}))
	if sc.LastError != "" {
		row = row.join(tuiText("  last error: "+firstLine(sc.LastError), tuiInk{fg: tuiColErr}))
	}
	return row
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewWorkflows,
		Title: "Workflows",
		Order: 65,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			st := tuiWorkflowsOf(m)
			st.bind(ctx, c)
			tuiLoadJob(m, &st.tuiBase, 10*time.Second, st.fetchJob())
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiWorkflowsOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiWorkflowsOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"↑/↓", "move"}, {"enter", "edit/open"},
			{"n", "run"}, {"a", "approve"}, {"v", "revise"}, {"R", "retry"},
			{"p", "pick winner"}, {"x", "stop"}, {"d", "copy"}, {"D", "delete"},
			{"s", "schedule"}, {"u", "unschedule"}, {"r", "reload"}, {"esc", "threads"},
		},
		Actions: []tuiAction{
			{Title: "Workflows: run selected", Hint: "n", Run: func(m *tuiModel) { tuiWorkflowsOf(m).startRun(m) }},
			{Title: "Workflows: edit selected JSON", Hint: "enter", Run: func(m *tuiModel) { tuiWorkflowsOf(m).editDef(m) }},
			{Title: "Workflows: approve gate", Hint: "a", Run: func(m *tuiModel) { tuiWorkflowsOf(m).approve() }},
			{Title: "Workflows: revise gate", Hint: "v", Run: func(m *tuiModel) { tuiWorkflowsOf(m).revise(m) }},
			{Title: "Workflows: retry failed stage", Hint: "R", Run: func(m *tuiModel) { tuiWorkflowsOf(m).retry() }},
			{Title: "Workflows: pick compare winner", Hint: "p", Run: func(m *tuiModel) { tuiWorkflowsOf(m).pick(m) }},
			{Title: "Workflows: stop run", Hint: "x", Run: func(m *tuiModel) { tuiWorkflowsOf(m).stopRun() }},
		},
	})
}
