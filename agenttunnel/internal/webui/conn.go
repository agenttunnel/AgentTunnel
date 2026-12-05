package webui

import (
	"encoding/json"
	"net/http"
)

// Conn is the browser connection handoff served at GET /conn: where the
// daemon's WebSocket lives and the bearer that opens it. Every server that
// hosts the SPA (web mode, and a daemon's own loopback surface) answers the
// same eight keys, so the frontend's Conn shape never branches on the host.
type Conn struct {
	WSURL        string
	HTTPURL      string
	Token        string
	LaunchDir    string
	LaunchThread string
	Host         string
	Attached     bool
	KeepRunning  bool
}

// Payload is the JSON object GET /conn replies with.
func (c Conn) Payload() map[string]any {
	return map[string]any{
		"wsUrl":        c.WSURL,
		"httpUrl":      c.HTTPURL,
		"token":        c.Token,
		"launchDir":    c.LaunchDir,
		"launchThread": c.LaunchThread,
		"host":         c.Host,
		"attached":     c.Attached,
		"keepRunning":  c.KeepRunning,
	}
}

// ConnHandler answers GET /conn. build returns the connection for this request,
// or false to refuse it (the address is only known once the request arrives).
// Only the same origin (or a non-browser client with no Sec-Fetch-Site header)
// may read it, and no CORS header is ever emitted: the browser must connect
// same-origin, and the loopback bind is the trust boundary.
func ConnHandler(build func(*http.Request) (Conn, bool)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !SameSite(r) {
			http.Error(w, "cross-site requests are refused", http.StatusForbidden)
			return
		}
		c, ok := build(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.Payload())
	})
}

// Handler serves one fixed connection.
func (c Conn) Handler() http.Handler {
	return ConnHandler(func(*http.Request) (Conn, bool) { return c, true })
}
