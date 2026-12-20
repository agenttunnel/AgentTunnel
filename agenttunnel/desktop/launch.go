package main

// Launch handling for `agenttunnel-desktop [dir]`: opening a project directory from
// the terminal. When the app is already running (its lock file answers), the
// invocation forwards the open-request over the daemon's WebSocket and exits;
// otherwise the app boots with the directory as its launch target.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/agenttunnel/agenttunnel-go/internal/discovery"
)

// launchLock is the running app's handoff point: where its daemon listens and
// how to authenticate to it. Written on boot, removed on exit; a stale lock
// from a crash simply fails to connect and is ignored.
type launchLock struct {
	WsURL string `json:"wsUrl"`
	Token string `json:"token"`
}

func lockPath(stateDir string) string {
	return filepath.Join(stateDir, "desktop.json")
}

func readLock(stateDir string) (launchLock, bool) {
	var lock launchLock
	data, err := os.ReadFile(lockPath(stateDir))
	if err != nil {
		return lock, false
	}
	if json.Unmarshal(data, &lock) != nil || lock.WsURL == "" || lock.Token == "" {
		return lock, false
	}
	return lock, true
}

// writeLaunchLock names the running app for later launches. Only the app's own
// file is written; writeLock also publishes the daemon it hosts.
func writeLaunchLock(stateDir string, lock launchLock) error {
	data, err := json.Marshal(lock)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(lockPath(stateDir), data, 0o600)
}

func removeLaunchLock(stateDir string) { _ = os.Remove(lockPath(stateDir)) }

func writeLock(stateDir string, lock launchLock) error {
	if err := writeLaunchLock(stateDir, lock); err != nil {
		return err
	}
	// The daemon is reachable over the same socket the CLI's discovery file
	// describes, so `agenttunnel` can drive a desktop-hosted daemon. Both files describe
	// one server and are removed together.
	return discovery.Write(stateDir, discovery.Info{
		WSURL:     lock.WsURL,
		HTTPURL:   httpURLFromWS(lock.WsURL),
		Token:     lock.Token,
		PID:       os.Getpid(),
		Version:   version,
		StartedAt: time.Now().UTC(),
	})
}

func removeLock(stateDir string) {
	removeLaunchLock(stateDir)
	_ = discovery.Remove(stateDir)
}

// httpURLFromWS converts the daemon's WebSocket URL into its HTTP base, since
// discovery records both and the desktop only knows the socket.
func httpURLFromWS(ws string) string {
	switch {
	case strings.HasPrefix(ws, "wss://"):
		return "https://" + strings.TrimSuffix(strings.TrimPrefix(ws, "wss://"), "/ws")
	case strings.HasPrefix(ws, "ws://"):
		return "http://" + strings.TrimSuffix(strings.TrimPrefix(ws, "ws://"), "/ws")
	default:
		return strings.TrimSuffix(ws, "/ws")
	}
}

// launchDirArg validates a command-line argument as a project directory and
// returns its absolute path.
func launchDirArg(arg string) (string, error) {
	info, err := os.Stat(arg)
	if err != nil {
		return "", fmt.Errorf("cannot open %q: %w", arg, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", arg)
	}
	if abs, err := filepath.Abs(arg); err == nil {
		return abs, nil
	}
	return arg, nil
}

// forwardToRunning hands the open-request to an already-running app over its
// daemon WebSocket, then reports true. A directory opens a fresh thread in it;
// a thread id focuses that thread. A missing or stale lock, or any connection
// failure, reports false so the caller boots a fresh app instead.
func forwardToRunning(stateDir, dir, thread string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, ok := dialRunning(ctx, stateDir)
	if !ok {
		return false
	}
	defer ws.CloseNow()

	threadID := thread
	if dir != "" {
		res, err := rpcCall(ctx, ws, "thread.open", map[string]string{"dir": dir})
		if err != nil {
			fmt.Fprintf(os.Stderr, "agenttunnel-desktop: open %s: %v\n", dir, err)
			return false
		}
		threadID, _ = res["threadId"].(string)
	}
	if _, err := rpcCall(ctx, ws, "app.open", map[string]string{"threadId": threadID}); err != nil {
		return false
	}
	if dir == "" && thread == "" {
		fmt.Println("AgentTunnel is already running — focused it.")
	}
	return true
}

// appRunning reports whether an app answers at the launch lock, without
// asking it to do anything.
func appRunning(stateDir string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, ok := dialRunning(ctx, stateDir)
	if ok {
		ws.CloseNow()
	}
	return ok
}

// dialRunning connects to the daemon of the app named by the launch lock. A
// missing or stale lock reports false.
func dialRunning(ctx context.Context, stateDir string) (*websocket.Conn, bool) {
	lock, ok := readLock(stateDir)
	if !ok {
		return nil, false
	}
	ws, _, err := websocket.Dial(ctx, lock.WsURL, &websocket.DialOptions{
		HTTPClient: &http.Client{Timeout: 2 * time.Second},
		HTTPHeader: http.Header{"Authorization": {"Bearer " + lock.Token}},
	})
	if err != nil {
		return nil, false
	}
	return ws, true
}

// rpcCall performs one JSON-RPC call over the WebSocket and returns its
// result object, keeping the connection's other frames moving.
func rpcCall(ctx context.Context, ws *websocket.Conn, method string, params any) (map[string]any, error) {
	req, err := json.Marshal(map[string]any{"id": method, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if err := ws.Write(ctx, websocket.MessageText, req); err != nil {
		return nil, err
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return nil, err
		}
		var resp struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &resp) != nil || resp.ID != method {
			continue // a pushed event frame; keep reading
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("%s", resp.Error.Message)
		}
		out := map[string]any{}
		if len(resp.Result) > 0 {
			_ = json.Unmarshal(resp.Result, &out)
		}
		return out, nil
	}
}
