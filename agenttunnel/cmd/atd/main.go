// Command atd is the AgentTunnel daemon: it runs the orchestration server and
// serves the HTTP/WebSocket API that clients (desktop, web, mobile) connect to.
//
// `atd tool …` is a second mode: a callable tool an agent runs from its shell to
// dispatch work or report back to the orchestrator.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/daemonlock"
	"github.com/agenttunnel/agenttunnel-go/internal/discovery"
	"github.com/agenttunnel/agenttunnel-go/internal/hotkey"
	"github.com/agenttunnel/agenttunnel-go/internal/logrotate"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/toolcli"
	"github.com/agenttunnel/agenttunnel-go/pkg/daemon"
)

// version is the release version, set at link time by the release workflow
// (-ldflags "-X main.version=..."). Local builds report "dev".
var version = "dev"

// Exit statuses: a clean stop, or a start that yields to a live daemon already
// serving the state dir, exits 0 silently. Restart-on-failure service managers
// (launchd KeepAlive SuccessfulExit=false, systemd Restart=on-failure, Task
// Scheduler restart-on-failure) therefore never respawn a yield. Config errors
// exit 1; the agent-session guard exits 2.

func main() {
	// Carbon dispatches hot keys on the main run loop, and hotkey.Run needs the
	// main OS thread. Startup blocks long before it gets there (daemon
	// construction, listener setup), which reschedules the goroutine onto a
	// worker thread; locking here, first, is what keeps it on the main one.
	// Locking inside hotkey.Run would pin whichever thread it had moved to.
	runtime.LockOSThread()
	os.Exit(run())
}

func run() int {
	if len(os.Args) > 1 && os.Args[1] == "tool" {
		return toolcli.Run(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("atd", version)
		return 0
	}
	if len(os.Args) > 1 && os.Args[1] == "update" {
		return runUpdate(os.Args[2:])
	}
	// The agent environment is exported to child agents, so a stray invocation
	// from inside a session must not start another daemon.
	if os.Getenv("AT_AGENT_ID") != "" {
		fmt.Fprintln(os.Stderr, "atd: refusing to start a daemon inside an agent session")
		return 2
	}

	host := flag.String("host", "127.0.0.1", "interface to bind")
	port := flag.Int("port", 7331, "port to bind")
	homeDir := flag.String("home-dir", defaultStateDir(), "state directory")
	token := flag.String("token", "", "auth token (generated and persisted to <state>/daemon.token when empty)")
	workdir := flag.String("workdir", ".", "working directory handed to agents")
	maxPasses := flag.Int("max-passes", 3, "orchestrator passes per turn")
	concurrency := flag.Int("concurrency", 4, "max concurrent subagents")
	relayURL := flag.String("relay", "", "enable the outbound relay at this wss:// (or loopback ws://) URL")
	logFile := flag.String("log-file", "", "append log output to this file, rotated to <file>.1 at 5 MB")
	flag.Parse()

	if *logFile != "" {
		w, err := logrotate.New(*logFile, logrotate.DefaultMaxBytes)
		if err != nil {
			fmt.Fprintf(os.Stderr, "atd: --log-file: %v\n", err)
			return 1
		}
		defer w.Close()
		log.SetOutput(w)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tok := *token
	if tok == "" {
		tok = stableToken(*homeDir)
	}

	// Serialize "no daemon here yet, so I may bind" across processes sharing
	// this state dir. A daemon spawned by `agenttunnel` is told (AT_AUTOSTART) that its
	// parent already holds the lock across spawn+wait, so it only re-checks for
	// a live daemon. A directly started atd takes the lock itself, making a
	// second direct start exit instead of binding a duplicate.
	var lock *daemonlock.Lock
	if os.Getenv("AT_AUTOSTART") == "" {
		lockCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		got, lerr := daemonlock.Acquire(lockCtx, *homeDir, 50*time.Millisecond)
		cancel()
		if lerr != nil {
			log.Fatalf("atd: another AgentTunnel process is using %s: %v", *homeDir, lerr)
		}
		lock = got
	}
	defer lock.Release()
	// Under the lock (or after the autostart handoff), re-check: another daemon
	// may already own this state dir. Yielding leaves exactly one daemon.
	if yieldToLiveDaemon(ctx, *homeDir) {
		return 0
	}

	daemon.EnrichPATH()

	d, err := daemon.New(ctx, daemon.Options{
		StateDir: *homeDir,
		Token:    tok,
		Workdir:  *workdir,
		Config: orchestrator.Config{
			MaxPasses:      *maxPasses,
			MaxConcurrency: *concurrency,
		},
		Version:    version,
		OnShutdown: stop,
	})
	if err != nil {
		log.Fatalf("atd: %v", err)
	}
	defer d.Close()
	if *relayURL != "" {
		// Saved to settings like a desktop enable, so it persists across restarts.
		if err := d.Relay.Enable(*relayURL); err != nil {
			log.Fatalf("atd: --relay: %v", err)
		}
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(*host, fmt.Sprint(*port)))
	if err != nil {
		log.Fatalf("atd: %v", err)
	}
	// Agents call the tool endpoint at this address.
	d.SetEndpoint("http://" + ln.Addr().String())
	// A browser on this machine gets the web app at the pairing URL. It is
	// loopback-only (the page hands out the daemon token), so an off-loopback
	// bind keeps the raw RPC surface and serves no page.
	if isLoopbackListener(ln) {
		d.Server.ServeWebUI(func() string { return "http://" + ln.Addr().String() })
	}

	// Publish how to reach this daemon, now that the port is known. A CLI
	// (`agenttunnel`) reads it to attach or stop; the file is removed on shutdown so a
	// stale entry cannot outlive the process.
	if err := discovery.Write(*homeDir, discovery.Info{
		WSURL:     "ws://" + ln.Addr().String() + "/ws",
		HTTPURL:   "http://" + ln.Addr().String(),
		Token:     tok,
		PID:       os.Getpid(),
		Version:   version,
		StartedAt: time.Now().UTC(),
	}); err != nil {
		log.Fatalf("atd: write %s: %v", discovery.FileName, err)
	}
	// The lock only covers the first-daemon decision; release it now that a
	// waiter can see this daemon in discovery and attach to it.
	lock.Release()
	defer discovery.Remove(*homeDir)

	srv := &http.Server{
		Handler:           d.Server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	// The daemon owns the system-wide launcher shortcut, so Option+T works with
	// no desktop app running: a press shows the resident launcher's panel,
	// which atd starts once the chord is bound. Carbon dispatches hot keys on
	// the main run loop only, so hotkey.Run takes this goroutine below and the
	// HTTP server serves on its own. A platform or desktop that already owns the
	// combination is logged and the daemon keeps serving.
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("atd listening on http://%s", ln.Addr())
	if isLoopbackListener(ln) {
		log.Printf("pairing URL: http://%s/?token=%s", ln.Addr(), tok)
	} else {
		// The token stays out of logs off loopback. The remote setup's clients
		// read it from the daemon.token file (0600, same user).
		if *token != "" {
			log.Printf("atd is bound off loopback; pairing URL omitted so the token stays out of logs")
		} else {
			log.Printf("atd is bound off loopback; pairing URL omitted so the token stays out of logs (the token is in %s)", filepath.Join(*homeDir, tokenFileName))
		}
	}

	serveErr := make(chan error, 1)
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		serveErr <- srv.Serve(ln)
	}()

	// The shortcut owns this goroutine until it is cancelled, so a listener that
	// dies must cancel it too; otherwise a daemon whose server failed would sit
	// in the shortcut loop instead of exiting.
	shortcutCtx, stopShortcut := context.WithCancel(ctx)
	defer stopShortcut()
	go func() {
		select {
		case <-serveDone:
			stopShortcut()
		case <-shortcutCtx.Done():
		}
	}()

	// Bind and pump the shortcut on this (the main) goroutine; the serve
	// goroutine and the shutdown above already left it free. The loop returns
	// on ctx cancellation, on a platform with no binding, or on a registration
	// failure; serving carries on in every case.
	if err := hotkey.Run(shortcutCtx, func() { launchOverlay(d.Server) }, func() {
		d.Server.SetHoldsLauncher(true)
		// Warm the launcher now, so the first press is as quick as the rest.
		startLauncher()
	}); err != nil && !errors.Is(err, hotkey.ErrUnsupported) {
		log.Printf("atd: launcher shortcut: %v", err)
	}

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("atd: %v", err)
		}
	case <-ctx.Done():
	}
	return 0
}

// yieldToLiveDaemon reports whether a daemon already answers on homeDir, so this
// start should exit 0 without serving. It is silent: the live daemon is the
// expected state, not an error.
func yieldToLiveDaemon(ctx context.Context, homeDir string) bool {
	return daemonlock.Live(ctx, homeDir, time.Second)
}

func defaultStateDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".agenttunnel"
	}
	return filepath.Join(home, ".agenttunnel")
}

// isLoopbackListener reports whether the listener is bound to loopback only. It
// checks the address the kernel actually bound, so a host name like "localhost"
// is judged by its resolved IP.
func isLoopbackListener(ln net.Listener) bool {
	addr, ok := ln.Addr().(*net.TCPAddr)
	return ok && addr.IP.IsLoopback()
}

// tokenFileName is the token file inside the daemon's state directory. It
// follows daemon.json/daemon.lock naming.
const tokenFileName = "daemon.token"

// stableToken is the token of a daemon started without --token: the one
// persisted in <stateDir>/daemon.token when it exists, else a fresh one
// written there. Reusing it lets a restart serve the clients that already
// hold the token (a CLI remote profile, a pairing on another machine), so a
// headless box reboots without re-pairing. --token stays per-run and never
// touches the file; deleting the file rotates the token.
func stableToken(stateDir string) string {
	path := filepath.Join(stateDir, tokenFileName)
	if data, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(data)); tok != "" {
			return tok
		}
	}
	tok := newToken()
	if err := writeTokenFile(path, tok); err != nil {
		// A daemon that cannot persist its token still boots; it just gets a
		// fresh one each start, the pre-file behavior.
		log.Printf("atd: keep a stable token: %v", err)
	}
	return tok
}

// newToken returns a fresh 128-bit token, hex-encoded.
func newToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		log.Fatalf("atd: generate token: %v", err)
	}
	return hex.EncodeToString(b[:])
}

// writeTokenFile persists the token atomically and 0600, mirroring
// discovery.Write: the bearer never sits in a group-readable file or a
// partially-written one.
func writeTokenFile(path, tok string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".token-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteString(tok); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
