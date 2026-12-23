package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// codexLimits reads Codex subscription usage from the same ChatGPT backend
// endpoint the Codex CLI's /status view uses. It only reads the access token
// the local Codex install already stored; it never refreshes it, because
// running `codex` does that.
type codexLimits struct {
	client    *http.Client
	baseURL   string
	readCreds func(ctx context.Context) (codexCreds, error)
	now       func() time.Time
}

type codexCreds struct {
	accessToken string
	accountID   string
	// apiKeyOnly is true when Codex is signed in with an OpenAI API key,
	// which has no plan windows to report.
	apiKeyOnly bool
}

var errNoCodexCreds = errors.New("no codex credentials")

// NewCodexLimits returns the Codex subscription usage fetcher.
func NewCodexLimits() LimitsFetcher {
	return &codexLimits{
		client:    &http.Client{Timeout: 5 * time.Second},
		baseURL:   "https://chatgpt.com/backend-api",
		readCreds: readCodexCreds,
		now:       time.Now,
	}
}

func (c *codexLimits) Harness() contracts.Harness { return contracts.HarnessCodex }

// Fetch returns the windows, or a generic reason. Errors never include the
// token, the account id, or response bodies.
func (c *codexLimits) Fetch(ctx context.Context) ([]contracts.LimitWindow, string) {
	creds, err := c.readCreds(ctx)
	if err != nil {
		return nil, "not signed in to Codex"
	}
	if creds.apiKeyOnly {
		return nil, "Codex uses an API key; plan limits need a ChatGPT sign-in"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/wham/usage", nil)
	if err != nil {
		return nil, "Codex usage unavailable"
	}
	req.Header.Set("Authorization", "Bearer "+creds.accessToken)
	if creds.accountID != "" {
		req.Header.Set("ChatGPT-Account-Id", creds.accountID)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, "Codex usage unavailable"
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, "Codex rejected the sign-in; run codex to refresh it"
	case http.StatusTooManyRequests:
		return nil, "Codex usage is rate limited"
	default:
		return nil, "Codex usage unavailable"
	}

	var body codexUsageBody
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, "Codex usage response was not recognized"
	}
	return body.windows(c.now()), ""
}

// readCodexCreds reads auth.json under CODEX_HOME, then, on macOS, the
// keychain entry Codex writes when cli_auth_credentials_store is "keyring".
func readCodexCreds(ctx context.Context) (codexCreds, error) {
	if raw, err := os.ReadFile(codexAuthPath()); err == nil {
		return parseCodexCreds(raw)
	}
	if runtime.GOOS == "darwin" {
		if raw, err := codexKeychainCreds(ctx); err == nil {
			return parseCodexCreds(raw)
		}
	}
	return codexCreds{}, errNoCodexCreds
}

// codexKeychainCreds reads the auth JSON from the macOS keychain. The read
// runs only when usage is asked for, never at daemon boot.
func codexKeychainCreds(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "security", "find-generic-password", "-s", "Codex Auth", "-w").Output()
}

func codexAuthPath() string {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".codex")
	}
	return filepath.Join(dir, "auth.json")
}

// parseCodexCreds keeps only the access token and account id. The decode
// error is dropped on purpose: it could quote part of the input.
func parseCodexCreds(raw []byte) (codexCreds, error) {
	var f struct {
		APIKey *string `json:"OPENAI_API_KEY"`
		Tokens *struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return codexCreds{}, errNoCodexCreds
	}
	if f.Tokens != nil {
		if tok := strings.TrimSpace(f.Tokens.AccessToken); tok != "" {
			return codexCreds{accessToken: tok, accountID: strings.TrimSpace(f.Tokens.AccountID)}, nil
		}
	}
	if f.APIKey != nil && strings.TrimSpace(*f.APIKey) != "" {
		return codexCreds{apiKeyOnly: true}, nil
	}
	return codexCreds{}, errNoCodexCreds
}

// codexUsageBody is the subset of the /wham/usage response the desktop shows.
// The primary window is the short rolling limit, the secondary the weekly
// one; either is null when the plan does not have it.
type codexUsageBody struct {
	RateLimit *struct {
		Primary   *codexUsageWindow `json:"primary_window"`
		Secondary *codexUsageWindow `json:"secondary_window"`
	} `json:"rate_limit"`
}

type codexUsageWindow struct {
	UsedPercent       float64 `json:"used_percent"`
	LimitWindowSecs   int64   `json:"limit_window_seconds"`
	ResetAfterSeconds int64   `json:"reset_after_seconds"`
	ResetAt           int64   `json:"reset_at"`
}

func (b codexUsageBody) windows(now time.Time) []contracts.LimitWindow {
	if b.RateLimit == nil {
		return nil
	}
	var out []contracts.LimitWindow
	add := func(fallbackID string, w *codexUsageWindow) {
		if w == nil {
			return
		}
		id, label := codexWindowName(fallbackID, w.LimitWindowSecs)
		lw := contracts.LimitWindow{ID: id, Label: label, UsedPercent: min(max(w.UsedPercent, 0), 100)}
		switch {
		case w.ResetAt > 0:
			lw.ResetsAt = time.Unix(w.ResetAt, 0)
		case w.ResetAfterSeconds > 0:
			lw.ResetsAt = now.Add(time.Duration(w.ResetAfterSeconds) * time.Second)
		}
		out = append(out, lw)
	}
	add("primary", b.RateLimit.Primary)
	add("secondary", b.RateLimit.Secondary)
	return out
}

// codexWindowName names a window by its length, so the 5-hour and weekly
// windows share ids with the other harnesses. Other lengths keep the
// fallback id and are labelled by duration.
func codexWindowName(fallbackID string, secs int64) (id, label string) {
	const hour, day = 3600, 24 * 3600
	switch {
	case secs == 5*hour:
		return "five_hour", "5-hour"
	case secs == 7*day:
		return "weekly", "Weekly"
	case secs > 0 && secs%day == 0:
		return fallbackID, fmt.Sprintf("%d-day", secs/day)
	case secs > 0 && secs%hour == 0:
		return fallbackID, fmt.Sprintf("%d-hour", secs/hour)
	case fallbackID == "primary":
		return fallbackID, "Primary"
	default:
		return fallbackID, "Secondary"
	}
}
