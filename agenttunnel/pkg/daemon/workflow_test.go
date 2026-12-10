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
