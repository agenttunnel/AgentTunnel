package main

import (
	"log"
	"sync/atomic"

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
//   - overlaySpawned: `agenttunnel-desktop --overlay`, started by atd for one
//     press. There is no main window; the panel is shown at once and the app
//     quits when it closes.
type overlayMode int

const (
	overlayAttached overlayMode = iota
	overlaySpawned
)

// overlay is the launcher panel and its wiring.
type overlay struct {
	win    *application.WebviewWindow
	mode   overlayMode
	app    *application.App
	shown  func()
	hidden func()
	// lastWindow says this panel is the process's only window: dismissing it
	// must end the process, or an attached shell would linger with no window and
	// no way to reopen one (a host-mode app can reopen the main window).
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
// asked the daemon to open a thread there via app.open).
func installOverlay(app *application.App, main *application.WebviewWindow, mode overlayMode) *overlay {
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

	o := &overlay{win: win, mode: mode, app: app, lastWindow: main == nil}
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
	if main != nil {
		app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
			e.Cancel()
			main.Show()
			main.Focus()
		})
	}

	app.Event.On("at:overlay-hide", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		focusMain, _ := data["focusMain"].(bool)
		win.Hide()
		if o.lastWindow {
			go app.Quit()
			return
		}
		if focusMain && main != nil {
			// Show also reopens a main window closed under keep-running.
			main.Show()
			main.Focus()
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
