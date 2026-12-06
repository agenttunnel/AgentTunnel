package main

import (
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/agenttunnel/agenttunnel-go/internal/transport"
)

// launchOverlay answers a press of the system-wide launcher shortcut. The
// resident launcher shows its panel at once; with it not attached, an open
// desktop app shows its own. With neither, the server holds the press and the
// launcher (started now if it is not already starting) shows it on hello.
func launchOverlay(srv *transport.Server) {
	if srv.ShowLauncher() {
		return
	}
	log.Printf("atd: launcher shortcut pressed with no launcher attached; starting one")
	startLauncher()
}

// The resident launcher this daemon started, if it is still running. stdin is
// the write end of its stdin pipe: atd never writes to it, and holding it is
// what keeps the launcher alive (see startLauncher).
var (
	launcherMu    sync.Mutex
	launcherCmd   *exec.Cmd
	launcherStdin io.WriteCloser
)

// startLauncher starts `agenttunnel-desktop --launcher` beside this binary
// unless the one it started is still running, so a held key or a press during
// boot never stacks a second app. The launcher attaches to this daemon through
// discovery, keeps its panel built and hidden, and shows it on each app.launcher
// push, so a press costs a window show instead of an app start.
//
// Its stdin is a pipe this process holds open and never writes. The launcher
// quits on EOF, which the kernel delivers whenever this daemon exits, however
// it exits, so a restarted daemon never meets its predecessor's panel.
func startLauncher() {
	launcherMu.Lock()
	defer launcherMu.Unlock()
	if launcherCmd != nil {
		return
	}
	bin, err := desktopBinary()
	if err != nil {
		log.Printf("atd: launcher: no desktop app to start: %v", err)
		return
	}
	cmd := exec.Command(bin, "--launcher")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		log.Printf("atd: launcher: %v", err)
		return
	}
	detachPlatform(cmd)
	if err := cmd.Start(); err != nil {
		log.Printf("atd: launcher: start %s: %v", bin, err)
		return
	}
	log.Printf("atd: launcher started %s --launcher (pid %d)", bin, cmd.Process.Pid)
	launcherCmd, launcherStdin = cmd, stdin
	go func() {
		err := cmd.Wait()
		log.Printf("atd: launcher (pid %d) exited: %v", cmd.Process.Pid, err)
		launcherMu.Lock()
		if launcherCmd == cmd {
			launcherCmd, launcherStdin = nil, nil
		}
		launcherMu.Unlock()
	}()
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
