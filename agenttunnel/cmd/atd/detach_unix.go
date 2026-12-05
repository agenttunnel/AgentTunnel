//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detach puts the spawned app in its own process group, so a signal to this
// daemon's shell (a Ctrl+C in the terminal that started atd) does not reach it.
func detachPlatform(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
