//go:build darwin

package hotkey

// #include "hotkey_darwin.h"
import "C"

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"time"
)

// retryEvery bounds how long a combination owned by another process is left
// unclaimed before the daemon retries: the desktop app may quit, and the
// shortcut must come back when it does.
const retryEvery = 2 * time.Second

// Supported reports whether a daemon can own the launcher shortcut here.
func Supported() bool { return true }

// run binds Option+T and pumps the main run loop until ctx ends.
//
// RunApplicationEventLoop is 32-bit only, so the loop is a timed
// CFRunLoopRunInMode: hot key events dispatch during the slice, and control
// returns to Go between slices.
func run(ctx context.Context) error {
	// Carbon dispatches on the main run loop; pin this goroutine to its thread.
	runtime.LockOSThread()
	// A CLI process registers a hot key successfully but never receives a
	// press: Carbon delivers through the application's window server
	// connection, which only a process transformed into an accessory app has.
	C.hotkey_adopt_gui()

	var ref C.EventHotKeyRef
	for bound := false; !bound; {
		status := int(C.hotkey_register_option_t(&ref))
		switch status {
		case 0:
			bound = true
		case -9878: // eventHotKeyExistsErr: the desktop app still owns it
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(retryEvery):
			}
		default:
			return fmt.Errorf("register Option+T: OSStatus %d", status)
		}
	}
	defer C.hotkey_unregister(ref)
	// Binding is what makes the launcher work with the app closed, so say so and
	// tell the daemon: clients use it to know they must not bind the chord too.
	log.Printf("atd: launcher shortcut bound (Option+T)")
	announce()

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		// A short slice keeps shutdown prompt without spinning a whole core.
		C.hotkey_pump(0.25)
	}
}
