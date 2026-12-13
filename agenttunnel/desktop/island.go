package main

import (
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// The status island: a notch-hugging pill (Wails' own notch window, so the
// camera housing owns the geometry) and the drop-down list panel it opens.
//
// v1 runs only on macOS (the notch window is a darwin feature) and only in an
// attached desktop app — a spawned or resident launcher has no main window to
// open a thread in, so its pill would lead nowhere.

// islandPillURL is the same embedded SPA as the main window; the query names
// the view. The pill's window hugs the notch; the list drops under it.
const (
	islandPillURL = "/?island=1"
	islandListURL = "/?island=1&list=1"
)

// The pill must straddle the camera housing: the notch window's usable area
// spans the screen's full top, centre included, and the housing (~200pt wide,
// ~32pt deep on notched displays) masks the centre — Wails' own geometry
// note. The page therefore reserves a central strip (see island.css) and puts
// the dot and count on one wing, the label on the other, so the content sits
// beside the cutout like the native camera-housing UIs do.
//
// Height is one menu-bar line: the native frame is a solid black shape around
// the usable area (30pt each side, 12pt below — see notch_window.go), so every
// point of Height also dips into the screen below the menu bar, and a smaller
// window shrinks the area over which the notch window takes key focus on
// hover (unconditional in Wails' notch window).
const (
	islandPillWidth  = 460
	islandPillHeight = 28
)

// pillFrameHeight is the notch window's total frame: the usable height plus
// Wails' 12pt bottom inset. The list must clear it to sit under the pill
// instead of behind it.
const pillFrameHeight = islandPillHeight + 12

// The list window is one column of thread rows plus in-place question cards.
const (
	islandListWidth  = 480
	islandListHeight = 560
)

// islandDropY hangs the list just below the pill's frame.
const islandDropY = pillFrameHeight + 4

// hoverLeaveDelay is how long a hover-opened panel waits after the pointer
// leaves before it closes, so a pointer crossing the gap between pill and
// panel does not flicker the list.
const hoverLeaveDelay = 250 * time.Millisecond

// hoverBlurWindow is how close a blur-hide must be to the interaction that
// caused it. The native mouseEntered takes key focus — dismissing the list —
// the instant the pointer crosses the pill, while the page's at:island-hover
// event arrives only after a round trip through JavaScript, so the blur stamp
// is always a few milliseconds EARLIER and an ordering test between the two
// can never work. Causation — did a blur land within this window of the hover
// event — is the test instead. The same window judges a toggle event: a click
// on the pill takes key from the list the same way, and its blur-hide is
// stamped just before the click event makes it to Go. 50ms is far beyond
// either round trip yet no human moves between targets that fast.
const hoverBlurWindow = 50 * time.Millisecond

// island is the notch pill and its list panel.
type island struct {
	app  *application.App
	pill *application.NotchWindow
	list *application.WebviewWindow

	mu       sync.Mutex
	blurHide time.Time // when focus loss last hid the panel
	// hoverOpened records that the panel is up because the pointer rested on
	// the pill, not because it was clicked. Only such a panel closes when the
	// pointer leaves both the pill and the panel.
	hoverOpened bool
	// listHover records that the pointer is over the panel itself.
	listHover bool
	// leaveTimer is the pending hover-open dismissal, cancelled when the
	// pointer comes back to the pill or the panel.
	leaveTimer *time.Timer
	// pressSawOpen records, from the pill press itself, that the list was
	// open when the mouse-down began — its own key-steal hides the list a
	// mouse-up later, and that toggle must read as the close it is and not
	// reopen what it just dismissed.
	pressSawOpen bool
}

// installIsland adds the status island: the notch pill, shown at once, and the
// hidden list panel it toggles.
//
// Events: the pill's page emits at:island-hover when the pointer enters it and
// at:island-toggle when it is clicked; the list's page emits at:island-hide
// to dismiss itself (Escape, or after app.open, with {focusMain: true} when
// the main window should come forward). The shell emits at:island-shown each
// time the panel appears, and the page refreshes then, like the launcher.
func installIsland(app *application.App, mode overlayMode) {
	if runtime.GOOS != "darwin" || mode != overlayAttached {
		return
	}

	// The pill: usable webview area Wails wraps in the native black housing
	// shape. All geometry, panel recipe and window level are Wails' own (see
	// NewNotchWindow); nothing here may fight them. The window stays up even
	// when quiet: WebKit suspends the page of a hidden window (see overlay.go),
	// so a hidden pill could not wake itself when something needs you. Idle
	// content goes quiet instead.
	pill := app.Window.NewNotchWindow(application.NotchWindowOptions{
		Width:    islandPillWidth,
		Height:   islandPillHeight,
		Animated: true,
		WindowOptions: application.WebviewWindowOptions{
			Name: "island",
			URL:  islandPillURL,
		},
	})

	// The list panel: the launcher's recipe — a transparent frameless panel
	// that floats over every space and never activates the app — just
	// narrower and hung under the notch instead of centered.
	list := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:           "island-list",
		Title:          "AgentTunnel",
		Width:          islandListWidth,
		Height:         islandListHeight,
		Frameless:      true,
		AlwaysOnTop:    true,
		Hidden:         true,
		DisableResize:  true,
		BackgroundType: application.BackgroundTypeTransparent,
		URL:            islandListURL,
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

	i := &island{app: app, pill: pill, list: list}
	// The pill is up: runOwned keeps the launch lock through a keep-running
	// close on this say-so, because this process can always show a window
	// again (see at:island-open-main below).
	islandLive.Store(true)

	// Closing the panel (Cmd+W) only dismisses it: the pill must keep working.
	list.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		i.hide()
	})

	// Losing key focus dismisses the panel and stamps the time. (HideOnFocus
	// Lost cannot be told apart from a user hide, so focus loss is handled
	// here instead.)
	list.RegisterHook(events.Mac.WindowDidResignKey, func(*application.WindowEvent) {
		i.mu.Lock()
		i.blurHide = time.Now()
		i.mu.Unlock()
		i.list.Hide()
	})

	// The pill's hover action: resting on the pill drops the panel down
	// without taking key focus, so the pointer can move onto it. Leaving the
	// pill (and then the panel) closes it again. A click on the pill toggles
	// it as usual.
	app.Event.On("at:island-hover", func(*application.CustomEvent) {
		i.mu.Lock()
		i.cancelLeaveLocked()
		open := i.list.IsVisible()
		if !open {
			i.hoverOpened = true
		}
		i.mu.Unlock()
		if !open {
			i.showQuiet()
		}
	})
	app.Event.On("at:island-leave", func(*application.CustomEvent) {
		i.mu.Lock()
		i.scheduleLeaveLocked()
		i.mu.Unlock()
	})
	// The panel's own pointer tells: a hover-opened panel stays while the
	// pointer is over it, and closes once the pointer has left both.
	app.Event.On("at:island-list-enter", func(*application.CustomEvent) {
		i.mu.Lock()
		i.listHover = true
		i.cancelLeaveLocked()
		i.mu.Unlock()
	})
	app.Event.On("at:island-list-leave", func(*application.CustomEvent) {
		i.mu.Lock()
		i.listHover = false
		i.scheduleLeaveLocked()
		i.mu.Unlock()
	})

	// The pill's press tell. A click opens or closes by toggle below, but the
	// mouse-DOWN half carries the information the toggle needs: whether the
	// list was open when the press started, before this press's own key-steal
	// blurred and hid it. The fresh-blur arm covers the race where the native
	// hide beats the event here — a blur that close to the press is the same
	// gesture, not history. Every click is preceded by its own press, so the
	// record is always current when the toggle reads it.
	app.Event.On("at:island-press", func(*application.CustomEvent) {
		i.mu.Lock()
		i.pressSawOpen = i.list.IsVisible() || time.Since(i.blurHide) < hoverBlurWindow
		i.mu.Unlock()
	})

	// A forwarded open while the main window is away. The launch lock points
	// here as long as the pill lives, so `agenttunnel <dir>` sent app.open to
	// the daemon, the daemon notified every client, and this page is the one
	// that can answer: recreate (or just raise) the main window with it.
	app.Event.On("at:island-open-main", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		threadID, _ := data["threadId"].(string)
		showMainWindow(threadID)
	})

	app.Event.On("at:island-toggle", func(*application.CustomEvent) {
		i.toggle()
	})
	app.Event.On("at:island-hide", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		focusMain, _ := data["focusMain"].(bool)
		threadID, _ := data["threadId"].(string)
		i.hide()
		if focusMain {
			// Recreates the main window under keep-running and hands the
			// clicked thread to the fresh page; a no-op in launcher shapes.
			showMainWindow(threadID)
		}
		if threadID != "" {
			// Opening a thread acks its waiting decisions (thread.markSeen is
			// in the same click), but the turn-based stamp may emit no engine
			// event — no thread.changed, no coalesced refetch. Nudge the pill
			// page: the badge should fall off now, not at the next 20s poll.
			app.Event.Emit("at:island-changed", nil)
		}
	})
}

// toggle shows the list under the pill, or dismisses it when it is up. The
// window's own visibility is the truth: focus loss hides it without asking
// this side, so no shadow state can go stale.
func (i *island) toggle() {
	if i.list.IsVisible() {
		i.hide()
		return
	}
	i.mu.Lock()
	// The press's mouse-down took key focus from the list and dismissed it
	// (the press handler recorded the list standing open where the pointer
	// went down). That dismissal is this click's first half, so the click
	// must not reopen what it just closed.
	suppress := i.pressSawOpen
	i.pressSawOpen = false
	i.mu.Unlock()
	if suppress {
		return
	}
	i.show()
}

// cancelLeaveLocked drops a pending hover-open dismissal. i.mu must be held.
func (i *island) cancelLeaveLocked() {
	if i.leaveTimer != nil {
		i.leaveTimer.Stop()
		i.leaveTimer = nil
	}
}

// scheduleLeaveLocked closes a hover-opened panel after hoverLeaveDelay,
// unless the pointer has come back by then. i.mu must be held.
func (i *island) scheduleLeaveLocked() {
	if !i.hoverOpened {
		return
	}
	i.cancelLeaveLocked()
	i.leaveTimer = time.AfterFunc(hoverLeaveDelay, func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		i.leaveTimer = nil
		if i.hoverOpened && !i.listHover {
			i.hoverOpened = false
			i.list.Hide()
		}
	})
}

// showQuiet reveals the panel for a hover without taking key focus: the
// pointer stays on the pill, and the page is told the panel is up.
func (i *island) showQuiet() {
	i.place()
	i.list.Show()
	i.app.Event.Emit("at:island-shown", nil)
}

// place hangs the panel under the notch pill, centered on the same display.
func (i *island) place() {
	if s := i.primaryScreen(); s != nil {
		i.list.SetPosition(s.X+s.Size.Width/2-islandListWidth/2, s.Y+islandDropY)
	}
}

// show reveals the list panel under the notch pill and tells its page.
func (i *island) show() {
	// The notch window targets the primary display; the list hangs below the
	// same display's pill, centered under it and clear of its frame.
	i.mu.Lock()
	i.hoverOpened = false
	i.cancelLeaveLocked()
	i.mu.Unlock()
	i.place()
	i.list.Show()
	// The panel is non-activating, so showing only orders it front; taking
	// key focus is what makes Escape work and focus loss dismiss.
	i.list.Focus()
	i.app.Event.Emit("at:island-shown", nil)
}

// hide dismisses the list panel; the pill stays.
func (i *island) hide() {
	i.mu.Lock()
	i.hoverOpened = false
	i.cancelLeaveLocked()
	i.mu.Unlock()
	i.list.Hide()
}

// primaryScreen is the display the notch pill lives on. A nil means placement
// falls back to wherever the window manager puts the panel.
func (i *island) primaryScreen() *application.Screen {
	for _, s := range i.app.Screen.GetAll() {
		if s.IsPrimary {
			return s
		}
	}
	return nil
}
