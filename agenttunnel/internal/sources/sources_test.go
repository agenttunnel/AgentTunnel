package sources

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loopback lets a test reach its own httptest server; production keeps the public-only rule.
var loopback = Fetcher{AllowAddr: func(net.IP) bool { return true }}

func TestURLExtractsTheReadableText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Docs</title><style>p{}</style></head>
<body><script>secret()</script><h1>Cache API</h1><p>Use <b>Get</b> to read.</p><ul><li>one</li><li>two</li></ul></body></html>`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	path, err := loopback.URL(context.Background(), srv.URL+"/docs/cache", dir)
	if err != nil {
		t.Fatalf("URL: %v", err)
	}
	if filepath.Dir(path) != dir || !strings.HasSuffix(path, ".txt") {
		t.Fatalf("wrote %s, want a .txt in %s", path, dir)
	}
	got, _ := os.ReadFile(path)
	text := string(got)
	for _, want := range []string{"Cache API", "Use Get to read.", "one\ntwo"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "secret()") || strings.Contains(text, "p{}") {
		t.Errorf("script and style text leaked into the source:\n%s", text)
	}
}

func TestURLCutsBodiesAtTheCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("x", maxBody+1000)))
	}))
	defer srv.Close()
	path, err := loopback.URL(context.Background(), srv.URL, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if info.Size() > maxBody+256 {
		t.Fatalf("source is %d bytes, want it cut near %d", info.Size(), maxBody)
	}
}

func TestURLRefusesNonTextAndErrorPages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG"))
	}))
	defer srv.Close()
	if _, err := loopback.URL(context.Background(), srv.URL+"/missing", t.TempDir()); err == nil {
		t.Fatal("a 404 page was fetched")
	}
	if _, err := loopback.URL(context.Background(), srv.URL+"/pic", t.TempDir()); err == nil {
		t.Fatal("a binary image was fetched")
	}
}

func TestURLRefusesPrivateAddressesByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hi"))
	}))
	defer srv.Close()
	if _, err := (Fetcher{}).URL(context.Background(), srv.URL, t.TempDir()); err == nil {
		t.Fatal("a loopback server was fetched with the default guard")
	}
}

func TestPublicAddrRefusesLocalAndPrivateRanges(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "192.168.0.9", "172.16.5.5", "169.254.169.254", "fe80::1", "0.0.0.0", "224.0.0.1"} {
		if PublicAddr(net.ParseIP(ip)) {
			t.Errorf("%s counted as public", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !PublicAddr(net.ParseIP(ip)) {
			t.Errorf("%s refused", ip)
		}
	}
}

func TestURLRefusesOtherSchemes(t *testing.T) {
	for _, raw := range []string{"file:///etc/passwd", "ftp://example.com/x", "javascript:alert(1)", "https://"} {
		if _, err := (Fetcher{}).URL(context.Background(), raw, t.TempDir()); err == nil {
			t.Errorf("%q was accepted", raw)
		}
	}
}

func TestRepoAcceptsOnlyTheRemoteForms(t *testing.T) {
	for _, ref := range []string{"https://github.com/o/r.git", "ssh://git@host/o/r.git", "git@github.com:o/r.git"} {
		if err := checkRemote(ref); err != nil {
			t.Errorf("%q refused: %v", ref, err)
		}
	}
	for _, ref := range []string{"--upload-pack=touch x", "file:///tmp/r", "http://example.com/r.git", "ext::sh -c x", "r.git"} {
		if err := checkRemote(ref); err == nil {
			t.Errorf("%q accepted", ref)
		}
	}
}

func TestRepoPassesAFolderThroughAndRefusesAFile(t *testing.T) {
	dir := t.TempDir()
	got, err := (Fetcher{}).Repo(context.Background(), dir, t.TempDir())
	if err != nil || got != dir {
		t.Fatalf("Repo(folder) = %q, %v; want the folder itself", got, err)
	}
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (Fetcher{}).Repo(context.Background(), file, t.TempDir()); err == nil {
		t.Fatal("a file was accepted as a repository")
	}
}

func TestSlugIsFolderSafeAndBounded(t *testing.T) {
	if got := Slug("https://Example.com/Docs/API v2?x=1"); got != "example-com-docs-api-v2-x-1" {
		t.Fatalf("Slug = %q", got)
	}
	if got := Slug(strings.Repeat("a/", 100)); len(got) > 60 || strings.Contains(got, "/") {
		t.Fatalf("Slug = %q, want at most 60 safe characters", got)
	}
	if Slug("///") != "source" {
		t.Fatal("an empty slug needs a fallback name")
	}
}
