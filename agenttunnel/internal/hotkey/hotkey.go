// Package hotkey owns the system-wide launcher shortcut for a process without
// a UI: the resident atd daemon binds Option+T so the quick launcher works even
// when the desktop app is not running. On a press the daemon asks an attached
// desktop shell to show its panel, or starts the app for that one press.
//
// Run drives the platform event loop and must be called from the main goroutine
// after runtime.LockOSThread: macOS dispatches hot keys through the application
// event target, which only fires on the main run loop. Platforms without a
// binding return ErrUnsupported and the caller keeps serving.
package hotkey

import (
	"context"
	"errors"
	"sync"
)

// ErrUnsupported reports that this platform has no daemon-side launcher
// shortcut; the desktop app keeps its own binding while it runs.
var ErrUnsupported = errors.New("hotkey: no system-wide launcher shortcut on this platform")

// ErrTaken reports that another application already owns the combination.
var ErrTaken = errors.New("hotkey: the shortcut is already taken by another application")

var (
	pressMu sync.Mutex
	press   func()

	bindMu  sync.Mutex
	boundFn func()
)

// Run binds the launcher shortcut and hands every press to fn until ctx ends,
// then unbinds and returns. onBound runs once the binding is live, so the
// daemon can tell clients it owns the chord. See the package comment for the
// threading contract.
func Run(ctx context.Context, fn func(), onBound func()) error {
	pressMu.Lock()
	press = fn
	pressMu.Unlock()
	bindMu.Lock()
	boundFn = onBound
	bindMu.Unlock()
	return run(ctx)
}

// announce reports a successful binding to the installed onBound hook. The
// platform file calls it once the shortcut is live.
func announce() {
	bindMu.Lock()
	fn := boundFn
	bindMu.Unlock()
	if fn != nil {
		fn()
	}
}

// fire delivers one press to the installed handler. The native callback can
// arrive on any thread.
func fire() {
	pressMu.Lock()
	fn := press
	pressMu.Unlock()
	if fn != nil {
		fn()
	}
}
