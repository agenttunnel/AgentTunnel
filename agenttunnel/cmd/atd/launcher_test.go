package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/transport"
)

// TestDesktopBinaryPrefersEnv: AT_DESKTOP is the explicit pointer, used by the
// release install (a symlink into the .app bundle) and by tests.
func TestDesktopBinaryPrefersEnv(t *testing.T) {
	want := filepath.Join(t.TempDir(), "agenttunnel-desktop")
	if err := os.WriteFile(want, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AT_DESKTOP", want)
	got, err := desktopBinary()
	if err != nil {
		t.Fatalf("desktopBinary: %v", err)
	}
	if got != want {
		t.Fatalf("desktopBinary = %q, want %q", got, want)
	}
}

// TestDesktopBinaryMissing reports an error instead of starting something
// else, so a press with no app installed is a no-op.
func TestDesktopBinaryMissing(t *testing.T) {
	t.Setenv("AT_DESKTOP", filepath.Join(t.TempDir(), "does-not-exist"))
	// PATH is emptied so the fallback lookup cannot find a real install.
	t.Setenv("PATH", t.TempDir())
	if _, err := desktopBinary(); err == nil {
		t.Fatal("desktopBinary reported an app that does not exist")
	}
}

// TestStartDesktopOverlaySpawnsWithOverlayFlag: a press with no attached shell
// starts `agenttunnel-desktop --overlay`, the one-summon launcher.
func TestStartDesktopOverlaySpawnsWithOverlayFlag(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\n"
	bin := filepath.Join(dir, "agenttunnel-desktop")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AT_DESKTOP", bin)

	startDesktopOverlay()
	if argv := waitForArgv(t, log); argv != "--overlay" {
		t.Fatalf("spawned app argv = %q, want \"--overlay\"", argv)
	}
}

// TestLaunchOverlayDebouncesABurst: holding the key fires repeatedly; the
// daemon must start one app, not a stack of them.
func TestLaunchOverlayDebouncesABurst(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\nprintf 'x\\n' >> '" + log + "'\n"
	bin := filepath.Join(dir, "agenttunnel-desktop")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AT_DESKTOP", bin)
	resetOverlayDebounce()

	srv := transport.NewServer(nil, nil, nil, "", nil, nil)
	for i := 0; i < 5; i++ {
		launchOverlay(srv)
	}
	waitForArgv(t, log)
	// Let any extra (buggy) spawns land before counting.
	time.Sleep(overlayProbeDelay + 200*time.Millisecond)
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "x"); got != 1 {
		t.Fatalf("a held key spawned %d apps, want 1", got)
	}
}

// resetOverlayDebounce clears the burst window so a test starts from cold.
func resetOverlayDebounce() {
	overlayStartMu.Lock()
	overlayLastStart = time.Time{}
	overlayStartMu.Unlock()
}

// waitForArgv waits for the spawned app's argv log and returns its first line.
func waitForArgv(t *testing.T, log string) string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if data, err := os.ReadFile(log); err == nil && strings.TrimSpace(string(data)) != "" {
			return strings.Split(strings.TrimSpace(string(data)), "\n")[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the app was not started (no %s)", log)
	return ""
}
