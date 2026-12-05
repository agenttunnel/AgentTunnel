package transport

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/coder/websocket"
)

// TestClientHelloMarksShell: a desktop client says hello and the daemon then
// reports a shell attached, so a launcher press is answered in place instead of
// starting a new app process.
func TestClientHelloMarksShell(t *testing.T) {
	_, srv, url := newOpenFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), waitDeadline)
	defer cancel()

	c, _, err := websocket.Dial(ctx, url+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()

	if srv.HasShell() {
		t.Fatal("a fresh connection reported a shell")
	}
	req, _ := json.Marshal(map[string]any{
		"id": "hello", "method": "client.hello", "params": map[string]any{"shell": true},
	})
	if err := c.Write(ctx, websocket.MessageText, req); err != nil {
		t.Fatal(err)
	}
	if reply := readReply(t, ctx, c, "hello"); reply["ok"] != true {
		t.Fatalf("client.hello reply = %v", reply)
	}
	if !srv.HasShell() {
		t.Fatal("client.hello did not mark the client as a shell")
	}
}

// TestPlainClientIsNotAShell: an ordinary client (the web UI, a test) must not
// make the daemon believe a shell can answer the launcher press.
func TestPlainClientIsNotAShell(t *testing.T) {
	_, srv, url := newOpenFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), waitDeadline)
	defer cancel()

	c, _, err := websocket.Dial(ctx, url+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	req, _ := json.Marshal(map[string]any{"id": "1", "method": "project.list"})
	if err := c.Write(ctx, websocket.MessageText, req); err != nil {
		t.Fatal(err)
	}
	readReply(t, ctx, c, "1")
	if srv.HasShell() {
		t.Fatal("a plain client reported a shell")
	}
}

// readReply reads until the reply with the given id arrives, skipping pushed
// frames and replies to other calls. Result is left raw: project.list returns
// an array, client.hello an object.
func readReply(t *testing.T, ctx context.Context, c *websocket.Conn, id string) map[string]any {
	t.Helper()
	for {
		_, msg, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for reply %q: %v", id, err)
		}
		var frame struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(msg, &frame) != nil || frame.ID != id {
			continue
		}
		out := map[string]any{}
		_ = json.Unmarshal(frame.Result, &out)
		return out
	}
}

// TestAppInfoReportsLauncherOwnership: a shell must know whether the daemon
// holds the launcher chord, so it can bind the chord itself when it does not.
func TestAppInfoReportsLauncherOwnership(t *testing.T) {
	disp := NewDispatcher(DispatcherDeps{})
	srv := NewServer(disp, nil, nil, "", nil, nil)

	res, err := disp.Handle(context.Background(), Request{ID: "1", Method: "app.info"})
	if err != nil {
		t.Fatalf("app.info: %v", err)
	}
	info, ok := srv.withWebURL(res).(map[string]any)
	if !ok {
		t.Fatalf("app.info result = %T", res)
	}
	if holds, present := info["launcherShortcut"]; !present || holds != false {
		t.Fatalf("launcherShortcut = %v (present %v), want false by default", holds, present)
	}

	srv.SetHoldsLauncher(true)
	info, _ = srv.withWebURL(res).(map[string]any)
	if info["launcherShortcut"] != true {
		t.Fatalf("launcherShortcut after SetHoldsLauncher = %v, want true", info["launcherShortcut"])
	}
}
