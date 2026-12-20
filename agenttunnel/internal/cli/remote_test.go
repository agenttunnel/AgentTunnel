package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// addRemoteProfile drives `remote add` against an isolated state dir.
func addRemoteProfile(t *testing.T, home, name, wsURL, token string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run([]string{"remote", "add", name, wsURL, "--token", token, "--home-dir", home}, "dev", &out, &errOut)
	if code != 0 {
		t.Fatalf("remote add: code %d, stderr %q", code, errOut.String())
	}
}

func TestRemoteAddLsRm(t *testing.T) {
	home := t.TempDir()
	addRemoteProfile(t, home, "pi", "ws://192.168.1.50:7331/ws", "secret-1")
	addRemoteProfile(t, home, "nas", "wss://nas.example.com/ws", "secret-2")

	// Add replaces an existing name without complaint.
	addRemoteProfile(t, home, "pi", "ws://192.168.1.50:7331/ws", "rotated")

	var out, errOut bytes.Buffer
	if code := Run([]string{"remote", "ls", "--json", "--home-dir", home}, "dev", &out, &errOut); code != 0 {
		t.Fatalf("remote ls: code %d, stderr %q", code, errOut.String())
	}
	var got map[string]remoteProfile
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("ls --json: %v (%q)", err, out.String())
	}
	if len(got) != 2 {
		t.Fatalf("profiles = %d, want 2 (%v)", len(got), got)
	}
	if got["pi"].Token != "rotated" || got["pi"].WSURL != "ws://192.168.1.50:7331/ws" {
		t.Fatalf("pi = %+v", got["pi"])
	}
	if got["nas"].Token != "secret-2" {
		t.Fatalf("nas = %+v", got["nas"])
	}

	// Plain listing names both.
	out.Reset()
	if code := Run([]string{"remote", "ls", "--home-dir", home}, "dev", &out, &errOut); code != 0 {
		t.Fatalf("remote ls: code %d", code)
	}
	for _, want := range []string{"pi", "nas", "192.168.1.50"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("remote ls output %q lacks %q", out.String(), want)
		}
	}

	// Remove one; the other survives and the gone one is named by rm.
	out.Reset()
	if code := Run([]string{"remote", "rm", "nas", "--home-dir", home}, "dev", &out, &errOut); code != 0 {
		t.Fatalf("remote rm: code %d, stderr %q", code, errOut.String())
	}
	out.Reset()
	errCode := Run([]string{"remote", "rm", "nas", "--home-dir", home}, "dev", &out, &errOut)
	if errCode == 0 || !strings.Contains(errOut.String(), "no remote named \"nas\"") {
		t.Fatalf("rm of a gone remote: code %d, stderr %q", errCode, errOut.String())
	}
	addRemoteProfile(t, home, "nas", "wss://nas.example.com/ws", "secret-2") // cleanup symmetry not needed; keeps the file valid
}

func TestRemoteStoreIsSecret(t *testing.T) {
	home := t.TempDir()
	addRemoteProfile(t, home, "pi", "ws://127.0.0.1:1/ws", "s3cret")
	info, err := os.Stat(filepath.Join(home, remoteStoreFile))
	if err != nil {
		t.Fatalf("stat remotes.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("remotes.json perm = %o, want 600", perm)
	}
	data, err := os.ReadFile(filepath.Join(home, remoteStoreFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "s3cret") {
		t.Fatalf("remotes.json lost the token: %q", string(data))
	}
}

func TestRemoteAddRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no token", []string{"remote", "add", "pi", "ws://127.0.0.1:1/ws"}, "needs the daemon's token"},
		{"bad scheme", []string{"remote", "add", "pi", "http://127.0.0.1:1/ws", "--token", "t"}, "ws:// or wss://"},
		{"bad name", []string{"remote", "add", "p i", "ws://127.0.0.1:1/ws", "--token", "t"}, "remote name"},
		{"no url", []string{"remote", "add", "pi", "--token", "t"}, "remote add needs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := Run(append(tc.args, "--home-dir", t.TempDir()), "dev", &out, &errOut)
			if code != 2 {
				t.Fatalf("code = %d, want usage error 2", code)
			}
			if !strings.Contains(errOut.String(), tc.want) {
				t.Fatalf("stderr %q lacks %q", errOut.String(), tc.want)
			}
		})
	}
}

// remoteDaemon is a minimal JSON-RPC daemon: it answers project.list.
func remoteDaemon(t *testing.T, authorized func(token string) bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authorized(token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, data, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     string `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(data, &req)
			_ = ws.Write(r.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"id":%q,"result":[]}`, req.ID)))
		}
	}))
}

func wsURL(server *httptest.Server) string {
	return "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
}

func TestRemotePing(t *testing.T) {
	srv := remoteDaemon(t, func(tok string) bool { return tok == "right" })
	defer srv.Close()

	home := t.TempDir()
	addRemoteProfile(t, home, "pi", wsURL(srv), "right")

	var out, errOut bytes.Buffer
	if code := Run([]string{"remote", "ping", "pi", "--home-dir", home}, "dev", &out, &errOut); code != 0 {
		t.Fatalf("ping: code %d, stderr %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "reachable") {
		t.Fatalf("ping output %q", out.String())
	}

	// A wrong token reports rejection, not a network error.
	addRemoteProfile(t, home, "pi", wsURL(srv), "wrong")
	out.Reset()
	code := Run([]string{"remote", "ping", "pi", "--home-dir", home}, "dev", &out, &errOut)
	if code == 0 || !strings.Contains(errOut.String(), "rejected the saved token") {
		t.Fatalf("rejected ping: code %d, stderr %q", code, errOut.String())
	}

	// An unreachable remote reports the URL.
	addRemoteProfile(t, home, "dead", "ws://127.0.0.1:1/ws", "right")
	out.Reset()
	code = Run([]string{"remote", "ping", "dead", "--home-dir", home}, "dev", &out, &errOut)
	if code == 0 || !strings.Contains(errOut.String(), "not reachable") {
		t.Fatalf("dead ping: code %d, stderr %q", code, errOut.String())
	}
}

// registerEnvCommand registers a command that captures the Env it ran with,
// so a test can see what --profile resolved to.
func registerEnvCommand(t *testing.T, name string, seen *Env) {
	t.Helper()
	Register(Command{
		Name: name, Summary: "test", Usage: "agenttunnel " + name,
		Run: func(_ context.Context, env *Env, _ []string) error {
			*seen = *env
			return nil
		},
	})
}

func TestProfileFlagResolvesSavedRemote(t *testing.T) {
	var seen Env
	registerEnvCommand(t, "test-profile-env", &seen)

	home := t.TempDir()
	addRemoteProfile(t, home, "pi", "ws://127.0.0.1:1/ws", "tok")

	var out, errOut bytes.Buffer
	if code := Run([]string{"--profile", "pi", "test-profile-env", "--home-dir", home}, "dev", &out, &errOut); code != 0 {
		t.Fatalf("code = %d, stderr %q", code, errOut.String())
	}
	if seen.DaemonURL != "ws://127.0.0.1:1/ws" || seen.Token != "tok" {
		t.Fatalf("env resolved to %+v", seen)
	}

	// The = spelling works anywhere, and unknown names are usage errors.
	seen = Env{}
	if code := Run([]string{"test-profile-env", "--profile=pi", "--home-dir", home}, "dev", &out, &errOut); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if seen.DaemonURL != "ws://127.0.0.1:1/ws" {
		t.Fatalf("env resolved to %+v", seen)
	}
	errCode := Run([]string{"--profile", "nope", "test-profile-env", "--home-dir", home}, "dev", &out, &errOut)
	if errCode != 2 || !strings.Contains(errOut.String(), "no remote named \"nope\"") {
		t.Fatalf("unknown profile: code %d, stderr %q", errCode, errOut.String())
	}

	// --daemon and --profile refuse to combine.
	errCode = Run([]string{"--profile", "pi", "--daemon", "ws://x/ws", "test-profile-env"}, "dev", &out, &errOut)
	if errCode != 2 || !strings.Contains(errOut.String(), "cannot be combined") {
		t.Fatalf("combined flags: code %d, stderr %q", errCode, errOut.String())
	}
}

// The profile's token must reach the dialed connection, not just the Env.
func TestProfileTokenIsDialed(t *testing.T) {
	gotToken := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken <- strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, data, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(data, &req)
			_ = ws.Write(r.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"id":%q,"result":[]}`, req.ID)))
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	addRemoteProfile(t, home, "pi", wsURL(srv), "profile-token")

	var out, errOut bytes.Buffer
	code := Run([]string{"--profile", "pi", "ps", "--home-dir", home}, "dev", &out, &errOut)
	if code != 0 {
		t.Fatalf("ps via profile: code %d, stderr %q", code, errOut.String())
	}
	if tok := <-gotToken; tok != "profile-token" {
		t.Fatalf("dialed with token %q, want the profile's", tok)
	}

	select {
	case <-gotToken:
		t.Fatal("second connection unexpected")
	case <-time.After(200 * time.Millisecond):
	}
}
