package models

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

type fakeDiscoverer struct {
	found []string
	err   error
}

func (f fakeDiscoverer) Discover(context.Context) ([]string, error) { return f.found, f.err }

func has(list []string, want string) bool {
	for _, m := range list {
		if m == want {
			return true
		}
	}
	return false
}

func TestServiceMergesDiscoveredAndCustom(t *testing.T) {
	reg := providers.NewRegistry()
	reg.RegisterDiscoverer(contracts.HarnessClaude, fakeDiscoverer{found: []string{"discovered-1", "shared-1"}})
	svc := NewService(reg, settings.New(""))

	svc.Add(contracts.HarnessClaude, "my-custom-model")
	svc.Add(contracts.HarnessClaude, "shared-1")
	list := svc.Refresh(context.Background(), contracts.HarnessClaude)

	if !has(list, "discovered-1") || !has(list, "my-custom-model") {
		t.Fatalf("merged list missing entries: %v", list)
	}

	seen := map[string]bool{}
	for _, m := range list {
		if seen[m] {
			t.Fatalf("duplicate %q in %v", m, list)
		}
		seen[m] = true
	}
}

// Nothing is hardcoded: a harness with no discoverer lists only what the user
// added, so the dropdown never offers a model the CLI did not report.
func TestServiceHasNoModelsWithoutDiscoveryOrCustom(t *testing.T) {
	svc := NewService(providers.NewRegistry(), settings.New(""))
	if got := svc.Refresh(context.Background(), contracts.HarnessClaude); len(got) != 0 {
		t.Fatalf("expected no models, got %v", got)
	}
}

// A refresh replaces the discovered list, so models the CLI no longer reports
// drop out of the dropdown.
func TestServiceRefreshReplacesDiscoveredList(t *testing.T) {
	reg := providers.NewRegistry()
	d := &swappableDiscoverer{found: []string{"old-model"}}
	reg.RegisterDiscoverer(contracts.HarnessOpenCode, d)
	svc := NewService(reg, settings.New(""))

	svc.Refresh(context.Background(), contracts.HarnessOpenCode)
	d.found = []string{"new-model"}
	list := svc.Refresh(context.Background(), contracts.HarnessOpenCode)

	if has(list, "old-model") || !has(list, "new-model") {
		t.Fatalf("refresh kept a stale model: %v", list)
	}
}

func TestServiceRecordsDiscoveryError(t *testing.T) {
	reg := providers.NewRegistry()
	reg.RegisterDiscoverer(contracts.HarnessClaude, fakeDiscoverer{err: context.DeadlineExceeded})
	svc := NewService(reg, settings.New(""))

	svc.Refresh(context.Background(), contracts.HarnessClaude)
	if svc.LastError(contracts.HarnessClaude) == "" {
		t.Fatal("expected a recorded discovery error")
	}
}

func TestServicePreservesProviderPrefixedSlugs(t *testing.T) {
	// Discovered slugs keep their provider prefix so the UI can group by it.
	reg := providers.NewRegistry()
	reg.RegisterDiscoverer(contracts.HarnessOpenCode, fakeDiscoverer{found: []string{"opencode-go/deepseek-v4-flash"}})
	svc := NewService(reg, settings.New(""))

	list := svc.Refresh(context.Background(), contracts.HarnessOpenCode)
	if !has(list, "opencode-go/deepseek-v4-flash") {
		t.Fatalf("expected a prefixed slug in %v", list)
	}
}

// A harness with no listing command (claude, codex) gets its list from the
// catalog, after discovery and custom models. A harness with discovery
// (opencode) gets nothing from the catalog, so its picker stays exactly
// what its CLI reported.
func TestServiceCatalogFillsHarnessesWithoutDiscovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{
		  "anthropic": {"models": {"claude-sonnet-5": {"id": "claude-sonnet-5", "cost": {"input": 2, "output": 10}}}},
		  "openai": {"models": {"gpt-5.6-sol": {"id": "gpt-5.6-sol", "cost": {"input": 2, "output": 10}}}}
		}`))
	}))
	t.Cleanup(srv.Close)

	catalog := providers.NewModelCatalogProviderForTest(srv.URL)
	svc := NewService(providers.NewRegistry(), settings.New("")).WithCatalog(catalog)
	ctx := context.Background()

	svc.Add(contracts.HarnessCodex, "my-custom-model")
	codex := svc.Refresh(ctx, contracts.HarnessCodex)
	if !has(codex, "openai/gpt-5.6-sol") || !has(codex, "my-custom-model") {
		t.Fatalf("codex list = %v, want the catalog slug after custom models", codex)
	}
	if len(codex) != 2 || codex[0] != "my-custom-model" {
		t.Fatalf("codex list order = %v, want custom first, catalog second", codex)
	}

	claude := svc.Refresh(ctx, contracts.HarnessClaude)
	if !has(claude, "anthropic/claude-sonnet-5") {
		t.Fatalf("claude list = %v, want the anthropic catalog slug", claude)
	}

	if got := svc.Refresh(ctx, contracts.HarnessOpenCode); len(got) != 0 {
		t.Fatalf("opencode list = %v, want empty: discovery owns it", got)
	}
}

// swappableDiscoverer reports whatever found currently holds.
type swappableDiscoverer struct{ found []string }

func (s *swappableDiscoverer) Discover(context.Context) ([]string, error) { return s.found, nil }
