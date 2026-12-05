package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestLoopbackHost pins the Host spellings the browser surfaces answer.
func TestLoopbackHost(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"", true},
		{"127.0.0.1", true},
		{"127.0.0.1:8080", true},
		{"localhost", true},
		{"LOCALHOST:8080", true},
		{"[::1]", true},
		{"[::1]:8080", true},
		{"evil.com", false},
		{"127.0.0.2:8080", false},
		{"localhost.evil.com", false},
	} {
		if got := LoopbackHost(tc.host); got != tc.want {
			t.Errorf("LoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

// TestSameSiteOnlyRefusesAnotherOrigin: a page on another origin must not
// reach a route that acts with the daemon's identity.
func TestSameSiteOnlyRefusesAnotherOrigin(t *testing.T) {
	h := SameSiteOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for site, want := range map[string]int{
		"":            http.StatusNoContent,
		"same-origin": http.StatusNoContent,
		"none":        http.StatusNoContent,
		"same-site":   http.StatusForbidden,
		"cross-site":  http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Sec-Fetch-Site %q = %d, want %d", site, rec.Code, want)
		}
	}
}

// TestConnHandlerGates pins the two refusals /conn must have: a non-GET method
// and a cross-site fetch, before it ever hands out the token.
func TestConnHandlerGates(t *testing.T) {
	conn := Conn{WSURL: "ws://127.0.0.1:1/ws", Token: "secret"}
	h := conn.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/conn", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /conn = %d, want 405", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/conn", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site GET /conn = %d, want 403", rec.Code)
	}
	for k := range rec.Header() {
		if k == "Access-Control-Allow-Origin" {
			t.Fatal("/conn emitted a CORS header")
		}
	}
}
