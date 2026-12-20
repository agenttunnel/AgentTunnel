package main

// Remote mode: the window drives a daemon on another machine through a paired
// relay link (internal/remotelink). The daemon there owns projects, agents, and
// credentials; this process owns only windows. A saved pairing makes the next
// start remote, and pairing a running app moves its windows over at once.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	clientprefs "github.com/agenttunnel/agenttunnel-go/internal/prefs"
	"github.com/agenttunnel/agenttunnel-go/internal/remotelink"
)

// forgetWait bounds how long forgetting a pairing waits for the relay to revoke
// this computer's token.
const forgetWait = 5 * time.Second

// connSource is the connection handed to every page this app loads. Pairing
// replaces it while windows are open.
type connSource struct{ v atomic.Pointer[shellConn] }

func newConnSource(c shellConn) *connSource {
	s := &connSource{}
	s.v.Store(&c)
	return s
}

func (s *connSource) get() shellConn  { return *s.v.Load() }
func (s *connSource) set(c shellConn) { s.v.Store(&c) }

// remoteView is the pairing as the page shows it (at:remote-state). It carries
// no token.
type remoteView struct {
	Paired   bool   `json:"paired"`
	Name     string `json:"name,omitempty"`
	RelayURL string `json:"relayUrl,omitempty"`
	State    string `json:"state,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// Busy is set while a pairing is being redeemed or forgotten.
	Busy  bool   `json:"busy,omitempty"`
	Error string `json:"error,omitempty"`
	// Restart says this process has no daemon of its own to fall back to: it
	// started remote, so it must be reopened to run on this computer.
	Restart bool `json:"restart,omitempty"`
}

// remoteShell owns the pairing for one app process.
type remoteShell struct {
	state  string // state dir
	conn   *connSource
	local  *shellConn // the daemon to return to; nil when started remote
	emit   func(remoteView)
	reload func()

	mu      sync.Mutex
	link    *remotelink.Link
	profile remotelink.Profile
	view    remoteView
}

// start opens the link for p and points new pages at it.
func (r *remoteShell) start(p remotelink.Profile) error {
	r.mu.Lock()
	r.profile = p
	r.view = remoteView{Paired: true, Name: p.Name, RelayURL: p.RelayURL, State: string(remotelink.Attaching)}
	r.mu.Unlock()
	link, err := remotelink.Start(p, remotelink.Options{
		OnStatus: func(st remotelink.Status) {
			r.update(func(v *remoteView) { v.State, v.Detail = string(st.State), st.Detail })
		},
		OnFocus: showMainWindow,
		Logf:    log.Printf,
	})
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.link = link
	r.mu.Unlock()
	conn := remoteConn(link, p.Name)
	if prev := r.conn; prev != nil {
		prev.set(conn)
	} else {
		r.conn = newConnSource(conn)
	}
	// A later launch forwards to this app through the lock. Only the desktop's
	// own file: daemon.json stays with whatever daemon runs on this computer.
	if err := writeLaunchLock(r.state, launchLock{WsURL: conn.wsURL, Token: conn.token}); err != nil {
		log.Printf("agenttunnel-desktop: write launch lock: %v", err)
	}
	return nil
}

// remoteConn is the shell connection for a link. It looks like any attached
// daemon, on loopback; remote tells the page that paths are on another machine.
func remoteConn(link *remotelink.Link, name string) shellConn {
	return shellConn{
		wsURL:    link.WSURL(),
		httpURL:  link.HTTPURL(),
		token:    link.Token(),
		host:     name,
		attached: true,
		remote:   true,
		saved:    clientprefs.FetchFunc(link.HTTPURL(), link.Token()),
	}
}

// update changes the view and pushes it to every window.
func (r *remoteShell) update(change func(*remoteView)) {
	r.mu.Lock()
	change(&r.view)
	v, emit := r.view, r.emit
	r.mu.Unlock()
	if emit != nil {
		emit(v)
	}
}

// begin marks an action in progress, refusing a second one.
func (r *remoteShell) begin() bool {
	ok := false
	r.update(func(v *remoteView) {
		ok = !v.Busy
		v.Busy = true
		if ok {
			v.Error = ""
		}
	})
	return ok
}

// pair redeems a code, saves the pairing, and moves the open windows over. The
// daemon this process may host keeps running, and its agents with it, until the
// app quits.
func (r *remoteShell) pair(ctx context.Context, relayURL, code string) {
	if !r.begin() {
		return
	}
	err := func() error {
		p, err := remotelink.Pair(ctx, relayURL, code, deviceName())
		if err != nil {
			return err
		}
		if err := remotelink.Save(r.state, p); err != nil {
			return fmt.Errorf("save the pairing: %w", err)
		}
		r.closeLink()
		return r.start(p)
	}()
	if err != nil {
		r.update(func(v *remoteView) { v.Busy, v.Error = false, err.Error() })
		return
	}
	r.update(func(v *remoteView) { v.Busy = false })
	r.reload()
}

// forget removes the pairing here and, when the relay answers, there. Windows
// return to the daemon this process hosts or attached to at start.
func (r *remoteShell) forget(ctx context.Context) {
	if !r.begin() {
		return
	}
	r.mu.Lock()
	link := r.link
	clientID := r.profile.ClientID
	r.mu.Unlock()
	// notice says what the user must still do when the relay did not confirm.
	var notice string
	if link == nil || link.Status().State != remotelink.Revoked {
		var err error
		if link != nil {
			ctx, cancel := context.WithTimeout(ctx, forgetWait)
			err = link.Forget(ctx)
			cancel()
		} else {
			err = errors.New("no link to the relay")
		}
		if err != nil {
			// The token is removed here, so this computer can no longer reach
			// the daemon. The relay may still accept the token, so the device
			// has to be removed on the daemon's own machine.
			log.Printf("agenttunnel-desktop: revoke the pairing: %v", err)
			notice = "Removed here, but the relay did not confirm. On the daemon's machine, run `agenttunnel devices unpair " + clientID + "` to revoke this computer."
		}
	}
	if err := remotelink.Remove(r.state); err != nil {
		r.update(func(v *remoteView) { v.Busy, v.Error = false, "remove the pairing: "+err.Error() })
		return
	}
	r.closeLink()
	r.update(func(v *remoteView) { *v = remoteView{Restart: r.local == nil, Error: notice} })
	if r.local == nil {
		return
	}
	// The window goes back to the local daemon, not to the folder it was
	// launched with: that folder belongs to the remote machine.
	local := *r.local
	local.launchDir, local.launchThread = "", ""
	r.conn.set(local)
	if r.local.attached {
		removeLaunchLock(r.state) // an attached app holds no lock
	} else if err := writeLaunchLock(r.state, launchLock{WsURL: r.local.wsURL, Token: r.local.token}); err != nil {
		log.Printf("agenttunnel-desktop: write launch lock: %v", err)
	}
	r.reload()
}

func (r *remoteShell) closeLink() {
	r.mu.Lock()
	link := r.link
	r.link = nil
	r.mu.Unlock()
	if link != nil {
		link.Close()
	}
}

// install wires the page's side: it asks for the pairing state, and pairs or
// forgets from its form.
func (r *remoteShell) install(app *application.App) {
	r.mu.Lock()
	r.emit = func(v remoteView) { app.Event.Emit("at:remote-state", v) }
	r.mu.Unlock()
	r.reload = func() {
		for _, w := range app.Window.GetAll() {
			w.Reload()
		}
	}
	app.Event.On("at:remote-request", func(*application.CustomEvent) { r.update(func(*remoteView) {}) })
	app.Event.On("at:remote-pair", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		relay, _ := data["relay"].(string)
		code, _ := data["code"].(string)
		go r.pair(context.Background(), relay, code)
	})
	app.Event.On("at:remote-forget", func(*application.CustomEvent) { go r.forget(context.Background()) })
}

// savedRemote is the pairing this start should use. An unreadable profile is
// reported and skipped: the app still opens, and the user can pair again.
func savedRemote(state string) (remotelink.Profile, bool) {
	p, err := remotelink.Load(state)
	if err == nil {
		return p, true
	}
	if !errors.Is(err, fs.ErrNotExist) {
		log.Printf("agenttunnel-desktop: saved pairing: %v", err)
	}
	return remotelink.Profile{}, false
}

// runRemote shows a window onto the paired daemon. No daemon starts here, and
// this process writes nothing but its own launch lock.
func runRemote(state string, p remotelink.Profile, thread string, background bool) {
	r := &remoteShell{state: state}
	if err := r.start(p); err != nil {
		log.Fatalf("agenttunnel-desktop: %v", err)
	}
	defer removeLaunchLock(state)
	defer r.closeLink()
	conn := r.conn.get()
	conn.launchThread = thread
	r.conn.set(conn)
	if err := newApp(r, background, overlayAttached, nil).Run(); err != nil {
		log.Fatal(err)
	}
}

// remoteAppRunning reports whether the app named by the launch lock is alive. A
// link's /ws answers only while its daemon is reachable, but /healthz always
// does, and a second link on the same token would fight the first for the relay.
func remoteAppRunning(state string) bool {
	lock, ok := readLock(state)
	if !ok {
		return false
	}
	client := http.Client{Timeout: 2 * time.Second}
	res, err := client.Get(httpURLFromWS(lock.WsURL) + "/healthz")
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// focusRemote asks the paired app that holds the launch lock to show its window,
// on the thread if one is named. It works while the daemon is offline, unlike a
// forwarded app.open, which waits for the relay.
func focusRemote(state, thread string) bool {
	lock, ok := readLock(state)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u := httpURLFromWS(lock.WsURL) + "/focus?thread=" + url.QueryEscape(thread)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+lock.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusNoContent
}

// deviceName is how this computer appears in the daemon's device list.
func deviceName() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "Desktop"
	}
	return strings.TrimSuffix(name, ".local")
}
