package main

import (
	"io"
	"os/exec"
	"runtime"
	"testing"
)

// TestResidentLauncherQuitsWithItsDaemon: the resident launcher reads the stdin
// pipe atd holds and quits once it closes, so it never outlives its daemon.
func TestResidentLauncherQuitsWithItsDaemon(t *testing.T) {
	r, w := io.Pipe()
	quit := make(chan struct{})
	go quitOnEOF(r, func() { close(quit) })
	select {
	case <-quit:
		t.Fatal("the launcher quit while its daemon still held the pipe")
	default:
	}
	_ = w.Close()
	<-quit
}

// TestReopenStartsOneMainWindow: a reopen that reaches the resident launcher
// starts the app once. Repeated reopens while that window is open do not start
// another one. The fake process stays up until its stdin closes.
func TestReopenStartsOneMainWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses cat as a stand-in process")
	}
	var g mainWindowGate
	starts := 0
	var stdin io.WriteCloser
	spawn := func() (*exec.Cmd, error) {
		starts++
		cmd := exec.Command("cat")
		w, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdin = w
		return cmd, cmd.Start()
	}
	g.open(spawn)
	g.open(spawn)
	if starts != 1 {
		t.Fatalf("started %d main windows while one was open, want 1", starts)
	}
	_ = stdin.Close()
}
