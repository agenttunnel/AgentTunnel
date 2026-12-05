package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// webUIServer is the minimum surface ServeWebUI needs: a handler, a token, and
// an endpoint that answers once the "listener" exists.
func webUIServer(t *testing.T) *Server {
	t.Helper()
	eng, runner, srv := newMessageFixture(t)
	_ = eng
	_ = runner
	srv.token = "tok"
	srv.ServeWebUI(func() string { return "http://127.0.0.1:7331" })
	return srv
}

// localRequest builds a request from this machine, which is the only peer the
// browser surface answers. The Host names the loopback listener too: the page
// is refused for any other name (DNS rebinding).
func localRequest(method, path string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "127.0.0.1:50000"
	req.Host = "127.0.0.1:7331"
	return req
}

func TestServeWebUIOffByDefault(t *testing.T) {
	_, _, srv := newMessageFixture(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, localRequest(http.MethodGet, "/conn"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /conn without ServeWebUI = %d, want 404", rec.Code)
	}
}

// TestServeWebUIConnHandsOutTheDaemon: a browser on this machine reads /conn
// and learns where to open the socket, with the daemon's own token.
func TestServeWebUIConnHandsOutTheDaemon(t *testing.T) {
	srv := webUIServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, localRequest(http.MethodGet, "/conn"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /conn = %d %q", rec.Code, rec.Body.String())
	}
	var conn struct {
		WSURL   string `json:"wsUrl"`
		HTTPURL string `json:"httpUrl"`
		Token   string `json:"token"`
		Host    string `json:"host"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &conn); err != nil {
		t.Fatalf("decode /conn: %v", err)
	}
	if conn.WSURL != "ws://127.0.0.1:7331/ws" || conn.HTTPURL != "http://127.0.0.1:7331" {
		t.Fatalf("/conn addresses = %+v", conn)
	}
	if conn.Token != "tok" || conn.Host != "127.0.0.1:7331" {
		t.Fatalf("/conn identity = %+v", conn)
	}
}

// TestServeWebUIStaysOffLoopback: the page hands out the daemon token, so a
// remote peer must not read /conn and must not get the page.
func TestServeWebUIStaysOffLoopback(t *testing.T) {
	srv := webUIServer(t)
	for _, path := range []string{"/", "/conn"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "203.0.113.9:4444"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s from a remote peer = %d, want it refused", path, rec.Code)
		}
	}
}

// TestServeWebUIAnswersThePage: the root is the SPA, not the daemon's 404. The
// embedded index may be the committed placeholder rather than a built app, so
// the assertion is the page's shell document, not app markup.
func TestServeWebUIAnswersThePage(t *testing.T) {
	srv := webUIServer(t)
	for _, path := range []string{"/", "/threads/th_abc"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, localRequest(http.MethodGet, path))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<title>AgentTunnel") {
			t.Fatalf("GET %s = %d, want the SPA index", path, rec.Code)
		}
	}
}

// TestServeWebUIRejectsAReboundHost: DNS rebinding makes an attacker's fetch
// look same-origin, but the Host header still names the attacker.
func TestServeWebUIRejectsAReboundHost(t *testing.T) {
	srv := webUIServer(t)
	for _, path := range []string{"/", "/conn"} {
		req := localRequest(http.MethodGet, path)
		req.Host = "evil.example:7331"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET %s with a rebound Host = %d, want 403", path, rec.Code)
		}
	}
}

// TestAppInfoCarriesTheWebURL: app.info names the web app, so any client can
// offer "open in browser" without knowing the shell.
func TestAppInfoCarriesTheWebURL(t *testing.T) {
	disp := NewDispatcher(DispatcherDeps{})
	srv := NewServer(disp, nil, nil, "", nil, nil)
	srv.ServeWebUI(func() string { return "http://127.0.0.1:7331" })

	res, err := disp.Handle(t.Context(), Request{ID: "1", Method: "app.info"})
	if err != nil {
		t.Fatalf("app.info: %v", err)
	}
	merged := srv.withWebURL(res)
	info, ok := merged.(map[string]any)
	if !ok || info["webUrl"] != "http://127.0.0.1:7331" {
		t.Fatalf("app.info with web UI = %+v", merged)
	}

	// A daemon that serves no page reports no address.
	plain := NewServer(disp, nil, nil, "", nil, nil)
	merged = plain.withWebURL(res)
	if info, ok := merged.(map[string]any); !ok || info["webUrl"] != nil {
		t.Fatalf("app.info without web UI gained a webUrl: %+v", merged)
	}
}
