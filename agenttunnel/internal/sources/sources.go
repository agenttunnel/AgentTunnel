// Package sources brings a workflow's url and repo context into a thread's
// folder before its first turn: a page becomes its text, a repository is
// cloned shallowly. The daemon does the fetching so agents never need network
// access just to read a source.
package sources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html"
)

// Limits on what a fetch may bring in.
const (
	fetchTimeout = 20 * time.Second
	maxBody      = 2 << 20
	maxRedirects = 5
	cloneTimeout = 5 * time.Minute
)

// Fetcher fetches sources. The zero value fetches only public addresses, which
// is what the daemon uses. AllowAddr is for tests that need a loopback server;
// nil keeps the public-only rule.
type Fetcher struct {
	AllowAddr func(ip net.IP) bool
}

// PublicAddr reports whether a fetch may contact ip: not loopback, private,
// link-local, multicast or unspecified.
func PublicAddr(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified())
}

func (f Fetcher) allowed(ip net.IP) bool {
	if f.AllowAddr != nil {
		return f.AllowAddr(ip)
	}
	return PublicAddr(ip)
}

// URL downloads an http or https page into dir as <slug>.txt, with the text of
// its body. The check runs on every connection, so a redirect cannot reach a
// private address either. Bodies are cut at 2 MiB.
func (f Fetcher) URL(ctx context.Context, raw, dir string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%q is not an http or https address", raw)
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "text/html, text/plain;q=0.9, */*;q=0.1")
	resp, err := f.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("the page answered %s", resp.Status)
	}
	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	if ctype != "" && !(strings.HasPrefix(ctype, "text/") || strings.Contains(ctype, "json") || strings.Contains(ctype, "xml")) {
		return "", fmt.Errorf("the page is %s, not text", ctype)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", err
	}
	text := string(body)
	if strings.Contains(ctype, "html") || looksLikeHTML(body) {
		text, err = htmlText(body)
		if err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	out := filepath.Join(dir, Slug(raw)+".txt")
	if err := os.WriteFile(out, []byte("Source: "+u.String()+"\n\n"+text+"\n"), 0o644); err != nil {
		return "", err
	}
	return out, nil
}

func (f Fetcher) client() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || !f.allowed(ip) {
			return fmt.Errorf("%s is not a public address", host)
		}
		return nil
	}}
	return &http.Client{
		Timeout: fetchTimeout,
		// No proxy: a proxy would dial for us and skip the address check.
		Transport: &http.Transport{DialContext: dialer.DialContext},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// Repo returns where a repository source lives. An absolute path to a directory
// is used as it is. A remote is cloned shallowly into dir/<slug>. Only https,
// ssh and git@ remotes are cloned; file transport is refused.
func (f Fetcher) Repo(ctx context.Context, ref, dir string) (string, error) {
	if filepath.IsAbs(ref) {
		info, err := os.Stat(ref)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%s is not a folder", ref)
		}
		return ref, nil
	}
	if err := checkRemote(ref); err != nil {
		return "", err
	}
	target := filepath.Join(dir, Slug(ref))
	if err := os.RemoveAll(target); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, cloneTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git",
		"-c", "protocol.file.allow=never",
		"clone", "--depth", "1", "--single-branch", "--", ref, target)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git clone %s: %v: %s", ref, err, strings.TrimSpace(string(out)))
	}
	return target, nil
}

// checkRemote accepts the remote forms a clone may use.
func checkRemote(ref string) error {
	switch {
	case strings.HasPrefix(ref, "-"):
		return fmt.Errorf("%q is not a repository", ref)
	case strings.HasPrefix(ref, "git@"):
		return nil
	case strings.HasPrefix(ref, "https://"), strings.HasPrefix(ref, "ssh://"):
		if u, err := url.Parse(ref); err != nil || u.Host == "" {
			return fmt.Errorf("%q is not a repository address", ref)
		}
		return nil
	}
	return fmt.Errorf("%q is neither a local folder nor an https, ssh or git@ repository", ref)
}

// Path is where a source's material sits once fetched: the file for a url, the
// clone for a repo, or the folder itself for a local one. dir is the thread's
// sources folder.
func Path(kind, ref, dir string) string {
	switch {
	case kind == "url":
		return filepath.Join(dir, Slug(ref)+".txt")
	case kind == "repo" && filepath.IsAbs(ref):
		return ref
	case kind == "repo":
		return filepath.Join(dir, Slug(ref))
	}
	return ""
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Slug turns a URL or repo address into a short folder-safe name.
func Slug(ref string) string {
	s := strings.ToLower(ref)
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	s = strings.Trim(slugRe.ReplaceAllString(s, "-"), "-")
	if len(s) > 60 {
		s = strings.Trim(s[:60], "-")
	}
	if s == "" {
		return "source"
	}
	return s
}

func looksLikeHTML(body []byte) bool {
	head := strings.ToLower(strings.TrimLeft(string(body[:min(len(body), 512)]), " \t\r\n"))
	return strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html")
}

// skipped elements carry no readable text.
var skipped = map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "head": true, "svg": true}

// block elements start a new line in the extracted text.
var block = map[string]bool{
	"p": true, "div": true, "br": true, "li": true, "tr": true, "section": true, "article": true,
	"header": true, "footer": true, "pre": true, "blockquote": true, "table": true, "ul": true, "ol": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
}

// htmlText returns a page's readable text, one non-empty line per block.
func htmlText(body []byte) (string, error) {
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if skipped[n.Data] {
				return
			}
			if block[n.Data] {
				b.WriteString("\n")
			}
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && block[n.Data] {
			b.WriteString("\n")
		}
	}
	walk(doc)
	var lines []string
	for _, line := range strings.Split(b.String(), "\n") {
		if t := strings.Join(strings.Fields(line), " "); t != "" {
			lines = append(lines, t)
		}
	}
	return strings.Join(lines, "\n"), nil
}
