package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// bound records that this shell took the chord, so a second app.info answer (a
// reconnect) cannot register it twice.
var bound atomic.Bool

// overlayShortcut is the launcher chord. Exactly one process in an environment
// owns it: a standalone `atd` (internal/hotkey), so the shortcut works with the
// app closed; otherwise the desktop app that hosts its own daemon. macOS allows
// several processes to register the same chord and picks the winner, so two
// registrars would make delivery a coin flip — the owner is decided here, not
// raced for.
const overlayShortcut = "OptionOrAlt+T"

// overlayURL is the same embedded SPA as the main window; the query switches
// it to the launcher view.
const overlayURL = "/?overlay=1"

// The launcher is a two-pane client (list + preview), so it wants room: the
// drawer holds a thread's status, progress, plan and team beside the search
// results. It opens wider than a bare search box and can be resized, and the
// page falls back to one column when it is narrowed.
const (
	overlayWidth  = 940
	overlayHeight = 600
)

// overlayMode says how the launcher was started.
//
//   - overlayAttached: a normal app. It may have a main window, and the shell
//     registers the shortcut only if the daemon could not.
//   - overlaySpawned: `agenttunnel-desktop --overlay`, started by an older atd
//     for one press. There is no main window; the panel is shown at once and
//     the app quits when it closes.
//   - overlayResident: `agenttunnel-desktop --launcher`, started by atd once it
//     holds the shortcut. There is no main window; the panel starts hidden,
//     each press only shows it, and the app quits when atd closes its stdin.
type overlayMode int

const (
	overlayAttached overlayMode = iota
	overlaySpawned
	overlayResident
)

// activationPolicy keeps the resident launcher out of the Dock and Cmd+Tab.
func activationPolicy(mode overlayMode) application.ActivationPolicy {
	if mode == overlayResident {
		return application.ActivationPolicyAccessory
	}
	return application.ActivationPolicyRegular
}

// listenForPresses is the resident launcher's own connection to atd. It says
// hello as the launcher, so the daemon routes every press here, and shows the
// panel from Go: WebKit suspends the page of a window that is not on screen,
// so the page could not pass a press on. Showing the panel wakes the page,
// which refreshes on at:overlay-shown. The connection ends only with atd, and
// so does this process (quitOnEOF).
func listenForPresses(conn shellConn, o *overlay) {
	ctx := context.Background()
	ws, _, err := websocket.Dial(ctx, conn.wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + conn.token}},
	})
	if err != nil {
		log.Printf("agenttunnel-desktop: launcher: %v", err)
		return
	}
	defer ws.CloseNow()
	hello := []byte(`{"id":"hello","method":"client.hello","params":{"launcher":true}}`)
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		log.Printf("agenttunnel-desktop: launcher hello: %v", err)
		return
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var frame struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(data, &frame) == nil && frame.Method == "app.launcher" {
			o.toggle()
		}
	}
}

// quitOnEOF calls quit once r ends. The resident launcher reads the stdin pipe
// atd holds and never writes, so EOF means its daemon is gone.
func quitOnEOF(r io.Reader, quit func()) {
	_, _ = io.Copy(io.Discard, r)
	quit()
}

// mainWindowGate tracks the main-window process the resident launcher started,
// so repeated reopens start one window, not one per click.
type mainWindowGate struct {
	mu  sync.Mutex
	cmd *exec.Cmd
}

// open starts a main-window process through spawn unless one it started is
// still running. The process ends when its window closes (an attached shell
// quits with its window), which clears the gate.
func (g *mainWindowGate) open(spawn func() (*exec.Cmd, error)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cmd != nil {
		return
	}
	cmd, err := spawn()
	if err != nil {
		log.Printf("agenttunnel-desktop: launcher: open the app: %v", err)
		return
	}
	g.cmd = cmd
	go func() {
		_ = cmd.Wait()
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.cmd == cmd {
			g.cmd = nil
		}
	}()
}

// desktopWindow is the resident launcher's gate on the main window.
var desktopWindow mainWindowGate

// spawnDesktop starts this binary with no arguments: an attached app with a
// main window, which finds the daemon atd runs and attaches to it.
func spawnDesktop() (*exec.Cmd, error) {
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin)
	return cmd, cmd.Start()
}

// focusDaemon asks the daemon to focus its open windows. Every desktop shell
// answers app.open, and a main window shows and raises itself.
func focusDaemon(conn shellConn) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, conn.wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + conn.token}},
	})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	_, _ = rpcCall(ctx, ws, "app.open", map[string]string{})
}

// installResidentReopen answers a reopen (Dock, Finder, Spotlight) that reaches
// the resident launcher. It has no main window, so Wails' default would show
// its hidden launcher panel instead of the app. The reopen focuses any open
// window and starts the app when none is open.
func installResidentReopen(app *application.App, conn shellConn) {
	app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
		e.Cancel()
		go focusDaemon(conn)
		desktopWindow.open(spawnDesktop)
	})
}

// overlay is the launcher panel and its wiring.
type overlay struct {
	win    *application.WebviewWindow
	mode   overlayMode
	app    *application.App
	shown  func()
	hidden func()
	// lastWindow says dismissing this panel ends the process: a one-press
	// spawned panel has nothing left to do. The resident launcher hides and waits.
	lastWindow bool
}

// installOverlay adds the launcher panel and routes the launcher signal to it.
//
// A press arrives one of two ways. `at:overlay` fires from a shortcut this
// shell bound; `app.launcher` is the daemon's push when atd holds the key and
// this shell is the attached client. Both end in the same toggle, so a user
// pressing Option+T never has to know who owns the combination.
//
// Events: the shell emits at:overlay-shown each time it appears (the UI resets
// and refreshes then); the UI emits at:overlay-hide to dismiss it, with
// {focusMain: true} when the main window should come forward (the UI has already
// asked the daemon to open a thread there via app.open). The main window is
// reached through showMainWindow, so a window keep-running destroyed is
// recreated rather than silently missing.
func installOverlay(app *application.App, mode overlayMode) *overlay {
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:            "overlay",
		Title:           "AgentTunnel",
		Width:           overlayWidth,
		Height:          overlayHeight,
		MinWidth:        560,
		MinHeight:       320,
		Frameless:       true,
		AlwaysOnTop:     true,
		Hidden:          true,
		HideOnFocusLost: true,
		InitialPosition: application.WindowCentered,
		// The page draws its own rounded panel; the window around it is clear.
		BackgroundType: application.BackgroundTypeTransparent,
		URL:            overlayURL,
		Mac: application.MacWindow{
			Backdrop:    application.MacBackdropTransparent,
			WindowClass: application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{
				FloatingPanel: true,
				NonActivating: true,
			},
			// Show over whatever space (including a full-screen app) is active.
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary,
		},
		Windows: application.WindowsWindow{HiddenOnTaskbar: true},
	})

	o := &overlay{win: win, mode: mode, app: app, lastWindow: mode == overlaySpawned}
	o.shown = func() {
		win.Center()
		win.Show()
		win.Focus()
		app.Event.Emit("at:overlay-shown", nil)
	}
	o.hidden = func() {
		win.Hide()
		// A panel that is the only window ends the process: a spawned one exists
		// for this summon, and an attached one has nothing left to reopen.
		if o.lastWindow {
			go app.Quit()
		}
	}

	// Closing the panel (Cmd+W) only dismisses it: the shortcut must keep working.
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		o.hide()
	})

	// The daemon owns the chord; a connected shell answers its push.
	app.Event.On("app.launcher", func(*application.CustomEvent) {
		o.toggle()
	})

	// Owner rule: exactly one process holds the chord. A standalone atd holds it
	// when it can (so the shortcut works with the app closed); otherwise this
	// shell binds it. The page learns which from app.info and asks over
	// at:launcher-bind, so there is one decision point instead of two guesses.
	// A spawned panel is about to quit and never takes it.
	app.Event.On("at:launcher-bind", func(*application.CustomEvent) {
		if mode != overlayAttached || bound.Load() {
			return
		}
		// A paired computer shares its state directory with any daemon on this
		// machine. A local daemon that answers holds the chord itself, so this
		// shell must not bind it a second time.
		if _, paired := savedRemote(stateDir()); paired {
			if _, local := findDaemon(stateDir()); local {
				return
			}
		}
		bound.Store(true)
		if err := app.GlobalShortcut.Register(overlayShortcut, func() {
			app.Event.Emit("at:overlay", nil)
		}); err != nil {
			// Another application may own the shortcut already; the rest of the
			// app still works.
			log.Printf("agenttunnel-desktop: overlay shortcut: %v", err)
		}
	})
	app.Event.On("at:overlay", func(*application.CustomEvent) {
		o.toggle()
	})

	// Reopening the app (Dock click, opening it from Finder or Spotlight while it
	// runs hidden) brings back the main window. Wails' default would show every
	// hidden window, the launcher included, so this hook replaces it. Without a
	// main window (a spawned panel) there is nothing to reopen.
	if mode == overlayAttached {
		app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
			e.Cancel()
			// showMainWindow recreates the window under keep-running, where a
			// plain Show on the destroyed original would do nothing.
			showMainWindow("")
		})
	}

	app.Event.On("at:overlay-hide", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		focusMain, _ := data["focusMain"].(bool)
		threadID, _ := data["threadId"].(string)
		win.Hide()
		if o.lastWindow {
			go app.Quit()
			return
		}
		// Show also reopens a main window closed under keep-running; the
		// thread rides the handoff when there is one, so a recreation keeps
		// the launcher's choice.
		if focusMain {
			showMainWindow(threadID)
		}
	})
	return o
}

// toggle shows the panel, or dismisses it when it is already up and focused.
func (o *overlay) toggle() {
	if o.win.IsVisible() && o.win.IsFocused() {
		o.hide()
		return
	}
	o.show()
}

func (o *overlay) show() { o.shown() }

func (o *overlay) hide() { o.hidden() }
