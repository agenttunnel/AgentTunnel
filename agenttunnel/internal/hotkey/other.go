//go:build !darwin

package hotkey

import "context"

// Supported reports whether a daemon can own the launcher shortcut on this
// platform. The desktop app answers it only while it runs, so an app that
// attaches to this daemon must bind the chord itself.
func Supported() bool { return false }

// run waits for ctx and reports the shortcut as unavailable. The daemon keeps
// serving.
//
// Windows (RegisterHotKey from the logon task) and X11 (XGrabKey) can carry the
// same binding later; each needs a platform message loop this package does not
// own yet. macOS leads because it is where users most often run atd headless.
func run(ctx context.Context) error {
	<-ctx.Done()
	return ErrUnsupported
}
