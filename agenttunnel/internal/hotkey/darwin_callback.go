//go:build darwin

package hotkey

// The Carbon callback below is exported to C, so this file's preamble may hold
// declarations only. The binding and the run loop live in darwin.go and
// hotkey_darwin.c.

// extern void goHotkeyPressed(void);
import "C"

import "log"

//export goHotkeyPressed
func goHotkeyPressed() {
	// Distinguishes "the chord fired but nothing opened" from "the chord never
	// reached the daemon" in the log.
	log.Printf("atd: launcher shortcut pressed")
	fire()
}
