package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/agenttunnel/agenttunnel-go/internal/transport"
)

// wireResp is one frame as a client reads it. Result stays raw, so each test
// decodes the shape it expects.
type wireResp struct {
	ID     string              `json:"id"`
	Result json.RawMessage     `json:"result"`
	Error  *transport.RPCError `json:"error"`
	Method string              `json:"method"`
	Params json.RawMessage     `json:"params"`
}

// wsInbox reads one socket. It queues the workflow.changed notifications it
// meets while waiting for a reply, so a change is never lost to a call.
type wsInbox struct {
	t     *testing.T
	c     *websocket.Conn
	notes []string
}

func (in *wsInbox) read() wireResp {
	in.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, msg, err := in.c.Read(ctx)
	if err != nil {
		in.t.Fatalf("read: %v", err)
	}
	var resp wireResp
	if err := json.Unmarshal(msg, &resp); err != nil {
		in.t.Fatalf("decode frame: %v", err)
	}
	if resp.Method == "workflow.changed" {
		var p struct {
			RunID string `json:"runId"`
		}
		json.Unmarshal(resp.Params, &p)
		in.notes = append(in.notes, p.RunID)
	}
	return resp
}

// call sends one RPC and returns its response, queueing notifications on the way.
func (in *wsInbox) call(id, method string, params any) wireResp {
	in.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	data, _ := json.Marshal(transport.Request{ID: id, Method: method, Params: mustJSON(in.t, params)})
	if err := in.c.Write(ctx, websocket.MessageText, data); err != nil {
		in.t.Fatalf("write %s: %v", method, err)
	}
	for {
		resp := in.read()
		if resp.ID == id {
			return resp
		}
	}
}

// nextChange waits for the next workflow.changed notification, taking one that
// is already queued first.
func (in *wsInbox) nextChange() string {
	in.t.Helper()
	for len(in.notes) == 0 {
		in.read()
	}
	id := in.notes[0]
	in.notes = in.notes[1:]
	return id
}

func onlyDesignWorkflow() map[string]any {
	return map[string]any{
		"name": "one stage",
		"nodes": []map[string]any{
			{"id": "p", "key": "p", "kind": "prompt", "prompt": "Summarize: {{task}}"},
			{"id": "d", "key": "design", "kind": "design", "label": "Design",
				"runtimes": []map[string]any{{"harness": "opencode"}}},
		},
		"edges": []map[string]any{{"from": "p", "to": "d"}},
	}
}

func TestWorkflowsSettingRoundTrip(t *testing.T) {
	d := newTestDaemon(t)
	conn, _ := dialWS(t, d)
	in := &wsInbox{t: t, c: conn}

	var view struct {
		Workflows bool `json:"workflows"`
	}
	json.Unmarshal(in.call("1", "settings.get", nil).Result, &view)
	if view.Workflows {
		t.Fatal("workflows on by default, want off")
	}
	in.call("2", "settings.set", map[string]any{"workflows": true})
	json.Unmarshal(in.call("3", "settings.get", nil).Result, &view)
	if !view.Workflows {
		t.Fatal("workflows not persisted")
	}
	in.call("4", "settings.set", map[string]any{"workflows": false})
	json.Unmarshal(in.call("5", "settings.get", nil).Result, &view)
	if view.Workflows {
		t.Fatal("workflows not disabled")
	}
}

// gatedWorkflow waits at its human gate, so its run stays in flight.
func gatedWorkflow() map[string]any {
	return map[string]any{
		"name": "gate",
		"nodes": []map[string]any{
			{"id": "p", "key": "p", "kind": "prompt", "prompt": "{{task}}"},
			{"id": "h", "key": "h", "kind": "human", "label": "Gate"},
		},
		"edges": []map[string]any{{"from": "p", "to": "h"}},
	}
}

// wfWaitDone blocks until the run's status reads done, following its changes.
func wfWaitDone(t *testing.T, in *wsInbox, runID string) {
	t.Helper()
	for {
		if id := in.nextChange(); id != runID {
			continue
		}
		var got struct {
			Status string `json:"status"`
		}
		json.Unmarshal(in.call("poll", "workflow.runGet", map[string]any{"runId": runID}).Result, &got)
		if got.Status != "active" {
			return
		}
	}
}

type wfListRow struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	WorkflowRun  string `json:"workflowRun"`
	WorkflowFrom string `json:"workflowFrom"`
}

func wfThreadList(t *testing.T, in *wsInbox, callID string) []wfListRow {
	t.Helper()
	var rows []wfListRow
	if err := json.Unmarshal(in.call(callID, "thread.list", map[string]any{}).Result, &rows); err != nil {
		t.Fatalf("thread.list: %v", err)
	}
	return rows
}

// A run shows on the thread it was started from, and a blank thread there
// takes the task as its title. A run that names no thread opens one of its
// own, also titled by its task. The active list holds only the runs in flight.
func TestWorkflowRunShowsOnItsThread(t *testing.T) {
	d := newTestDaemon(t)
	conn, _ := dialWS(t, d)
	in := &wsInbox{t: t, c: conn}

	in.call("s", "settings.set", map[string]any{"workflows": true})
	var design, gate struct {
		ID string `json:"id"`
	}
	json.Unmarshal(in.call("w1", "workflow.save", onlyDesignWorkflow()).Result, &design)
	json.Unmarshal(in.call("w2", "workflow.save", gatedWorkflow()).Result, &gate)
	if design.ID == "" || gate.ID == "" {
		t.Fatal("a saved workflow has no id")
	}

	var proj struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
	}
	json.Unmarshal(in.call("p", "project.create", map[string]any{"name": "P", "path": t.TempDir()}).Result, &proj)
	mkThread := func(callID, title string) string {
		var created struct {
			ThreadID string `json:"threadId"`
		}
		params := map[string]any{"projectId": proj.Project.ID}
		if title != "" {
			params["title"] = title
		}
		json.Unmarshal(in.call(callID, "thread.create", params).Result, &created)
		return created.ThreadID
	}
	// The named thread keeps its title; the blank one takes the task's.
	named := mkThread("t1", "T")
	blank := mkThread("t2", "")

	var run1, run2, run3 struct {
		ID string `json:"id"`
	}
	json.Unmarshal(
		in.call("r1", "workflow.run", map[string]any{"workflowId": design.ID, "threadId": named, "task": "the login page"}).Result,
		&run1)
	wfWaitDone(t, in, run1.ID)
	json.Unmarshal(
		in.call("r2", "workflow.run", map[string]any{"workflowId": gate.ID, "threadId": blank, "task": "cache the tokens"}).Result,
		&run2)
	// A run that names no thread opens one of its own.
	json.Unmarshal(
		in.call("r3", "workflow.run", map[string]any{"workflowId": gate.ID, "projectId": proj.Project.ID, "task": "shrink the bundle"}).Result,
		&run3)
	if run1.ID == "" || run2.ID == "" || run3.ID == "" {
		t.Fatal("a started run has no id")
	}

	byID := map[string]wfListRow{}
	for _, r := range wfThreadList(t, in, "l1") {
		byID[r.ID] = r
	}
	if r := byID[named]; r.WorkflowRun != run1.ID || r.Title != "T" {
		t.Fatalf("named thread: title=%q run=%q, want run %s titled \"T\"", r.Title, r.WorkflowRun, run1.ID)
	}
	if r := byID[blank]; r.WorkflowRun != run2.ID || r.Title != "cache the tokens" {
		t.Fatalf("blank thread: title=%q run=%q, want run %s titled by its task", r.Title, r.WorkflowRun, run2.ID)
	}
	openedRow := wfListRow{}
	for _, r := range wfThreadList(t, in, "l2") {
		if r.WorkflowRun == run3.ID {
			openedRow = r
		}
	}
	if openedRow.Title != "shrink the bundle" {
		t.Fatalf("the opened thread's title = %q, want \"shrink the bundle\"", openedRow.Title)
	}

	// The design stage's thread leads back to the thread showing its run. The
	// gated runs open no stage.
	stagesOf := map[string]int{}
	for _, r := range wfThreadList(t, in, "l5") {
		stagesOf[r.WorkflowFrom]++
	}
	if stagesOf[named] != 1 {
		t.Fatalf("stage threads by host = %v, want one for %s", stagesOf, named)
	}

	// The active list carries only the runs in flight; the list of every run
	// keeps the finished one too.
	var active []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.Unmarshal(in.call("l3", "workflow.runs", map[string]any{"active": true}).Result, &active)
	if len(active) != 2 || active[0].Status != "active" || active[1].Status != "active" ||
		(active[0].ID != run2.ID && active[0].ID != run3.ID) || (active[1].ID != run2.ID && active[1].ID != run3.ID) {
		t.Fatalf("active runs = %+v, want runs %s and %s, both active", active, run2.ID, run3.ID)
	}
	var all []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.Unmarshal(in.call("l4", "workflow.runs", map[string]any{}).Result, &all)
	if len(all) != 3 {
		t.Fatalf("every run = %+v, want the three this test started", all)
	}
}

// Saving, duplicating and running are refused while the setting is off. With
// it on, a saved workflow runs headless over the socket and reports its change.
func TestWorkflowsGateAndHeadlessRunOverSocket(t *testing.T) {
	d := newTestDaemon(t)
	conn, _ := dialWS(t, d)
	in := &wsInbox{t: t, c: conn}

	refused := in.call("1", "workflow.save", map[string]any{"name": "x", "nodes": []any{}, "edges": []any{}})
	if refused.Error == nil || !strings.Contains(refused.Error.Message, "experimental") {
		t.Fatalf("save with the setting off = %+v, want the experimental refusal", refused.Error)
	}
	if run := in.call("2", "workflow.run", map[string]any{"workflowId": "wf-none", "general": true, "task": "x"}); run.Error == nil {
		t.Fatal("run with the setting off was accepted")
	}

	in.call("3", "settings.set", map[string]any{"workflows": true})
	saved := in.call("4", "workflow.save", onlyDesignWorkflow())
	if saved.Error != nil {
		t.Fatalf("save: %v", saved.Error.Message)
	}
	var wf struct {
		ID string `json:"id"`
	}
	json.Unmarshal(saved.Result, &wf)
	if wf.ID == "" {
		t.Fatal("saved workflow has no id")
	}
	if dup := in.call("5", "workflow.duplicate", map[string]any{"id": wf.ID, "name": "copy"}); dup.Error != nil {
		t.Fatalf("duplicate: %v", dup.Error.Message)
	}

	started := in.call("6", "workflow.run", map[string]any{"workflowId": wf.ID, "general": true, "task": "the login page"})
	if started.Error != nil {
		t.Fatalf("run: %v", started.Error.Message)
	}
	var run struct {
		ID string `json:"id"`
	}
	json.Unmarshal(started.Result, &run)

	// The run is done once its only stage settles. Each change reaches the
	// socket as a notification naming the run.
	for {
		if id := in.nextChange(); id != run.ID {
			continue
		}
		state := in.call("7", "workflow.runGet", map[string]any{"runId": run.ID})
		var got struct {
			Status string `json:"status"`
		}
		json.Unmarshal(state.Result, &got)
		if got.Status == "done" {
			return
		}
	}
}
