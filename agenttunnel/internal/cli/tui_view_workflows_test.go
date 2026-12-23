package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// tuiWorkflowReplies scripts the Workflows tab: one saved workflow, one run
// paused at a review gate, one schedule.
func tuiWorkflowReplies(t *testing.T) map[string]string {
	t.Helper()
	replies := tuiViewReplies()

	gatedDef := workflow.Workflow{
		ID: "wf-gated", Name: "Gated build",
		Nodes: []workflow.Node{
			{ID: "prompt", Key: "prompt", Kind: workflow.KindPrompt, Label: "Task"},
			{ID: "design", Key: "design", Kind: workflow.KindDesign, Label: "Design"},
			{ID: "review", Key: "review", Kind: workflow.KindReview, Label: "Review"},
			{ID: "build", Key: "build", Kind: workflow.KindImplement, Label: "Build"},
		},
		Edges: []workflow.Edge{
			{From: "prompt", To: "design"},
			{From: "design", To: "review"},
			{From: "review", To: "build"},
		},
		UpdatedAt: time.Now().UTC(),
	}
	run := &workflow.Run{
		ID: "run-1", WorkflowID: gatedDef.ID, Def: gatedDef, Task: "ship it",
		Status: workflow.RunActive, StartedAt: time.Now().UTC(),
		Nodes: map[string]*workflow.NodeRun{
			"design": {Status: workflow.StatusDone},
			"review": {Status: workflow.StatusWaiting, Note: "the review gave no verdict"},
			"build":  {Status: workflow.StatusPending},
		},
	}
	runRaw, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	defsRaw, _ := json.Marshal([]workflow.Workflow{gatedDef})
	schedulesRaw, _ := json.Marshal([]workflow.Schedule{
		{ID: "sch-1", WorkflowID: "wf-gated", Cron: "0 9 * * 1-5", Task: "nightly", NextAt: time.Now().Add(time.Hour)},
	})
	replies["workflow.list"] = string(defsRaw)
	replies["workflow.runs"] = "[" + string(runRaw) + "]"
	replies["workflow.schedules"] = string(schedulesRaw)
	replies["workflow.runGet"] = string(runRaw)
	replies["workflow.decide"] = string(runRaw)
	replies["workflow.stop"] = string(runRaw)
	replies["workflow.run"] = string(runRaw)
	replies["workflow.save"] = `{"id":"wf-gated","name":"Gated build","nodes":[],"edges":[]}`
	replies["workflow.duplicate"] = `{"id":"wf-copy","name":"Gated build copy","nodes":[],"edges":[]}`
	replies["workflow.delete"] = `{"ok":true}`
	replies["workflow.schedule"] = `{"id":"sch-2","workflowId":"wf-gated","cron":"0 9 * * *","task":"x","nextAt":"2099-01-01T00:00:00Z"}`
	replies["workflow.unschedule"] = `{"ok":true}`
	return replies
}

func loadWorkflowsView(t *testing.T) (*tuiModel, *tuiFakeCaller) {
	t.Helper()
	m := tuiViewModel()
	c := &tuiFakeCaller{replies: tuiWorkflowReplies(t)}
	m.view = tuiViewWorkflows
	tuiViewOf(t, tuiViewWorkflows).Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)
	st := tuiWorkflowsOf(m)
	if len(st.defs) == 0 || len(st.runs) == 0 {
		t.Fatalf("view did not load: defs=%d runs=%d err=%v", len(st.defs), len(st.runs), c.errs)
	}
	return m, c
}

func TestTUIViewWorkflowsRendersAndRuns(t *testing.T) {
	m, c := loadWorkflowsView(t)
	out := render(m, 100, 30)
	for _, want := range []string{"Gated build", "wf-gated", "run-1", "waiting", "sch-1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("workflows view missing %q:\n%s", want, out)
		}
	}

	// Move to the run (one workflow row down): its stages and the gate note
	// appear under it, then approve the gate.
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyDown})
	if out := render(m, 100, 30); !strings.Contains(out, "the review gave no verdict") {
		t.Fatalf("run stages missing the gate note:\n%s", out)
	}
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'a'})
	tuiWaitIdle(t, &tuiWorkflowsOf(m).tuiBase)
	if !c.sent("workflow.decide", `"nodeId":"review"`, `"action":"approve"`) {
		t.Fatalf("approve did not send workflow.decide; calls: %+v", c.calls)
	}
}

func TestTUIViewWorkflowsReviseAndRetry(t *testing.T) {
	m, c := loadWorkflowsView(t)
	st := tuiWorkflowsOf(m)
	// Make the run's gate a failed stage for the retry path, directly in state.
	st.runs[0].Nodes["review"].Status = workflow.StatusFailed
	st.runs[0].Nodes["review"].Note = "an agent failed"
	st.section = tuiWFRuns
	st.index = 0

	// v on a failed stage says it is not waiting; R retries it.
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'v'})
	if m.editReq != nil {
		t.Fatal("revise on a failed stage opened the editor")
	}
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'R'})
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("workflow.decide", `"nodeId":"review"`, `"action":"retry"`) {
		t.Fatalf("retry did not send workflow.decide; calls: %+v", c.calls)
	}

	// Back to waiting: v opens the editor, and saving sends the revision.
	st.runs[0].Nodes["review"].Status = workflow.StatusWaiting
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'v'})
	if m.editReq == nil {
		t.Fatal("revise on a waiting gate did not open the editor")
	}
	m.editReq.save(m, "tighten the intro")
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("workflow.decide", `"action":"revise"`, "tighten the intro") {
		t.Fatalf("revise did not send workflow.decide; calls: %+v", c.calls)
	}
}

func TestTUIViewWorkflowsStartStopAndSchedule(t *testing.T) {
	m, c := loadWorkflowsView(t)
	st := tuiWorkflowsOf(m)

	// n on the workflow prompts for a task; submitting starts the run in the
	// focused thread's project (t1 is in p1).
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'n'})
	if m.dialog == nil {
		t.Fatal("run did not open a task prompt")
	}
	tuiDialogKey(m, tuiKey{Kind: keyRune, Rune: 'x'})
	tuiDialogKey(m, tuiEnter)
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("workflow.run", `"workflowId":"wf-gated"`, `"projectId":"p1"`) {
		t.Fatalf("start did not send workflow.run; calls: %+v", c.calls)
	}

	// x on the run stops it.
	st.section = tuiWFRuns
	st.index = 0
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'x'})
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("workflow.stop", `"runId":"run-1"`) {
		t.Fatalf("stop did not send workflow.stop; calls: %+v", c.calls)
	}

	// s on a workflow prompts cron then task, then schedules.
	st.section = tuiWFWorkflows
	st.index = 0
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 's'})
	if m.dialog == nil {
		t.Fatal("schedule did not open a cron prompt")
	}
	for _, r := range "0 9 * * *" {
		tuiDialogKey(m, tuiKey{Kind: keyRune, Rune: r})
	}
	tuiDialogKey(m, tuiEnter)
	if m.dialog == nil {
		t.Fatal("schedule did not chain to a task prompt")
	}
	for _, r := range "nightly" {
		tuiDialogKey(m, tuiKey{Kind: keyRune, Rune: r})
	}
	tuiDialogKey(m, tuiEnter)
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("workflow.schedule", `"cron":"0 9 * * *"`, `"projectId":"p1"`) {
		t.Fatalf("schedule did not send workflow.schedule; calls: %+v", c.calls)
	}
}

func TestTUIViewWorkflowsEditDuplicateDelete(t *testing.T) {
	m, c := loadWorkflowsView(t)
	st := tuiWorkflowsOf(m)

	// Enter on a workflow opens its JSON in the editor; saving round-trips.
	tuiKeys(t, m, tuiViewWorkflows, tuiEnter)
	if m.editReq == nil {
		t.Fatal("enter on a workflow did not open the editor")
	}
	saved := strings.Replace(m.editReq.text, "Gated build", "Renamed build", 1)
	m.editReq.save(m, saved)
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("workflow.save", "Renamed build") {
		t.Fatalf("edit did not send workflow.save; calls: %+v", c.calls)
	}

	// d prompts for the copy's name; submitting duplicates.
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'd'})
	if m.dialog == nil {
		t.Fatal("duplicate did not open a name prompt")
	}
	tuiDialogKey(m, tuiEnter) // accepts the prefilled "… copy"
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("workflow.duplicate", `"id":"wf-gated"`) {
		t.Fatalf("duplicate did not send workflow.duplicate; calls: %+v", c.calls)
	}

	// D twice deletes; the first press only arms.
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'D'})
	if c.sent("workflow.delete") {
		t.Fatal("first D deleted; it should only arm")
	}
	tuiKeys(t, m, tuiViewWorkflows, tuiKey{Kind: keyRune, Rune: 'D'})
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("workflow.delete", `"id":"wf-gated"`) {
		t.Fatalf("second D did not send workflow.delete; calls: %+v", c.calls)
	}
}

func TestTUIViewCheckpointsRewind(t *testing.T) {
	m := tuiViewModel()
	replies := tuiViewReplies()
	replies["thread.checkpoints"] = `[{"id":"cp-1","turn":1,"anchorMessageId":"msg-1","files":2,"additions":10,"deletions":3,"ready":true},{"id":"cp-2","turn":2,"anchorMessageId":"msg-2","files":1,"additions":4,"deletions":0,"ready":true}]`
	replies["thread.checkpoint.diff"] = `{"files":[{"path":"a.go","additions":1,"deletions":0,"lines":[{"new":1,"kind":"add","text":"hi"}]}],"raw":"diff --git a/a.go b/a.go\n+hi\n","empty":false}`
	replies["thread.rewind"] = `{"ok":true,"turn":2,"checkpointId":"cp-2","safetyRef":"refs/agenttunnel/safety/t1/rw-1","prompt":{"text":"do it"},"restoredFiles":{"restored":["a.go"],"deleted":[],"truncated":false}}`
	c := &tuiFakeCaller{replies: replies}
	m.view = tuiViewCheckpoints
	tuiViewOf(t, tuiViewCheckpoints).Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)
	st := tuiCheckpointsOf(m)
	if len(st.rows) != 2 {
		t.Fatalf("checkpoints did not load: %d rows", len(st.rows))
	}
	out := render(m, 100, 30)
	for _, want := range []string{"turn 1", "cp-1", "turn 2", "ready"} {
		if !strings.Contains(out, want) {
			t.Fatalf("checkpoints view missing %q:\n%s", want, out)
		}
	}

	// Enter reads the selected turn's diff.
	tuiKeys(t, m, tuiViewCheckpoints, tuiEnter)
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("thread.checkpoint.diff", `"checkpointId":"cp-1"`) {
		t.Fatalf("enter did not read the diff; calls: %+v", c.calls)
	}

	// R twice rewinds the conversation to turn 1; the first press only arms.
	tuiKeys(t, m, tuiViewCheckpoints, tuiKey{Kind: keyRune, Rune: 'R'})
	if c.sent("thread.rewind") {
		t.Fatal("first R rewound; it should only arm")
	}
	tuiKeys(t, m, tuiViewCheckpoints, tuiKey{Kind: keyRune, Rune: 'R'})
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("thread.rewind", `"toMessageId":"msg-1"`, `"restoreFiles":false`) {
		t.Fatalf("second R did not rewind; calls: %+v", c.calls)
	}
}

func TestTUIViewSettingsAutopilotSection(t *testing.T) {
	m := tuiViewModel()
	replies := tuiViewReplies()
	replies["settings.get"] = `{"workdir":"/w","autoMode":false,"roles":[{"id":"executor","name":"Executor","harness":"claude","model":"m1","enabled":true}],"lead":{"harness":"","model":""},"staleAfterMinutes":10,"experimentalRoles":false,"workflows":false,"autopilot":{"mode":"off","serve":false,"serveModel":"LiquidAI/d1-2B-GGUF:Q4_K_M","endpoint":"http://127.0.0.1:8080","decisionModel":"LiquidAI/d1-2B","rules":"- Typos go to haiku","models":[{"harness":"claude","model":"haiku","note":"small and fast"}]},"autopilotServe":{"state":"stopped"}}`
	replies["settings.set"] = replies["settings.get"]
	c := &tuiFakeCaller{replies: replies}
	m.view = tuiViewSettings
	tuiViewOf(t, tuiViewSettings).Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)
	st := tuiSettingsOf(m)

	out := render(m, 100, 40)
	for _, want := range []string{"Autopilot", "off", "LiquidAI/d1-2B", "serve model  LiquidAI/d1-2B-GGUF:Q4_K_M", "claude/haiku", "Workflows"} {
		if !strings.Contains(out, want) {
			t.Fatalf("settings missing %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "serve model"); n != 1 {
		t.Fatalf("settings labels %d rows \"serve model\", want only the served spec:\n%s", n, out)
	}

	// A cycles the mode: off → shadow, one whole-config settings.set.
	tuiKeys(t, m, tuiViewSettings, tuiKey{Kind: keyRune, Rune: 'A'})
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("settings.set", `"mode":"shadow"`) {
		t.Fatalf("A did not cycle the mode; calls: %+v", c.calls)
	}

	// S toggles serving on.
	tuiKeys(t, m, tuiViewSettings, tuiKey{Kind: keyRune, Rune: 'S'})
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("settings.set", `"serve":true`) {
		t.Fatalf("S did not toggle serve; calls: %+v", c.calls)
	}
	_ = st
}
