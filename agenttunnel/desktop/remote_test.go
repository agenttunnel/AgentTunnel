package main

// Pairing moves a running app's pages to a daemon on another machine and back.
// The relay is real, the far daemon is a bare socket, and the windows are the
// asset handler they load from.

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/agenttunnel/agenttunnel-go/internal/remotelink"
	relaywire "github.com/agenttunnel/agenttunnel-go/pkg/relay"
)

const farCode = "ABCDE-12345"

// startFarDaemon registers a daemon at a fresh relay with farCode on offer. It
// answers prefs.get with a theme, so a page shows whose preferences it loaded.
func startFarDaemon(t *testing.T, ctx context.Context) (relay string) {
	t.Helper()
	srv, err := relaywire.New(relaywire.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	relay = "ws" + strings.TrimPrefix(ts.URL, "http")
	ws, _, err := websocket.Dial(ctx, relay+"/v1/daemon", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	send := func(v any) {
		data, _ := json.Marshal(v)
		_ = ws.Write(ctx, websocket.MessageText, data)
	}
	send(relaywire.Hello{T: "hello", Role: "daemon", Instance: strings.Repeat("a", 32), Secret: strings.Repeat("b", 64), Name: "office-pi"})
	send(relaywire.PairOffer{T: "pair-offer", Code: farCode})
	send(map[string]string{"t": "ping"})
	offered := make(chan struct{})
	go func() {
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var f struct{ T, C, ID, Method string }
			_ = json.Unmarshal(data, &f)
			if f.T == "pong" {
				close(offered)
			}
			if f.Method == "prefs.get" {
				send(map[string]any{"c": f.C, "id": f.ID, "result": map[string]string{"at.theme": "from-the-pi"}})
			}
		}
	}()
	select {
	case <-offered:
	case <-ctx.Done():
		t.Fatal("the relay never took the pairing code")
	}
	return relay
}

func TestPairingMovesWindowsToTheRemoteDaemonAndBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	relay := startFarDaemon(t, ctx)
	state := t.TempDir()
	local := shellConn{
		wsURL: "ws://127.0.0.1:1/ws", httpURL: "http://127.0.0.1:1", token: "local",
		saved: func() map[string]string { return map[string]string{"at.theme": "from-this-mac"} },
	}
	reloads := 0
	r := &remoteShell{state: state, conn: newConnSource(local), local: &local, reload: func() { reloads++ }}
	defer r.closeLink()
	page := func() string {
		rec := httptest.NewRecorder()
		clientAssets(r.conn.get).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		return rec.Body.String()
	}

	r.pair(ctx, relay, "ZZZZZ-ZZZZZ")
	if r.view.Error == "" || r.view.Busy || r.view.Paired || reloads != 0 || r.conn.get().remote {
		t.Fatalf("a wrong code must leave the app where it was: %+v", r.view)
	}

	r.pair(ctx, relay, farCode)
	if !r.view.Paired || r.view.Name != "office-pi" || r.view.Error != "" || reloads != 1 {
		t.Fatalf("after pairing: %+v, %d reloads", r.view, reloads)
	}
	if !strings.Contains(page(), "from-the-pi") {
		t.Fatal("the window still loads this computer's preferences")
	}
	payload, _ := json.Marshal(r.conn.get().payload())
	profile, ok := savedRemote(state)
	if !ok || profile.Token == "" {
		t.Fatal("the pairing was not saved for the next start")
	}
	view, _ := json.Marshal(r.view)
	if strings.Contains(string(payload)+string(view), profile.Token) {
		t.Fatal("the relay token reached the page")
	}
	if !strings.Contains(string(payload), `"remote":true`) {
		t.Fatalf("the page must know its daemon's paths are elsewhere: %s", payload)
	}
	if !remoteAppRunning(state) {
		t.Fatal("a second launch would not find this app and would fight it for the relay")
	}

	r.forget(ctx)
	if r.view.Paired || r.view.Restart || reloads != 2 || !strings.Contains(page(), "from-this-mac") {
		t.Fatalf("after forgetting: %+v, %d reloads", r.view, reloads)
	}
	if _, err := remotelink.Load(state); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the token is still on disk: %v", err)
	}
	if lock, _ := readLock(state); lock.WsURL != local.wsURL {
		t.Fatalf("launch lock = %+v, want the local daemon again", lock)
	}
}

// An app that started remote has no daemon to return to, and says so.
func TestForgettingInAnAppStartedRemoteAsksForARestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	relay := startFarDaemon(t, ctx)
	state := t.TempDir()
	p, err := remotelink.Pair(ctx, relay, farCode, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	r := &remoteShell{state: state, reload: func() { t.Error("there is nothing to reload onto") }}
	if err := r.start(p); err != nil {
		t.Fatal(err)
	}
	if err := r.link.Wait(ctx, remotelink.Live); err != nil {
		t.Fatal(err)
	}
	r.forget(ctx)
	if !r.view.Restart || r.view.Paired {
		t.Fatalf("view = %+v", r.view)
	}
}

func TestRemoteAppRunningNeedsALiveProcess(t *testing.T) {
	state := t.TempDir()
	if remoteAppRunning(state) {
		t.Fatal("no lock means no app")
	}
	ts := httptest.NewServer(http.NotFoundHandler())
	ts.Close()
	if err := writeLaunchLock(state, launchLock{WsURL: "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if remoteAppRunning(state) {
		t.Fatal("a stale lock must not stop the app from starting")
	}
	removeLaunchLock(state)
	if _, err := os.Stat(lockPath(state)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("lock not removed")
	}
}

// When the relay cannot confirm the revoke, the pairing is still removed here,
// the error says what to run on the daemon's machine, and the window does not
// replay the folder it was launched with on the remote machine.
func TestForgetWithoutTheRelayNamesTheDeviceToRemove(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	state := t.TempDir()
	p := remotelink.Profile{RelayURL: "ws://127.0.0.1:1", Token: strings.Repeat("t", 64), ClientID: "cid-7", Instance: strings.Repeat("i", 32), Name: "office-pi"}
	if err := remotelink.Save(state, p); err != nil {
		t.Fatal(err)
	}
	local := shellConn{wsURL: "ws://127.0.0.1:1/ws", httpURL: "http://127.0.0.1:1", token: "local", launchDir: "/remote/project", launchThread: "th_1"}
	r := &remoteShell{state: state, conn: newConnSource(local), local: &local, reload: func() {}}
	if err := r.start(p); err != nil {
		t.Fatal(err)
	}
	defer r.closeLink()

	r.forget(ctx)
	if !strings.Contains(r.view.Error, "agenttunnel devices unpair cid-7") {
		t.Fatalf("view error = %q, want the device to remove", r.view.Error)
	}
	if r.view.Paired {
		t.Fatal("the pairing should still be gone from this computer")
	}
	if _, err := remotelink.Load(state); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the token is still on disk: %v", err)
	}
	if got := r.conn.get(); got.launchDir != "" || got.launchThread != "" {
		t.Fatalf("the window would replay %q / %q on the local daemon", got.launchDir, got.launchThread)
	}
}
