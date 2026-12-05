//go:build windows

package main

import "os/exec"

// detachPlatform is a no-op on Windows: the spawned app is its own GUI process
// and is not tied to this daemon's console.
func detachPlatform(cmd *exec.Cmd) {}
