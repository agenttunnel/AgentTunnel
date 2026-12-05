package main

import (
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// overlayShortcut summons the quick launcher from any app: Option+T on macOS,
// Alt+T elsewhere.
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

// installOverlay adds the launcher: a floating window, hidden until the global
// shortcut toggles it. It is another daemon client like the main window, so it
// works the same against an embedded or an attached daemon.
//
// On macOS it is a non-activating panel, so summoning it over another app does
// not pull the main window forward. It hides when it loses focus.
//
// Events: the shell emits at:overlay-shown each time it appears (the UI resets
// and refreshes then); the UI emits at:overlay-hide to dismiss it, with
// {focusMain: true} when the main window should come forward (the UI has
// already asked the daemon to open a thread there via app.open).
func installOverlay(app *application.App, main *application.WebviewWindow) {
	overlay := app.Window.NewWithOptions(application.WebviewWindowOptions{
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
	// Closing the panel (Cmd+W) only hides it: the shortcut must keep working.
	overlay.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		overlay.Hide()
	})

	show := func() {
		overlay.Center()
		overlay.Show()
		overlay.Focus()
		app.Event.Emit("at:overlay-shown", nil)
	}
	toggle := func() {
		if overlay.IsVisible() && overlay.IsFocused() {
			overlay.Hide()
			return
		}
		show()
	}
	// Another app may own the shortcut already; the rest of the app still works.
	if err := app.GlobalShortcut.Register(overlayShortcut, toggle); err != nil {
		log.Printf("agenttunnel-desktop: overlay shortcut: %v", err)
	}

	// Reopening the app (Dock click, opening it from Finder or Spotlight while
	// it runs hidden) brings back the main window. Wails' default would show
	// every hidden window, the launcher included, so this hook replaces it.
	app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
		e.Cancel()
		main.Show()
		main.Focus()
	})

	app.Event.On("at:overlay-hide", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		focusMain, _ := data["focusMain"].(bool)
		overlay.Hide()
		if focusMain {
			// Show also reopens a main window closed under keep-running.
			main.Show()
			main.Focus()
		}
	})
}
