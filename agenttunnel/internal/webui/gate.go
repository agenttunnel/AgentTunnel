package webui

import (
	"net"
	"net/http"
	"strings"
)

// LoopbackHostGate rejects requests whose Host header does not name a loopback
// host. DNS rebinding lets a page at evil.com point its own hostname at
// 127.0.0.1: the browser then considers its fetch same-origin, so the
// Sec-Fetch-Site gate passes — but the request still carries evil.com in Host,
// which is what this gate checks.
func LoopbackHostGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !LoopbackHost(r.Host) {
			http.Error(w, "refused: unknown host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// LoopbackHost reports whether a Host header value names this loopback server:
// 127.0.0.1, localhost, or [::1], each optionally with a port, case-insensitive.
// An empty value (an HTTP/1.0 request without a Host header) carries no
// hostname to forge.
func LoopbackHost(host string) bool {
	if host == "" {
		return true
	}
	if strings.HasPrefix(host, "[") {
		end := strings.Index(host, "]")
		return end != -1 && strings.EqualFold(host[:end+1], "[::1]")
	}
	if i := strings.LastIndex(host, ":"); i != -1 {
		host = host[:i]
	}
	return strings.EqualFold(host, "127.0.0.1") || strings.EqualFold(host, "localhost")
}

// SameSiteOnly refuses browser requests a page on another origin initiated
// before they reach next. It is for routes that act with the daemon's identity.
func SameSiteOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !SameSite(r) {
			http.Error(w, "cross-site requests are refused", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SameSite reports whether a request is same-origin, or not from a browser at
// all. A non-browser client sends no Sec-Fetch-Site and is allowed; the
// loopback bind plus the daemon token remain the trust boundary.
func SameSite(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin" || site == "none"
}

// PeerIsLoopback reports whether the request came from this machine. An
// unparseable peer address counts as remote.
func PeerIsLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
