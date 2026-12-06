package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/transport"
)

// launchOverlay answers a press of the system-wide launcher shortcut. An
// attached desktop shell shows its own panel; with no shell connected the app
// is started for this press alone (--overlay), so the shortcut works with the
// desktop app not running.
//
// The shell check is re-run after a short delay: a panel started a moment ago
// (or a window still connecting) is not yet registered, and spawning a second
// app for the next press would show two panels.
func launchOverlay(srv *transport.Server) {
	log.Printf("atd: launcher shortcut pressed, shell attached=%v", srv.HasShell())
	if srv.HasShell() {
		srv.NotifyAll("app.launcher", nil)
		return
	}
	// Claim the burst before the async check so a held key spawns at most one.
	overlayStartMu.Lock()
	recent := time.Since(overlayLastStart) < overlayStartDelay
	if !recent {
		overlayLastStart = time.Now()
	}
	overlayStartMu.Unlock()
	if recent {
		return
	}
	go func() {
		// A window that is still connecting answers now; give it the moment it
		// needs instead of racing it.
		time.Sleep(overlayProbeDelay)
		if srv.HasShell() {
			srv.NotifyAll("app.launcher", nil)
			return
		}
		startDesktopOverlay()
	}()
}

// overlayProbeDelay is how long a press waits for an already-starting shell to
// show up as a client before treating the press as "no shell attached".
const overlayProbeDelay = 300 * time.Millisecond

// The spawn is debounced: holding the key down fires repeatedly, and a press
// while the app is still booting must not stack a second process.
var (
	overlayStartMu    sync.Mutex
	overlayLastStart  time.Time
	overlayStartDelay = 2 * time.Second
)

// startDesktopOverlay starts `agenttunnel-desktop --overlay` beside this
// binary. The app attaches to this daemon through discovery and shows only the
// launcher panel, quitting when the panel closes.
func startDesktopOverlay() {
	bin, err := desktopBinary()
	if err != nil {
		log.Printf("atd: launcher: no desktop app to start: %v", err)
		return
	}
	cmd := exec.Command(bin, "--overlay")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	detachPlatform(cmd)
	if err := cmd.Start(); err != nil {
		log.Printf("atd: launcher: start %s: %v", bin, err)
		return
	}
	log.Printf("atd: launcher started %s --overlay (pid %d)", bin, cmd.Process.Pid)
	// The app outlives this call; reap it so it is never a zombie.
	go func() { _ = cmd.Wait() }()
}

// desktopBinary locates the desktop app: AT_DESKTOP is the explicit override (a
// release installs the macOS bundle and links the binary), then beside this
// executable (a release puts them together), then on PATH.
func desktopBinary() (string, error) {
	if p := os.Getenv("AT_DESKTOP"); p != "" {
		if info, err := os.Stat(p); err != nil || info.IsDir() {
			return "", os.ErrNotExist
		}
		return p, nil
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, name := range []string{"agenttunnel-desktop", "agenttunnel-desktop.exe"} {
			cand := filepath.Join(dir, name)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand, nil
			}
		}
	}
	return exec.LookPath("agenttunnel-desktop")
}
