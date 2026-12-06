//go:build darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestShortcutBindsOnMainThread runs the real daemon and reads its launcher
// shortcut log line. The binding must happen on the process's main OS thread
// and the run loop must have real sources: the shipped bug registered the hot
// key on a worker thread, where the chord registered fine, never fired, and
// spun a core. Both symptoms were silent — only the log told them apart.
func TestShortcutBindsOnMainThread(t *testing.T) {
	// A daemon started inside an agent session refuses to run. That guard is the
	// point of the check, so this test drops the marker for its own child.
	t.Setenv("AT_AGENT_ID", "")

	dir := t.TempDir()
	bin := filepath.Join(dir, "atd")
	build := exec.Command("go", "build", "-o", bin, "github.com/agenttunnel/agenttunnel-go/cmd/atd")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build atd: %v\n%s", err, out)
	}

	logPath := filepath.Join(dir, "atd.log")
	cmd := exec.Command(bin, "--port", "0", "--home-dir", filepath.Join(dir, "state"), "--log-file", logPath)
	cmd.Env = append(os.Environ(), "AT_AGENT_ID=", "AT_AUTOSTART=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start atd: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _, _ = cmd.Process.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
	})

	// Wait for the binding line, then a grace period for the first pump: the
	// "no sources" line only appears once a pump has returned.
	var log string
	waitFor := func(want string, within time.Duration) bool {
		for deadline := time.Now().Add(within); time.Now().Before(deadline); {
			data, _ := os.ReadFile(logPath)
			log = string(data)
			if strings.Contains(log, want) {
				return true
			}
			time.Sleep(25 * time.Millisecond)
		}
		return false
	}
	if !waitFor("launcher shortcut bound", 15*time.Second) {
		t.Fatalf("the shortcut never bound:\n%s", log)
	}
	// A broken loop reports within the first 250ms slice; give it room.
	time.Sleep(500 * time.Millisecond)
	if data, err := os.ReadFile(logPath); err == nil {
		log = string(data)
	}

	if strings.Contains(log, "main thread=false") {
		t.Fatalf("the shortcut bound off the main OS thread, so Option+T cannot fire:\n%s", log)
	}
	if strings.Contains(log, "run loop has no sources") {
		t.Fatalf("the run loop returned at once, so Option+T cannot fire:\n%s", log)
	}
	if !strings.Contains(log, "main thread=true") {
		t.Fatalf("the binding line did not confirm the main thread:\n%s", log)
	}
}
