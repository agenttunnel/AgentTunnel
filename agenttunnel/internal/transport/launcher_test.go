package transport

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/coder/websocket"
)

// TestShowLauncherPrefersResidentLauncher: with the resident launcher and an
// open desktop app both attached, a press goes to the launcher alone, so the
// app does not show a second panel.
func TestShowLauncherPrefersResidentLauncher(t *testing.T) {
	_, srv, url := newOpenFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), waitDeadline)
	defer cancel()
	app := dialHello(t, ctx, url, map[string]any{"shell": true})
	launcher := dialHello(t, ctx, url, map[string]any{"launcher": true})

	if !srv.ShowLauncher() {
		t.Fatal("ShowLauncher reported no client with a launcher attached")
	}
	readPush(t, ctx, launcher, "app.launcher")
	if gotLauncherPush(t, ctx, app) {
		t.Fatal("the desktop app was asked to show its panel beside the resident launcher")
	}
}

// TestShowLauncherFallsBackToShells: without the resident launcher, an open
// desktop app shows its own panel.
func TestShowLauncherFallsBackToShells(t *testing.T) {
	_, srv, url := newOpenFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), waitDeadline)
	defer cancel()
	app := dialHello(t, ctx, url, map[string]any{"shell": true})

	if !srv.ShowLauncher() {
		t.Fatal("ShowLauncher reported no client with a shell attached")
	}
	readPush(t, ctx, app, "app.launcher")
}

// TestShowLauncherWaitsForLauncher: a press with nothing attached is held, and
// the launcher that says hello next shows it, so a press during the launcher's
// boot is not lost. A plain client (the web UI) is never asked.
func TestShowLauncherWaitsForLauncher(t *testing.T) {
	_, srv, url := newOpenFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), waitDeadline)
	defer cancel()
	plain := dial(t, ctx, url)

	if srv.ShowLauncher() {
		t.Fatal("ShowLauncher reported a client with only a plain client attached")
	}
	if gotLauncherPush(t, ctx, plain) {
		t.Fatal("a plain client was asked to show the launcher")
	}
	launcher := dialHello(t, ctx, url, map[string]any{"launcher": true})
	readPush(t, ctx, launcher, "app.launcher")
	// Delivered once: the next launcher to attach is not shown it again.
	again := dialHello(t, ctx, url, map[string]any{"launcher": true})
	if gotLauncherPush(t, ctx, again) {
		t.Fatal("a held press was shown twice")
	}
}

func dial(t *testing.T, ctx context.Context, url string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(ctx, url+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

// dialHello connects and says client.hello with params, waiting for the reply.
func dialHello(t *testing.T, ctx context.Context, url string, params map[string]any) *websocket.Conn {
	t.Helper()
	c := dial(t, ctx, url)
	req, _ := json.Marshal(map[string]any{"id": "hello", "method": "client.hello", "params": params})
	if err := c.Write(ctx, websocket.MessageText, req); err != nil {
		t.Fatal(err)
	}
	if reply := readReply(t, ctx, c, "hello"); reply["ok"] != true {
		t.Fatalf("client.hello reply = %v", reply)
	}
	return c
}

// readPush reads until a pushed frame with method arrives.
func readPush(t *testing.T, ctx context.Context, c *websocket.Conn, method string) {
	t.Helper()
	for {
		_, msg, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for %s: %v", method, err)
		}
		var frame struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(msg, &frame) == nil && frame.Method == method {
			return
		}
	}
}

// gotLauncherPush reports whether an app.launcher push reached c before the
// reply to a call made now. Frames on one socket are ordered, so a push sent
// before the call cannot arrive after its reply.
func gotLauncherPush(t *testing.T, ctx context.Context, c *websocket.Conn) bool {
	t.Helper()
	req, _ := json.Marshal(map[string]any{"id": "probe", "method": "project.list"})
	if err := c.Write(ctx, websocket.MessageText, req); err != nil {
		t.Fatal(err)
	}
	for {
		_, msg, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for the probe reply: %v", err)
		}
		var frame struct {
			ID     string `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(msg, &frame) != nil {
			continue
		}
		if frame.Method == "app.launcher" {
			return true
		}
		if frame.ID == "probe" {
			return false
		}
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
