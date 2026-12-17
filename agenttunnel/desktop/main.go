// Command agenttunnel-desktop is the desktop client. It embeds the AgentTunnel
// daemon on a loopback port, attaches to a daemon another process owns
// (started by the `agenttunnel` CLI or left running in the background), or drives a
// paired daemon on another machine through a relay, and opens a native window (system webview) onto the UI. The UI is just another client: it
// talks to the daemon over the same WebSocket API that web and mobile use.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	clientprefs "github.com/agenttunnel/agenttunnel-go/internal/prefs"
	"github.com/agenttunnel/agenttunnel-go/internal/toolcli"
	"github.com/agenttunnel/agenttunnel-go/internal/webui"
	"github.com/agenttunnel/agenttunnel-go/pkg/daemon"
)

//go:embed all:frontend/dist
var assets embed.FS

// version is the release version, set at link time by the release workflow
// (-ldflags "-X main.version=..."). Local builds report "dev".
var version = "dev"

// keepRunning mirrors desktop-prefs.json: when the window closes, a
// desktop-owned daemon keeps serving instead of exiting with the app.
var keepRunning atomic.Bool

// openOnConnect names a thread for the next freshly loaded main window. The
// status island sets it when it recreates a main window that keep-running
// destroyed — the app.open broadcast died with the old page — so the fresh
// page opens the clicked thread through its connection answer, exactly like a
// launch thread. Spent by the first page that asks for its connection.
var openOnConnect atomic.Value // string

// islandLive records that this process shows the status island's pill: while
// the pill is up, the app can always bring a main window back, so the launch
// lock must stay too — a fresh `agenttunnel` forwards to the pill (recreating
// the window) instead of attaching as a second app that would stack a second
// pill on the same housing.
var islandLive atomic.Bool

// islandEnabled mirrors desktop-prefs.json's island flag. newApp reads it once
// to decide whether to install the island, so a toggle applies on the next
// launch; later reads give the settings toggle the saved value.
var islandEnabled atomic.Bool

// relock, set by the app that owns the launch lock (only runOwned), rewrites
// it after a keep-running close dropped it: while this process can show a
// window again, a fresh agenttunnel must forward here, not attach.
var relock func()

// windowClosed records that keep-running let the main window close (only the
// desktop-owned app sets it): the window is destroyed, so a plain Show would
// have to recreate it. The status island resets it when it does.
var windowClosed atomic.Bool

func main() {
	// Arguments mean someone invoked this binary as a CLI. `tool` is the
	// agent-callable subcommand; a single directory argument opens a thread in
	// that project (forwarded to the running app when there is one); anything
	// else is a usage error — never boot a second window.
	dir, thread, background := "", "", false
	mode := overlayAttached
	if args := os.Args[1:]; len(args) > 0 {
		switch {
		case args[0] == "tool":
			os.Exit(toolcli.Run(args[1:]))
		case args[0] == "-h" || args[0] == "--help":
			usage()
			os.Exit(0)
		case args[0] == "--version":
			fmt.Println("agenttunnel-desktop", version)
			os.Exit(0)
		case len(args) == 1 && args[0] == "--background":
			background = true
		case len(args) == 1 && args[0] == "--overlay":
			// `atd` starts this when the launcher shortcut is pressed and no
			// desktop shell is attached: show the panel for this press, then
			// quit when it closes. See installOverlay.
			mode = overlaySpawned
		case len(args) == 1 && args[0] == "--launcher":
			// `atd` starts this once it holds the shortcut: the panel stays
			// built and hidden, and each press only shows it. It quits when
			// atd closes its stdin. See installOverlay.
			mode = overlayResident
		case len(args) == 1:
			d, err := launchDirArg(args[0])
			if err != nil {
				fmt.Fprintln(os.Stderr, "agenttunnel-desktop:", err)
				os.Exit(2)
			}
			dir = d
		case args[0] == "--thread" && len(args) == 2 && strings.TrimSpace(args[1]) != "":
			thread = strings.TrimSpace(args[1])
		default:
			usage()
			os.Exit(2)
		}
	}
	// Defence in depth: the agent environment is exported to child agents, so a
	// stray invocation from inside a session must not start the app either.
	if os.Getenv("AT_AGENT_ID") != "" {
		fmt.Fprintln(os.Stderr, "refusing to start the app inside an agent session")
		os.Exit(2)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	daemon.EnrichPATH()

	state := stateDir()
	// Desktop preferences load before any branch, so a paired start honours them
	// too: a branch that returns early must not leave a flag at its default.
	saved := loadPrefs(state)
	keepRunning.Store(saved.KeepRunning)
	islandEnabled.Store(saved.Island)
	// A paired computer is a shell for the daemon it is paired with: it starts
	// none of its own. Launcher panels belong to the local atd that started them.
	if profile, ok := savedRemote(state); ok && mode == overlayAttached {
		if dir != "" {
			fmt.Fprintf(os.Stderr, "agenttunnel-desktop: this app is paired with %s, which cannot open folders on this computer\n", profile.Name)
			os.Exit(2)
		}
		if remoteAppRunning(state) {
			if !background && !focusRemote(state, thread) {
				fmt.Fprintln(os.Stderr, "agenttunnel-desktop: already running, but the remote daemon is not reachable")
			}
			return
		}
		runRemote(state, profile, thread, background)
		return
	}
	// An instance is already running: hand the request to it and stay out of
	// the way — two daemons must never share one state directory. A background
	// start has nothing to hand over; the running app already hosts the launcher.
	// A launcher-only start (--overlay, --launcher) is started by atd, so it
	// always comes up as its own panel.
	if background {
		if appRunning(state) {
			return
		}
	} else if mode == overlayAttached && forwardToRunning(state, dir, thread) {
		return
	}

	// A daemon someone else owns (an `agenttunnel` autostart, or a desktop left in the
	// background) answers discovery. Attach to it: never start a second daemon
	// and never touch its state files.
	if target, ok := findDaemon(state); ok {
		runAttached(state, target, dir, thread, background, mode)
		return
	}
	// A launcher panel belongs to the daemon that started it; booting a daemon
	// of its own would leave a second environment behind once it quits.
	if mode != overlayAttached {
		fmt.Fprintln(os.Stderr, "agenttunnel-desktop: no daemon is running for the launcher")
		os.Exit(1)
	}

	runOwned(ctx, cancel, state, dir, thread, background)
}

// runAttached shows a window against a daemon this process does not own. The
// daemon (and its discovery files) belongs to whoever started it, so this path
// writes nothing and removes nothing on the way out.
func runAttached(state string, target daemonTarget, dir, thread string, background bool, mode overlayMode) {
	conn := shellConn{
		wsURL:        target.wsURL,
		httpURL:      target.httpURL,
		token:        target.token,
		launchDir:    dir,
		launchThread: thread,
		host:         target.host,
		attached:     true,
		saved:        clientprefs.FetchFunc(target.httpURL, target.token),
	}
	// Closing the window ends this shell; the external daemon keeps running.
	remote := &remoteShell{state: state, conn: newConnSource(conn), local: &conn}
	defer func() {
		// Pairing may have moved this app to a link, which holds a lock.
		if remote.conn.get().remote {
			remote.closeLink()
			removeLaunchLock(state)
		}
	}()
	app := newApp(remote, background, mode, nil)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// runOwned starts the embedded daemon and shows a window onto it.
func runOwned(ctx context.Context, cancel context.CancelFunc, state, dir, thread string, background bool) {
	// Take the daemon lock and re-check for a live daemon under it: a service
	// manager may have started atd since main's unlocked check. Attach then.
	lock, target, attach, err := claimStart(ctx, state, startWait)
	if err != nil {
		log.Fatalf("agenttunnel-desktop: wait for the daemon lock in %s: %v", state, err)
	}
	if attach {
		runAttached(state, target, dir, thread, background, overlayAttached)
		return
	}
	defer lock.Release()

	cwd, _ := os.Getwd()
	var appRef atomic.Pointer[application.App]
	var terminating atomic.Bool

	d, err := daemon.New(ctx, daemon.Options{
		StateDir: state,
		Token:    mustToken(),
		Workdir:  cwd,
		Config:   orchestrator.Config{MaxPasses: 3, MaxConcurrency: 4},
		Version:  version,
		// `agenttunnel daemon stop` must take the window down with the daemon.
		OnShutdown: func() {
			cancel()
			if a := appRef.Load(); a != nil {
				a.Quit()
			}
		},
	})
	if err != nil {
		log.Fatalf("agenttunnel-desktop: %v", err)
	}
	defer d.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("agenttunnel-desktop: %v", err)
	}
	// Agents call the tool endpoint at this address.
	d.SetEndpoint("http://" + ln.Addr().String())
	// The daemon serves the web app on its own loopback address too, so the
	// launcher's "open in web app" has somewhere to go. The page hands out the
	// daemon token, so it stays loopback-only.
	d.Server.ServeWebUI(func() string { return "http://" + ln.Addr().String() })

	// Serve before publishing the lock: a second window that reads
	// daemon.json immediately must find a daemon that answers.
	srv := &http.Server{Handler: d.Server.Handler()}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutdownCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = srv.Shutdown(shutdownCtx)
	}()

	wsURL := fmt.Sprintf("ws://%s/ws", ln.Addr().String())
	if err := writeLock(state, launchLock{WsURL: wsURL, Token: d.Token}); err != nil {
		log.Fatalf("agenttunnel-desktop: write launch lock: %v", err)
	}
	defer removeLock(state)
	// Discovery now names this daemon, so a waiter can attach to it; release the
	// start lock before the window blocks. A second Release is a no-op.
	lock.Release()

	conn := shellConn{
		wsURL:        wsURL,
		httpURL:      fmt.Sprintf("http://%s", ln.Addr().String()),
		token:        d.Token,
		launchDir:    dir,
		launchThread: thread,
		host:         ln.Addr().String(),
		saved:        d.Prefs.Snapshot,
	}
	remote := &remoteShell{state: state, conn: newConnSource(conn), local: &conn}
	defer remote.closeLink()
	app := newApp(remote, background, overlayAttached, func(a *application.App) {
		windowClosed.Store(true)
		if keepRunning.Load() {
			// The daemon stays. While the island's pill can bring a window
			// back, the launch lock stays too: a fresh `agenttunnel` forwards
			// to the pill (which recreates this window) instead of attaching
			// as a second app — and a second pill on the same notch. Without
			// the island (other platforms, or turned off), the old behaviour stands: drop
			// the lock so a fresh start attaches and gets a window.
			if !islandLive.Load() {
				// The lock goes, so a fresh launch starts its own link. Close this
				// one too: two links on one token replace each other at the relay.
				_ = os.Remove(lockPath(state))
				remote.closeLink()
			}
			return
		}
		go a.Quit()
	})
	appRef.Store(app)
	// The island's window recreation rewrites the launch lock the close may
	// have dropped, so a fresh `agenttunnel` forwards here again. Only this
	// process owns the lock; an attached app writes nothing.
	relock = func() {
		c := remote.conn.get()
		if err := writeLaunchLock(state, launchLock{WsURL: c.wsURL, Token: c.token}); err != nil {
			log.Printf("agenttunnel-desktop: rewrite launch lock: %v", err)
		}
	}
	// Cmd+Q terminates the app outright; only a bare window close is the
	// "leave it running" case, so remember the difference.
	app.Event.OnApplicationEvent(events.Mac.ApplicationWillTerminate, func(*application.ApplicationEvent) {
		terminating.Store(true)
	})

	// SIGINT/SIGTERM always stop the daemon, including when keep-running left
	// it serving headless after the window closed.
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sig)
		<-sig
		cancel()
		app.Quit()
	}()

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
	// Some platforms end the run loop when the last window closes even with
	// ApplicationShouldTerminateAfterLastWindowClosed off. Honour keep-running
	// there too: the daemon keeps serving until a signal or daemon.shutdown.
	if keepRunning.Load() && windowClosed.Load() && !terminating.Load() {
		<-ctx.Done()
	}
}

// shellConn is the connection handoff the UI receives from the shell. It is
// only shell capability data (where the daemon lives and how it is hosted);
// everything else rides the same daemon WebSocket as any other client.
type shellConn struct {
	wsURL        string
	httpURL      string
	token        string
	launchDir    string
	launchThread string
	host         string
	attached     bool
	// remote marks a daemon on another machine: its paths are not this
	// computer's, so the page must not offer the native folder picker.
	remote bool
	// saved supplies the client preferences a page starts from.
	saved webui.PrefsFunc
}

func (c shellConn) payload() map[string]any {
	return map[string]any{
		"wsUrl": c.wsURL,
		// Empty: the page calls /attachments and /prefs on its own origin, and
		// the window proxies them to the daemon (see clientAssets).
		"httpUrl":      "",
		"token":        c.token,
		"launchDir":    c.launchDir,
		"launchThread": c.launchThread,
		"host":         c.host,
		"attached":     c.attached,
		"remote":       c.remote,
		"keepRunning":  keepRunning.Load(),
		// Only where the island can run; the UI hides its toggle otherwise.
		"island": islandPayload(),
	}
}

// islandPayload is the saved island flag, or nil on platforms without one.
func islandPayload() any {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return islandEnabled.Load()
}

// clientAssets serves the embedded SPA. The index is seeded with the saved
// client preferences before the app's scripts run, so the window opens with
// the theme and layout chosen on any client. The page's HTTP calls to
// /attachments and /prefs are proxied to the daemon. Every other asset is
// served by Wails as before. The connection is read per request, since pairing
// moves open windows to another daemon.
func clientAssets(conn func() shellConn) http.Handler {
	files := application.AssetFileServerFS(assets)
	// `all:frontend/dist` guarantees the directory exists, so fs.Sub cannot fail.
	spa, _ := fs.Sub(assets, "frontend/dist")
	seeded := webui.HandlerFor(spa, func() map[string]string { return conn().saved() })
	daemon := bufferUploads(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := conn()
		daemonProxy(c.httpURL, c.token).ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/attachments", "/prefs":
			daemon.ServeHTTP(w, r)
		case "/", "/index.html":
			seeded.ServeHTTP(w, r)
		default:
			files.ServeHTTP(w, r)
		}
	})
}

// bufferUploads reads a request body the webview streamed without a
// Content-Length. Wails reports such a request as ContentLength 0, and the
// reverse proxy treats 0 as "no body", so an image upload would reach the
// daemon empty. Bodies are capped at one image plus a byte, so an oversized
// upload still fails in the daemon with its normal too-large answer.
func bufferUploads(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody || r.ContentLength > 0 {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, contracts.MaxImageBytes+1))
		if err != nil {
			http.Error(w, "image exceeds the size limit", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		next.ServeHTTP(w, r)
	})
}

// daemonProxy forwards the page's same-origin calls to the daemon and adds its
// bearer. The window's page is not the daemon's origin, so a direct fetch would
// need CORS, which the daemon does not serve; the web surface proxies these
// same routes for the same reason.
func daemonProxy(base, token string) http.Handler {
	target, err := url.Parse(base)
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "daemon address is invalid", http.StatusBadGateway)
		})
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	director := proxy.Director
	proxy.Director = func(r *http.Request) {
		director(r)
		r.Host = target.Host
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The window's asset handler gives an upload body of unknown length
		// ContentLength 0, and ReverseProxy drops any body it sees as 0 bytes.
		// -1 means "unknown" and keeps the body, sent chunked.
		if r.ContentLength == 0 && r.Body != nil && r.Body != http.NoBody {
			r.ContentLength = -1
		}
		proxy.ServeHTTP(w, r)
	})
}

// newMainWindow creates the app's main window with its close policy wired.
// Extracted so a keep-running close can be followed by a real recreation:
// Wails will not revive a destroyed window (Show falls through to Run, which
// no-ops while the old impl pointer is set), so the only path back is a fresh
// window with this same recipe.
func newMainWindow(app *application.App, background bool, onWindowClosing func(*application.App)) *application.WebviewWindow {
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "AgentTunnel",
		Width:            1320,
		Height:           860,
		MinWidth:         960,
		MinHeight:        620,
		BackgroundColour: application.NewRGB(9, 10, 16),
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 44,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		URL:    "/",
		Hidden: background,
	})
	if background {
		win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
			e.Cancel()
			win.Hide()
		})
		return win
	}
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		onWindowClosing(app)
	})
	return win
}

// The app's main window, and how to rebuild it. Everything that focuses the
// main window — the launcher's focus-back, the Dock reopen, the status island
// — goes through showMainWindow, so a window destroyed under keep-running is
// replaced once, in one place, and every holder of the old reference is
// served the new one on its next ask.
var (
	mainWinMu      sync.Mutex
	mainWinRef     *application.WebviewWindow
	mainWinBuilder func() *application.WebviewWindow // nil in launcher shapes
)

// mainWinRecreated records that the original main window is gone and a new
// one was built. The process's one-shot launch arguments (`agenttunnel <dir>`
// and `agenttunnel open <thread>`) belong to the first page only: a recreated
// window must not replay them, and its connection answers are stripped.
var mainWinRecreated atomic.Bool

// showMainWindow brings the main window forward, recreating it first when
// keep-running destroyed the original. pendingThread names a thread the fresh
// page must open: app.open's broadcast died with the old page, so the thread
// rides the new page's connection instead (see openOnConnect). A no-op in
// launcher shapes with no main window.
func showMainWindow(pendingThread string) {
	mainWinMu.Lock()
	defer mainWinMu.Unlock()
	if mainWinBuilder == nil {
		return
	}
	if windowClosed.Load() {
		windowClosed.Store(false)
		if pendingThread != "" {
			openOnConnect.Store(pendingThread)
		}
		// The launch arguments were consumed by the first page; the fresh one
		// starts wherever the user left it, not wherever the process launched.
		mainWinRecreated.Store(true)
		// A keep-running close may have dropped the launch lock; a live window
		// that forwards is better than a second app attaching alongside. No-op
		// where nothing was dropped.
		if relock != nil {
			relock()
		}
		mainWinRef = mainWinBuilder()
	}
	if mainWinRef == nil {
		return
	}
	mainWinRef.Show()
	mainWinRef.Focus()
}

// newApp creates the window and wires the shell's capability events. A nil
// onWindowClosing (attached mode) quits the shell with its window: the hidden
// launcher overlay must not keep it alive. remote holds the connection the
// pages use and moves it when the user pairs.
//
// background is the login-item start (`--background`): the main window starts
// hidden and closing it only hides it, because this process is what answers
// Option+T. Reopening the app or a forwarded open shows the window again; Cmd+Q
// still quits.
//
// mode overlaySpawned is `--overlay`: no main window at all, just the launcher
// panel, shown immediately. The app exists for one summon and quits when the
// panel is dismissed.
//
// mode overlayResident is `--launcher`: the same panel with no main window, but
// built hidden and kept, so each press is only a show. It quits when atd closes
// its stdin.
func newApp(remote *remoteShell, background bool, mode overlayMode, onWindowClosing func(*application.App)) *application.App {
	conn := remote.conn.get()
	app := application.New(application.Options{
		Name:        "AgentTunnel",
		Description: "Multi-agent coding workflow",
		Assets:      application.AssetOptions{Handler: clientAssets(remote.conn.get)},
		Mac: application.MacOptions{
			// An attached shell ends with its window; an owned daemon decides in
			// onWindowClosing. The resident launcher outlives its hidden panel.
			ApplicationShouldTerminateAfterLastWindowClosed: onWindowClosing == nil && !background && mode != overlayResident,
			// The resident launcher is a background helper, like any menu-bar
			// utility: no Dock icon and no Cmd+Tab entry while it waits.
			ActivationPolicy: activationPolicy(mode),
		},
	})

	if mode == overlayAttached {
		// The close policy is resolved once and reused by every recreation.
		closing := onWindowClosing
		if closing == nil {
			closing = func(a *application.App) { go a.Quit() }
		}
		mainWinRef = newMainWindow(app, background, closing)
		mainWinBuilder = func() *application.WebviewWindow { return newMainWindow(app, false, closing) }
	}

	installShellEvents(app, remote.conn, remote.state)
	remote.install(app)
	installExport(app)
	installAttention(app)
	// An owned daemon has no standalone atd to hold the chord, so this process
	// does. An attached app leaves it to the daemon it talks to.
	launcher := installOverlay(app, mode)
	if islandEnabled.Load() {
		installIsland(app, mode)
	}
	if mode == overlaySpawned {
		// The daemon started this process for a press that has already happened:
		// show the panel once the event loop is up, then it dismisses as usual.
		app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
			go launcher.show()
		})
	}
	if mode == overlayResident {
		go quitOnEOF(os.Stdin, app.Quit)
		go listenForPresses(conn, launcher)
		installResidentReopen(app, conn)
	}
	return app
}

// installShellEvents wires the events only the native shell can answer:
// connection info, the native folder picker, external links, and the
// keep-running preference.
func installShellEvents(app *application.App, conn *connSource, state string) {
	// Hand connection info to the UI. The UI asks for it on mount; the startup
	// burst below covers the window before the webview is listening.
	app.Event.On("at:request", func(*application.CustomEvent) {
		payload := conn.get().payload()
		// A recreated window never replays the process's one-shot launch
		// arguments — the first page already consumed them, and a Dock reopen
		// would call thread.open on the launch directory all over again.
		if mainWinRecreated.Load() {
			delete(payload, "launchDir")
			delete(payload, "launchThread")
		}
		// The island's recreated main window picks its thread up here; the
		// swap spends it, so later windows never re-open the same thread.
		if pending, ok := openOnConnect.Swap("").(string); ok && pending != "" {
			payload["launchThread"] = pending
		}
		app.Event.Emit("at:connection", payload)
	})

	// Native folder picker, used when adding a project. The UI asks over an event
	// and receives the chosen path (empty when cancelled).
	app.Event.On("at:pick-folder", func(*application.CustomEvent) {
		go func() {
			path, err := app.Dialog.OpenFile().
				SetTitle("Select a project folder").
				CanChooseFiles(false).
				CanChooseDirectories(true).
				PromptForSingleSelection()
			if err != nil {
				app.Event.Emit("at:folder", map[string]any{"path": "", "error": err.Error()})
				return
			}
			app.Event.Emit("at:folder", map[string]any{"path": path})
		}()
	})
	// Open a link in the user's default browser. Only web links pass, so page
	// content can never launch a local file or another app.
	app.Event.On("at:open-url", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		raw, _ := data["url"].(string)
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return
		}
		_ = app.Browser.OpenURL(u.String())
	})
	// Persist the keep-running preference. The flag lives in the shell, so the
	// decision to outlive the window is made here rather than in the daemon.
	app.Event.On("at:keep-running", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		enabled, _ := data["enabled"].(bool)
		keepRunning.Store(enabled)
		if err := updatePrefs(state, func(p *prefs) { p.KeepRunning = enabled }); err != nil {
			log.Printf("agenttunnel-desktop: save desktop preferences: %v", err)
		}
	})
	// Persist the status island flag. The island is built at launch, so the
	// change takes effect on the next start.
	app.Event.On("at:island-enabled", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		enabled, _ := data["enabled"].(bool)
		islandEnabled.Store(enabled)
		if err := updatePrefs(state, func(p *prefs) { p.Island = enabled }); err != nil {
			log.Printf("agenttunnel-desktop: save desktop preferences: %v", err)
		}
	})

	go func() {
		for i := 0; i < 40; i++ {
			payload := conn.get().payload()
			// See the at:request handler: a recreated window gets neither the
			// spent launch arguments nor (below) an island handoff it must not
			// shadow.
			if mainWinRecreated.Load() {
				delete(payload, "launchDir")
				delete(payload, "launchThread")
			}
			if pending, ok := openOnConnect.Load().(string); ok && pending != "" {
				payload["launchThread"] = pending
			}
			app.Event.Emit("at:connection", payload)
			time.Sleep(250 * time.Millisecond)
		}
	}()
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: agenttunnel-desktop            start the app")
	fmt.Fprintln(os.Stderr, "       agenttunnel-desktop <dir>      open a thread in that project (creates the project if unknown)")
	fmt.Fprintln(os.Stderr, "       agenttunnel-desktop --thread <id>  show an existing thread")
	fmt.Fprintln(os.Stderr, "       agenttunnel-desktop --background   start hidden; the daemon keeps running")
	fmt.Fprintln(os.Stderr, "       agenttunnel-desktop --overlay      show only the launcher, then quit (started by atd)")
	fmt.Fprintln(os.Stderr, "       agenttunnel-desktop --launcher     keep the launcher ready while atd runs (started by atd)")
	fmt.Fprintln(os.Stderr, "       agenttunnel-desktop tool ...   agent-callable tool")
	fmt.Fprintln(os.Stderr, "       agenttunnel-desktop --version  print the release version")
}

func stateDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".agenttunnel"
	}
	return filepath.Join(home, ".agenttunnel")
}

func mustToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		log.Fatalf("agenttunnel-desktop: generate token: %v", err)
	}
	return hex.EncodeToString(b[:])
}
