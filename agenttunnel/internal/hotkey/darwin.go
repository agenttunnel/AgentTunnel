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
	busy := 0
	for bound := false; !bound; {
		status := int(C.hotkey_register_option_t(&ref))
		switch status {
		case 0:
			bound = true
		case -9878: // eventHotKeyExistsErr: the desktop app still owns it
			// One line when it starts and one when it clears: this retries for
			// as long as the app runs, so per-attempt logging would flood.
			busy++
			if busy == 1 {
				log.Printf("atd: launcher shortcut held by another process, retrying every %s", retryEvery)
			}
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
	// The thread is the part that used to fail silently: only the main OS
	// thread's run loop receives Carbon events, so a binding made elsewhere
	// registers fine and then never sees a press.
	onMain := C.hotkey_is_main_thread() != 0
	log.Printf("atd: launcher shortcut bound (Option+T) after %d retries, main thread=%v", busy, onMain)
	announce()

	var pumps int
	reported := false
	for {
		select {
		case <-ctx.Done():
			log.Printf("atd: launcher shortcut loop exiting after %d pumps", pumps)
			return nil
		default:
		}
		// A short slice keeps shutdown prompt without spinning a whole core.
		var loopResult C.int
		C.hotkey_pump(0.25, &loopResult)
		pumps++
		// kCFRunLoopRunFinished: the loop had no sources and returned at once.
		// With a hot key bound that means presses cannot arrive, so say it once
		// (the log stays honest about the spin instead of hiding it).
		if int(loopResult) == 1 && !reported {
			reported = true
			log.Printf("atd: launcher shortcut run loop has no sources: Option+T will not fire (main thread=%v)", onMain)
		}
	}
}
