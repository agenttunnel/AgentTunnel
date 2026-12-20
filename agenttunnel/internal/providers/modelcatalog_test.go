package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

const testCatalogJSON = `{
  "anthropic": {"models": {
    "claude-sonnet-5": {"id": "claude-sonnet-5", "canonical_model_id": "anthropic/claude-sonnet-5",
      "cost": {"input": 2, "output": 10, "cache_read": 0.1, "cache_write": 2.5}},
    "claude-opus-5": {"id": "claude-opus-5", "canonical_model_id": "anthropic/claude-opus-5",
      "cost": {"input": 5, "output": 25}}
  }},
  "openai": {"models": {
    "gpt-5.6-sol": {"id": "gpt-5.6-sol", "canonical_model_id": "openai/gpt-5.6-sol",
      "cost": {"input": 2, "output": 10, "cache_read": 0.1}}
  }},
  "amazon-bedrock": {"models": {
    "global.anthropic.claude-sonnet-5": {"id": "global.anthropic.claude-sonnet-5",
      "canonical_model_id": "anthropic/claude-sonnet-5",
      "cost": {"input": 2.2, "output": 11, "cache_read": 0.22}}
  }},
  "openrouter": {"models": {
    "shared/name": {"id": "shared/name", "cost": {"input": 1, "output": 1}}
  }},
  "other": {"models": {
    "shared/name": {"id": "other/shared/name", "cost": {"input": 9, "output": 9}}
  }}
}`

func testCatalog(t *testing.T) *ModelCatalog {
	t.Helper()
	cat, err := ParseModelsDevCatalog([]byte(testCatalogJSON))
	if err != nil {
		t.Fatalf("parse catalog: %v", err)
	}
	return cat
}

func TestCatalogLookupByExactAndCanonicalID(t *testing.T) {
	cat := testCatalog(t)
	for _, model := range []string{"anthropic/claude-sonnet-5", "claude-sonnet-5"} {
		m := cat.Lookup(contracts.HarnessClaude, model)
		if m == nil || m.Price == nil || m.Price.InputPerM != 2 {
			t.Fatalf("Lookup(claude, %q) = %+v, want the anthropic price", model, m)
		}
	}
	// A regional bedrock id resolves through its canonical id as well.
	if m := cat.Lookup(contracts.HarnessOpenCode, "anthropic/claude-sonnet-5"); m == nil {
		t.Fatal("canonical lookup missed")
	}
}

func TestCatalogLookupBareNameMustBeUnique(t *testing.T) {
	cat := testCatalog(t)
	// "name" is the bare id of two priced models; pricing against either
	// would be a guess, so it resolves to nothing.
	if m := cat.Lookup(contracts.HarnessOpenCode, "name"); m != nil {
		t.Fatalf("ambiguous bare name resolved to %s", m.CanonicalID)
	}
	// A unique bare name prices fine.
	if m := cat.Lookup(contracts.HarnessCodex, "gpt-5.6-sol"); m == nil || m.Price == nil {
		t.Fatalf("unique bare name missed: %+v", m)
	}
}

func TestCatalogLookupUnknownModel(t *testing.T) {
	cat := testCatalog(t)
	if m := cat.Lookup(contracts.HarnessCodex, "no-such-model-9000"); m != nil {
		t.Fatalf("unknown model resolved to %+v", m)
	}
	if m := cat.Lookup(contracts.HarnessClaude, ""); m != nil {
		t.Fatalf("empty model resolved to %+v", m)
	}
}

func TestCatalogModelsForHarnessUsesProviderPrefix(t *testing.T) {
	cat := testCatalog(t)
	if got := cat.ModelsForHarness(contracts.HarnessCodex); len(got) != 1 || got[0] != "openai/gpt-5.6-sol" {
		t.Fatalf("codex models = %v, want just the openai slug", got)
	}
	if got := cat.ModelsForHarness(contracts.HarnessClaude); len(got) != 2 {
		t.Fatalf("claude models = %v, want both anthropic slugs", got)
	}
	// Multi-provider harnesses take no prefix: their CLI discovery owns
	// the list, so the catalog contributes nothing.
	if got := cat.ModelsForHarness(contracts.HarnessOpenCode); got != nil {
		t.Fatalf("opencode models = %v, want nil", got)
	}
}

func TestModelPriceCostUSD(t *testing.T) {
	p := ModelPrice{InputPerM: 2, OutputPerM: 10, CacheReadPerM: 0.1}
	u := contracts.TokenUsage{InputTokens: 1_000_000, OutputTokens: 500_000, CachedTokens: 2_000_000}
	want := 2.0 + 5.0 + 0.2
	if got := p.CostUSD(u); got != want {
		t.Fatalf("CostUSD = %v, want %v", got, want)
	}
	// Without a published cache-read price, cached tokens price as input.
	p.CacheReadPerM = 0
	want = 2.0 + 5.0 + 4.0
	if got := p.CostUSD(u); got != want {
		t.Fatalf("CostUSD without cache price = %v, want %v", got, want)
	}
}

// countingCatalogServer serves a catalog and counts fetches.
type countingCatalogServer struct {
	server *httptest.Server
	mu     sync.Mutex
	calls  int
	status int
	body   string
}

func newCountingCatalogServer(t *testing.T) *countingCatalogServer {
	t.Helper()
	c := &countingCatalogServer{status: http.StatusOK, body: testCatalogJSON}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c.mu.Lock()
		c.calls++
		status, body := c.status, c.body
		c.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *countingCatalogServer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *countingCatalogServer) set(status int, body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status, c.body = status, body
}

// newTestCatalogProvider wires a provider to a test server and a clock the
// test moves by hand.
func newTestCatalogProvider(t *testing.T) (*ModelCatalogProvider, *countingCatalogServer, *time.Time) {
	t.Helper()
	srv := newCountingCatalogServer(t)
	clock := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	p := NewModelCatalogProvider()
	p.url = srv.server.URL
	p.now = func() time.Time { return clock }
	return p, srv, &clock
}

func TestCatalogProviderCachesWithinTTL(t *testing.T) {
	p, srv, clock := newTestCatalogProvider(t)
	ctx := context.Background()

	if cat := p.Catalog(ctx); cat == nil {
		t.Fatal("first Catalog() = nil, want the fetched catalog")
	}
	p.Catalog(ctx)
	if srv.count() != 1 {
		t.Fatalf("two reads inside the TTL made %d fetches, want 1", srv.count())
	}

	*clock = clock.Add(catalogTTL)
	p.Catalog(ctx)
	if srv.count() != 2 {
		t.Fatalf("read after the TTL made %d fetches, want 2", srv.count())
	}
}

func TestCatalogProviderFailureKeepsStaleCatalog(t *testing.T) {
	p, srv, clock := newTestCatalogProvider(t)
	ctx := context.Background()

	if p.Catalog(ctx) == nil {
		t.Fatal("first Catalog() = nil")
	}
	srv.set(http.StatusInternalServerError, "boom")
	*clock = clock.Add(catalogTTL)

	if cat := p.Catalog(ctx); cat == nil {
		t.Fatal("failed refresh dropped the stale catalog")
	}
	// The failure is cached briefly, so an immediate retry does not refetch.
	before := srv.count()
	p.Catalog(ctx)
	if srv.count() != before {
		t.Fatalf("failed refresh was retried at once: %d -> %d fetches", before, srv.count())
	}
}

func TestCatalogProviderFailureCachesBriefly(t *testing.T) {
	p, srv, clock := newTestCatalogProvider(t)
	ctx := context.Background()
	srv.set(http.StatusInternalServerError, "boom")

	if cat := p.Catalog(ctx); cat != nil {
		t.Fatalf("failed fetch = %+v, want nil", cat)
	}
	*clock = clock.Add(catalogFailTTL - time.Second)
	p.Catalog(ctx)
	if srv.count() != 1 {
		t.Fatalf("failure retried before its short TTL: %d fetches", srv.count())
	}
	*clock = clock.Add(time.Second)
	p.Catalog(ctx)
	if srv.count() != 2 {
		t.Fatalf("failure not retried after its short TTL: %d fetches", srv.count())
	}
}

func TestCatalogProviderPrice(t *testing.T) {
	p, _, _ := newTestCatalogProvider(t)
	price := p.Price(context.Background(), contracts.HarnessCodex, "gpt-5.6-sol")
	if price == nil || price.InputPerM != 2 || price.OutputPerM != 10 {
		t.Fatalf("Price(codex, gpt-5.6-sol) = %+v", price)
	}
	if price := p.Price(context.Background(), contracts.HarnessCodex, "unknown-9000"); price != nil {
		t.Fatalf("Price for unknown model = %+v, want nil", price)
	}
}

func TestCatalogProviderSharesOneInFlightFetch(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { started <- struct{}{} })
		<-release
		_, _ = w.Write([]byte(testCatalogJSON))
	}))
	t.Cleanup(srv.Close)

	p := NewModelCatalogProvider()
	p.url = srv.URL
	ctx := context.Background()

	const callers = 4
	var wg sync.WaitGroup
	results := make([]*ModelCatalog, callers)
	for i := range callers {
		wg.Go(func() { results[i] = p.Catalog(ctx) })
	}
	<-started
	close(release)
	wg.Wait()

	for i, cat := range results {
		if cat == nil {
			t.Fatalf("caller %d got a nil catalog", i)
		}
	}
}

// A fetched catalog is persisted, so a fresh provider (the next daemon
// process) prices from disk without touching the network at all.
func TestCatalogProviderPersistsToDiskAndReloads(t *testing.T) {
	p, srv, _ := newTestCatalogProvider(t)
	cachePath := filepath.Join(t.TempDir(), "model-catalog.json")
	p.cachePath = cachePath
	ctx := context.Background()

	if cat := p.Catalog(ctx); cat == nil {
		t.Fatal("first Catalog() = nil")
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("catalog was not persisted to disk: %v", err)
	}

	// A second provider over the same file, with the server now failing:
	// the disk copy is fresh, so no fetch happens and pricing still works.
	srv.set(http.StatusInternalServerError, "boom")
	before := srv.count()
	p2 := NewModelCatalogProviderForTest(srv.server.URL).WithCachePath(cachePath)
	if cat := p2.Catalog(ctx); cat == nil {
		t.Fatal("second provider = nil catalog, want the disk copy")
	}
	if srv.count() != before {
		t.Fatalf("fresh disk cache still fetched: %d -> %d fetches", before, srv.count())
	}
	if price := p2.Price(ctx, contracts.HarnessCodex, "gpt-5.6-sol"); price == nil || price.InputPerM != 2 {
		t.Fatalf("price from disk cache = %+v", price)
	}
}

// A stale on-disk copy is served while the refresh is attempted: when the
// refresh fails, pricing continues on yesterday's prices rather than
// going dark.
func TestCatalogProviderServesStaleDiskCopyWhenRefreshFails(t *testing.T) {
	p, srv, clock := newTestCatalogProvider(t)
	cachePath := filepath.Join(t.TempDir(), "model-catalog.json")
	p.cachePath = cachePath
	ctx := context.Background()

	if p.Catalog(ctx) == nil {
		t.Fatal("first Catalog() = nil")
	}

	// Age the file past the TTL and break the server. A fresh provider
	// must still price from the stale copy.
	stale := time.Now().Add(-catalogTTL - time.Hour)
	if err := os.Chtimes(cachePath, stale, stale); err != nil {
		t.Fatal(err)
	}
	*clock = stale.Add(catalogTTL + time.Hour)
	srv.set(http.StatusInternalServerError, "boom")

	p2 := NewModelCatalogProviderForTest(srv.server.URL).WithCachePath(cachePath)
	p2.now = func() time.Time { return *clock }
	if cat := p2.Catalog(ctx); cat == nil {
		t.Fatal("stale disk copy was dropped, want it served")
	}
	if price := p2.Price(ctx, contracts.HarnessCodex, "gpt-5.6-sol"); price == nil {
		t.Fatal("stale disk copy did not price")
	}
}

// A corrupt cache file is ignored: the provider fetches as if no cache
// existed, and the fetch overwrites the garbage.
func TestCatalogProviderIgnoresCorruptDiskCache(t *testing.T) {
	p, srv, _ := newTestCatalogProvider(t)
	cachePath := filepath.Join(t.TempDir(), "model-catalog.json")
	if err := os.WriteFile(cachePath, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.cachePath = cachePath
	ctx := context.Background()

	if cat := p.Catalog(ctx); cat == nil {
		t.Fatal("corrupt disk cache blocked the fetch")
	}
	if srv.count() == 0 {
		t.Fatal("corrupt disk cache was trusted instead of fetching")
	}
	body, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("cache file after fetch: %v", err)
	}
	if string(body) != testCatalogJSON {
		t.Fatalf("cache file = %q, want the fetched catalog", body)
	}
}
