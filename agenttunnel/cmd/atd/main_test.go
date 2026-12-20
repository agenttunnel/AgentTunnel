package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsLoopbackListener(t *testing.T) {
	cases := []struct {
		name string
		addr string
		want bool
	}{
		{"ipv4 loopback", "127.0.0.1:0", true},
		{"ipv6 loopback", "[::1]:0", true},
		{"all interfaces ipv4", "0.0.0.0:0", false},
		{"all interfaces ipv6", "[::]:0", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", tc.addr)
			if err != nil {
				t.Skipf("cannot listen on %s here: %v", tc.addr, err)
			}
			defer ln.Close()
			if got := isLoopbackListener(ln); got != tc.want {
				t.Fatalf("isLoopbackListener(%s) = %v, want %v", ln.Addr(), got, tc.want)
			}
		})
	}
}

func TestStableTokenPersists(t *testing.T) {
	dir := t.TempDir()
	first := stableToken(dir)
	if len(first) != 32 {
		t.Fatalf("token len = %d, want 32", len(first))
	}
	// A second start in the same state dir reuses the token.
	if got := stableToken(dir); got != first {
		t.Fatalf("stableToken changed across starts: %q then %q", first, got)
	}
	// The file holds the token, 0600.
	data, err := os.ReadFile(filepath.Join(dir, tokenFileName))
	if err != nil {
		t.Fatalf("read token file: %v", err)
	}
	if strings.TrimSpace(string(data)) != first {
		t.Fatalf("token file holds %q, want %q", string(data), first)
	}
	info, err := os.Stat(filepath.Join(dir, tokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("token file perm = %o, want 600", perm)
	}
}

func TestStableTokenReuseAndRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, tokenFileName)
	// A pre-existing token (with trailing whitespace) is reused as-is.
	if err := os.WriteFile(path, []byte("saved-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := stableToken(dir); got != "saved-token" {
		t.Fatalf("stableToken = %q, want the saved token", got)
	}
	// Deleting the file rotates the token.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	next := stableToken(dir)
	if next == "saved-token" || next == "" {
		t.Fatalf("rotated token = %q, want a fresh one", next)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("rotation should rewrite the file: %v", err)
	}
}
