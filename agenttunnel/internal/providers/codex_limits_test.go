package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

const (
	testCodexToken   = "eyJ-codex-test-token"
	testCodexAccount = "acct-test-123"
)

func newTestCodexLimits(t *testing.T, handler http.HandlerFunc, creds func(context.Context) (codexCreds, error), now time.Time) *codexLimits {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &codexLimits{
		client:    srv.Client(),
		baseURL:   srv.URL,
		readCreds: creds,
		now:       func() time.Time { return now },
	}
}

func validCodexCreds(context.Context) (codexCreds, error) {
	return codexCreds{accessToken: testCodexToken, accountID: testCodexAccount}, nil
}

func TestCodexLimitsParsesWindows(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var gotAuth, gotAccount string
	c := newTestCodexLimits(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wham/usage" {
			http.NotFound(w, r)
			return
		}
		gotAuth, gotAccount = r.Header.Get("Authorization"), r.Header.Get("ChatGPT-Account-Id")
		w.Write([]byte(`{"plan_type":"plus","rate_limit":{"allowed":true,"limit_reached":false,
			"primary_window":{"used_percent":42,"limit_window_seconds":18000,"reset_after_seconds":600,"reset_at":1700000600},
			"secondary_window":{"used_percent":130,"limit_window_seconds":604800,"reset_after_seconds":3600,"reset_at":0}}}`))
	}, validCodexCreds, now)

	windows, reason := c.Fetch(context.Background())
	if reason != "" {
		t.Fatalf("reason = %q", reason)
	}
	if gotAuth != "Bearer "+testCodexToken || gotAccount != testCodexAccount {
		t.Fatalf("headers = %q, %q", gotAuth, gotAccount)
	}
	want := []contracts.LimitWindow{
		{ID: "five_hour", Label: "5-hour", UsedPercent: 42, ResetsAt: time.Unix(1_700_000_600, 0)},
		{ID: "weekly", Label: "Weekly", UsedPercent: 100, ResetsAt: now.Add(time.Hour)},
	}
	if len(windows) != len(want) {
		t.Fatalf("windows = %+v", windows)
	}
	for i := range want {
		if windows[i].ID != want[i].ID || windows[i].Label != want[i].Label ||
			windows[i].UsedPercent != want[i].UsedPercent || !windows[i].ResetsAt.Equal(want[i].ResetsAt) {
			t.Fatalf("window %d = %+v, want %+v", i, windows[i], want[i])
		}
	}
}

func TestCodexLimitsSkipsMissingWindows(t *testing.T) {
	c := newTestCodexLimits(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rate_limit":{"primary_window":{"used_percent":5,"limit_window_seconds":86400},"secondary_window":null}}`))
	}, validCodexCreds, time.Now())
	windows, reason := c.Fetch(context.Background())
	if reason != "" || len(windows) != 1 || windows[0].ID != "primary" || windows[0].Label != "1-day" {
		t.Fatalf("windows = %+v, reason = %q", windows, reason)
	}
}

func TestCodexLimitsReasons(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		creds  func(context.Context) (codexCreds, error)
		want   string
	}{
		{"no creds", 200, `{}`, func(context.Context) (codexCreds, error) { return codexCreds{}, errNoCodexCreds }, "not signed in to Codex"},
		{"api key", 200, `{}`, func(context.Context) (codexCreds, error) { return codexCreds{apiKeyOnly: true}, nil }, "API key"},
		{"unauthorized", 401, `{"detail":"` + testCodexToken + `"}`, validCodexCreds, "run codex to refresh it"},
		{"rate limited", 429, ``, validCodexCreds, "rate limited"},
		{"server error", 500, testCodexToken, validCodexCreds, "Codex usage unavailable"},
		{"bad body", 200, `not json ` + testCodexToken, validCodexCreds, "not recognized"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestCodexLimits(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}, tc.creds, time.Now())
			windows, reason := c.Fetch(context.Background())
			if windows != nil || !strings.Contains(reason, tc.want) {
				t.Fatalf("windows = %+v, reason = %q, want %q", windows, reason, tc.want)
			}
			if strings.Contains(reason, testCodexToken) || strings.Contains(reason, testCodexAccount) {
				t.Fatalf("reason leaked credentials: %q", reason)
			}
		})
	}
}

func TestParseCodexCreds(t *testing.T) {
	creds, err := parseCodexCreds([]byte(`{"OPENAI_API_KEY":null,"tokens":{"id_token":"x","access_token":" tok ","refresh_token":"r","account_id":"acc"},"last_refresh":"2026-01-01T00:00:00Z"}`))
	if err != nil || creds.accessToken != "tok" || creds.accountID != "acc" || creds.apiKeyOnly {
		t.Fatalf("chatgpt creds = %+v, %v", creds, err)
	}
	creds, err = parseCodexCreds([]byte(`{"OPENAI_API_KEY":"sk-test","tokens":null}`))
	if err != nil || !creds.apiKeyOnly {
		t.Fatalf("api key creds = %+v, %v", creds, err)
	}
	for _, raw := range []string{`{}`, `{"tokens":{"access_token":""}}`, `not json`} {
		if _, err := parseCodexCreds([]byte(raw)); err == nil {
			t.Fatalf("parseCodexCreds(%s) succeeded", raw)
		}
	}
}

func TestReadCodexCredsHonorsCodexHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"tokens":{"access_token":"home-tok","account_id":"a"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	creds, err := readCodexCreds(context.Background())
	if err != nil || creds.accessToken != "home-tok" {
		t.Fatalf("creds = %+v, %v", creds, err)
	}
}
