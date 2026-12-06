package main

import (
	"os"
	"os/exec"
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

// fakeLauncher installs a stand-in desktop app that logs its argv and then
// lives until its stdin closes, as the real launcher does.
func fakeLauncher(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\ncat >/dev/null\n"
	bin := filepath.Join(dir, "agenttunnel-desktop")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AT_DESKTOP", bin)
	t.Cleanup(stopLauncher(t))
	return log
}

// TestStartLauncherSpawnsWithLauncherFlag: atd starts the resident launcher,
// `agenttunnel-desktop --launcher`.
func TestStartLauncherSpawnsWithLauncherFlag(t *testing.T) {
	log := fakeLauncher(t)
	startLauncher()
	if argv := waitForArgv(t, log); argv != "--launcher" {
		t.Fatalf("spawned app argv = %q, want \"--launcher\"", argv)
	}
}

// TestPressesShareOneLauncher: presses while the launcher is still starting (a
// held key, or a press right after boot) wait for it instead of starting more.
func TestPressesShareOneLauncher(t *testing.T) {
	fakeLauncher(t)
	srv := transport.NewServer(nil, nil, nil, "", nil, nil)
	launchOverlay(srv)
	first := runningLauncher()
	if first == nil {
		t.Fatal("a press with nothing attached did not start the launcher")
	}
	for i := 0; i < 4; i++ {
		launchOverlay(srv)
	}
	if got := runningLauncher(); got != first {
		t.Fatal("a press started a second launcher while the first was running")
	}
}

// TestLauncherEndsWithTheDaemon: closing the pipe atd holds (what the kernel
// does when atd exits) ends the launcher, and the next press starts a new one.
func TestLauncherEndsWithTheDaemon(t *testing.T) {
	log := fakeLauncher(t)
	startLauncher()
	waitForArgv(t, log)
	stopLauncher(t)()
	startLauncher()
	if runningLauncher() == nil {
		t.Fatal("no launcher started after the previous one ended")
	}
}

func runningLauncher() *exec.Cmd {
	launcherMu.Lock()
	defer launcherMu.Unlock()
	return launcherCmd
}

// stopLauncher returns a func that closes the launcher's stdin and waits for
// atd to see it exit.
func stopLauncher(t *testing.T) func() {
	return func() {
		t.Helper()
		launcherMu.Lock()
		cmd, stdin := launcherCmd, launcherStdin
		launcherMu.Unlock()
		if cmd == nil {
			return
		}
		_ = stdin.Close()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			if runningLauncher() != cmd {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("the launcher (pid %d) outlived its closed stdin", cmd.Process.Pid)
	}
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
