//go:build darwin

package hotkey

// #cgo LDFLAGS: -framework Carbon -framework CoreGraphics
// #include "hotkey_darwin.h"
import "C"
