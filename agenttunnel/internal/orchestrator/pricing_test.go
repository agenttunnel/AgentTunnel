package orchestrator

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// newPricedHarness is newHarness with a catalog attached, so usage the
// fake CLI reports at $0 gets priced from the fixture catalog.
func newPricedHarness(t *testing.T, script string) (*Runner, *domain.Engine, context.Context) {
	t.Helper()
	r, eng, ctx := newHarness(t, script)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{
		  "openai": {"models": {"gpt-priced": {"id": "gpt-priced",
		    "cost": {"input": 2, "output": 10, "cache_read": 0.5}}}}
		}`))
	}))
	t.Cleanup(srv.Close)
	r.catalog = providers.NewModelCatalogProviderForTest(srv.URL)
	return r, eng, ctx
}

// runPricedTurn runs one solo turn on the fixture model and returns the
// thread's ledgered usage.
func runPricedTurn(t *testing.T, r *Runner, eng *domain.Engine, ctx context.Context) contracts.TokenUsage {
	t.Helper()
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "openai/gpt-priced"})
	beginTurn(t, eng, ctx, "turn", "do the thing")
	if err := New(r).RunTurn(ctx, "t1", "do the thing"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	return r.Ledger().Total()
}

// A harness that reports usage with no cost (codex does exactly this)
// prices from the catalog instead of reading $0.0000 all the way up. The
// assertion is on the price per token, so it holds however many passes
// the turn makes: every ledgered token must carry the catalog price.
func TestRunnerPricesZeroCostUsageFromCatalog(t *testing.T) {
	script := `printf '{"type":"text","text":"done"}\n'
printf '{"usage":{"input_tokens":1000000,"output_tokens":500000,"cache_read":2000000}}\n'`
	r, eng, ctx := newPricedHarness(t, script)

	got := runPricedTurn(t, r, eng, ctx)
	if got.InputTokens == 0 || got.OutputTokens == 0 || got.CachedTokens == 0 {
		t.Fatalf("ledger tokens = %+v, want all three kinds recorded", got)
	}
	want := (float64(got.InputTokens)*2 + float64(got.OutputTokens)*10 + float64(got.CachedTokens)*0.5) / 1e6
	if got.CostUSD != want {
		t.Fatalf("priced cost = %v, want %v (ledger %+v)", got.CostUSD, want, got)
	}
}

// A cost the harness did report is authoritative: the catalog must not
// recompute (and thereby double-count or contradict) it.
func TestRunnerKeepsReportedCost(t *testing.T) {
	script := `printf '{"type":"text","text":"done"}\n'
printf '{"usage":{"input_tokens":1000000,"output_tokens":500000,"cost_usd":0.42}}\n'`
	r, eng, ctx := newPricedHarness(t, script)

	got := runPricedTurn(t, r, eng, ctx)
	// Whatever the pass count, the ledger holds the reported $0.42 per
	// frame and nothing the catalog computed: pricing the same tokens
	// from the catalog would read $7 per frame instead.
	if got.CostUSD == 0 || got.CostUSD != float64(got.InputTokens)/1_000_000*0.42 {
		t.Fatalf("reported cost = %v, want the reported sum untouched (ledger %+v)", got.CostUSD, got)
	}
}
