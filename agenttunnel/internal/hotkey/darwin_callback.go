//go:build darwin

package hotkey

// The Carbon callback below is exported to C, so this file's preamble may hold
// declarations only. The binding and the run loop live in darwin.go and
// hotkey_darwin.c.

// extern void goHotkeyPressed(void);
import "C"

//export goHotkeyPressed
func goHotkeyPressed() { fire() }
