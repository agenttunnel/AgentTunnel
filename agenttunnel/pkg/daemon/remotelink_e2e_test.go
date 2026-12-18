package daemon

// A laptop driving this daemon: a real atrelay, a real daemon, and the desktop's
// remote link in between. The laptop side speaks only what a window speaks, the
// loopback WebSocket and HTTP routes.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/remotelink"
)

func linkHTTP(t *testing.T, l *remotelink.Link, method, path string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, l.HTTPURL()+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+l.Token())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, data
}

func waitForPush(t *testing.T, c *websocket.Conn, method string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for %s: %v", method, err)
		}
		var f struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(data, &f) == nil && f.Method == method {
			return f.Params
		}
	}
}

func TestRemoteLinkDrivesTheDaemon(t *testing.T) {
	base := startAtrelay(t)
	d := newTestDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := d.Relay.Enable(base); err != nil {
		t.Fatal(err)
	}
	if err := d.Relay.WaitConnected(ctx); err != nil {
		t.Fatal(err)
	}
	console := dialAt(t, wsBase(t, d), "secret")
	var offer struct {
		Code string `json:"code"`
	}
	json.Unmarshal(call(t, console, "p", "relay.pair.start", nil), &offer)
	profile, err := remotelink.Pair(ctx, base, offer.Code, "home laptop")
	if err != nil {
		t.Fatal(err)
	}
	l, err := remotelink.Start(profile, remotelink.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	wait := func(want remotelink.State) {
		t.Helper()
		if err := l.Wait(ctx, want); err != nil {
			t.Fatalf("link never became %s: %+v", want, l.Status())
		}
	}
	wait(remotelink.Live)

	// A turn runs on the daemon and streams back; a second window sees only the
	// thread list nudge.
	window, launcher := dialAt(t, l.WSURL(), l.Token()), dialAt(t, l.WSURL(), l.Token())
	var created struct {
		ThreadID contracts.ThreadID `json:"threadId"`
	}
	json.Unmarshal(call(t, window, "1", "thread.create", map[string]any{"title": "from home"}), &created)
	call(t, window, "2", "thread.subscribe", map[string]any{"threadId": created.ThreadID})
	startTurn(t, window, "3", string(created.ThreadID), "build it")
	waitForEvent(t, window, contracts.EvtAgentOutput)
	waitForEvent(t, window, contracts.EvtTaskDispatched)
	waitForReply(t, window, "3")
	if p := waitForPush(t, launcher, "thread.changed"); p["threadId"] != string(created.ThreadID) {
		t.Fatalf("launcher heard about %v", p)
	}

	// An image bigger than one chunk lands in the daemon's store and reads back.
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0, 1, 2, 250}, 700_000)...)
	thread := "/attachments?threadId=" + string(created.ThreadID)
	status, body := linkHTTP(t, l, "POST", thread+"&name=shot.png", png)
	var ref contracts.ImageRef
	if err := json.Unmarshal(body, &ref); status != 200 || err != nil || ref.Size != int64(len(png)) {
		t.Fatalf("upload: %d %s", status, body)
	}
	if status, body = linkHTTP(t, l, "GET", thread+"&id="+ref.ID, nil); status != 200 || !bytes.Equal(body, png) {
		t.Fatalf("download: %d, %d bytes", status, len(body))
	}
	// Refusals keep the status the daemon's own route answers.
	if status, body = linkHTTP(t, l, "POST", thread, []byte("not an image")); status != http.StatusBadRequest {
		t.Fatalf("a text upload: %d %s", status, body)
	}
	if status, _ = linkHTTP(t, l, "GET", thread+"&id="+strings.Repeat("0", 32), nil); status != http.StatusNotFound {
		t.Fatalf("an unknown image: %d", status)
	}

	// Preferences are the daemon's, and a change reaches the open windows.
	if status, body = linkHTTP(t, l, "POST", "/prefs", []byte(`{"at.theme":"nord"}`)); status != http.StatusNoContent {
		t.Fatalf("save prefs: %d %s", status, body)
	}
	if p := waitForPush(t, window, "prefs.changed"); p["at.theme"] != "nord" {
		t.Fatalf("prefs push = %v", p)
	}
	if d.Prefs.Snapshot()["at.theme"] != "nord" {
		t.Fatal("the preference was not saved on the daemon")
	}
	if status, body = linkHTTP(t, l, "GET", "/prefs", nil); status != 200 || !strings.Contains(string(body), `"nord"`) {
		t.Fatalf("read prefs: %d %s", status, body)
	}

	// The daemon leaves the relay and returns; the same pairing resumes.
	if err := d.Relay.Disable(); err != nil {
		t.Fatal(err)
	}
	wait(remotelink.Offline)
	if err := d.Relay.Enable(base); err != nil {
		t.Fatal(err)
	}
	wait(remotelink.Live)
	again := dialAt(t, l.WSURL(), l.Token())
	var threads []struct {
		ID contracts.ThreadID `json:"id"`
	}
	json.Unmarshal(call(t, again, "1", "thread.list", nil), &threads)
	if !containsThread(threads, created.ThreadID) {
		t.Fatalf("thread missing after the daemon returned: %+v", threads)
	}
	// The relay is configured on the daemon's own machine only.
	if msg := rpcErrorText(t, again, "2", "relay.pair.start", nil); msg == "" {
		t.Fatal("a paired laptop must not mint pairing codes")
	}

	// Unpaired at the console: final for this token.
	call(t, console, "u", "relay.unpair", map[string]any{"clientId": profile.ClientID})
	wait(remotelink.Revoked)
}
