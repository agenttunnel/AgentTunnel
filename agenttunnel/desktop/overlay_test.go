package main

import (
	"io"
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
