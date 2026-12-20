package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// ModelsDevURL is the public model/pricing catalog AgentTunnel prices
// zero-cost usage against. It needs no key.
const ModelsDevURL = "https://models.dev/api.json"

const (
	// catalogTTL is how long a successful catalog read is reused.
	catalogTTL = 24 * time.Hour
	// catalogFailTTL is how long a failed read is reused, so an offline
	// daemon does not refetch on every usage event.
	catalogFailTTL = 5 * time.Minute
	// catalogTimeout bounds one catalog fetch. Pricing is best-effort
	// background metadata; it must never stall a run.
	catalogTimeout = 10 * time.Second
	// catalogMaxBytes caps the catalog body. The live file is ~7 MB.
	catalogMaxBytes = 32 << 20
)

// ModelPrice is what one token of each kind costs, in USD per million
// tokens, as published by the catalog. Zero fields mean "not priced that
// way", never "free": a missing cache price falls back to the input price.
type ModelPrice struct {
	InputPerM      float64
	OutputPerM     float64
	CacheReadPerM  float64
	CacheWritePerM float64
}

// CostUSD prices a usage rollup against this price. AgentTunnel folds
// cache writes into CachedTokens alongside cache reads, so cached tokens
// price at the cache-read rate when the catalog publishes one and at the
// input rate otherwise — the conservative reading of the merged count.
// Reasoning tokens are already inside the output count every harness
// reports, so they are not priced twice.
func (p ModelPrice) CostUSD(u contracts.TokenUsage) float64 {
	cacheRate := p.CacheReadPerM
	if cacheRate <= 0 {
		cacheRate = p.InputPerM
	}
	return (float64(u.InputTokens)*p.InputPerM +
		float64(u.OutputTokens)*p.OutputPerM +
		float64(u.CachedTokens)*cacheRate) / 1e6
}

// CatalogModel is one catalog entry worth keeping: its canonical id, the
// provider/model ids that name it, and its price when one is published.
type CatalogModel struct {
	CanonicalID string
	IDs         []string // provider/model ids and the bare model id, deduped
	Price       *ModelPrice
}

// ModelCatalog is the parsed, indexed form of models.dev. It is built once
// per fetch and then read concurrently without locks.
type ModelCatalog struct {
	byID    map[string]*CatalogModel
	models  []*CatalogModel
	byCanon map[string]*CatalogModel
}

// Lookup finds the catalog entry for a harness run's model. Matching is
// deliberately boring: exact id, canonical id, then the harness's own
// provider prefix, then a unique bare-name match. Anything ambiguous or
// unknown resolves to nil, and the usage keeps the cost it reported.
func (c *ModelCatalog) Lookup(harness contracts.Harness, model string) *CatalogModel {
	if c == nil || model == "" {
		return nil
	}
	if m, ok := c.byID[model]; ok {
		return m
	}
	if m, ok := c.byCanon[model]; ok {
		return m
	}
	if prefix := catalogProviderPrefix(harness); prefix != "" {
		if m, ok := c.byID[prefix+"/"+model]; ok {
			return m
		}
		if m, ok := c.byCanon[prefix+"/"+model]; ok {
			return m
		}
	}
	// A bare name matches only when exactly one priced model carries it,
	// so claude's "sonnet" style aliases never price against a guess.
	var match *CatalogModel
	for _, m := range c.models {
		if m.Price == nil {
			continue
		}
		for _, id := range m.IDs {
			if bareModelID(id) == model {
				if match != nil && match != m {
					return nil
				}
				match = m
			}
		}
	}
	return match
}

// ModelsForHarness lists the catalog ids a harness can run, in catalog
// order. It backs harnesses with no listing command of their own.
func (c *ModelCatalog) ModelsForHarness(harness contracts.Harness) []string {
	if c == nil {
		return nil
	}
	prefix := catalogProviderPrefix(harness)
	if prefix == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range c.models {
		for _, id := range m.IDs {
			if strings.HasPrefix(id, prefix+"/") && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// catalogProviderPrefix is the models.dev provider a harness's models live
// under. OpenCode, Pi and Command Code serve many providers, so they take
// no prefix: their slugs already carry one.
func catalogProviderPrefix(h contracts.Harness) string {
	switch h {
	case contracts.HarnessClaude:
		return "anthropic"
	case contracts.HarnessCodex:
		return "openai"
	default:
		return ""
	}
}

func bareModelID(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		return id[i+1:]
	}
	return id
}

// ModelCatalogProvider fetches and caches the models.dev catalog. It
// mirrors LimitsProvider: one in-flight fetch is shared, a success is
// reused for a day, and a failure is reused briefly. A failed refresh
// keeps serving the last good catalog rather than dropping pricing.
//
// When cachePath is set, the raw catalog body is persisted there (under
// the daemon's StateDir) so a restart within the TTL does not refetch:
// the on-disk copy carries the same day-long freshness, keyed on its
// modification time. Reads and writes are best-effort — a missing,
// corrupt or unwritable cache file degrades to the in-memory behavior.
type ModelCatalogProvider struct {
	url       string
	client    *http.Client
	now       func() time.Time
	cachePath string

	mu      sync.Mutex
	loaded  bool
	expires time.Time
	catalog *ModelCatalog
}

// NewModelCatalogProvider builds a provider over the public catalog.
func NewModelCatalogProvider() *ModelCatalogProvider {
	return NewModelCatalogProviderForTest(ModelsDevURL)
}

// WithCachePath persists fetched catalogs at path, so restarts within the
// TTL read prices from disk instead of refetching. Empty (the default)
// keeps the cache in memory only. It returns the provider for chaining.
func (p *ModelCatalogProvider) WithCachePath(path string) *ModelCatalogProvider {
	p.cachePath = path
	return p
}

// NewModelCatalogProviderForTest builds a provider over an explicit
// catalog URL. Production uses NewModelCatalogProvider; the URL parameter
// exists so tests can serve a fixture catalog.
func NewModelCatalogProviderForTest(url string) *ModelCatalogProvider {
	return &ModelCatalogProvider{
		url:    url,
		client: &http.Client{Timeout: catalogTimeout},
		now:    time.Now,
	}
}

// Catalog returns the current catalog, fetching it when stale. The
// returned catalog is nil when no fetch has ever succeeded; callers treat
// that as "no pricing knowledge", never as an error.
func (p *ModelCatalogProvider) Catalog(ctx context.Context) *ModelCatalog {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loaded && p.now().Before(p.expires) {
		return p.catalog
	}
	// Cold memory: a fresh on-disk copy (written by a previous daemon
	// process) spares the network entirely.
	if !p.loaded {
		if cat, fresh := p.loadDisk(); fresh {
			p.catalog = cat
			p.loaded = true
			p.expires = p.now().Add(catalogTTL)
			return p.catalog
		} else if cat != nil {
			// Stale on disk: serve it now, refresh below. Pricing with
			// yesterday's prices beats pricing nothing while offline.
			p.catalog = cat
			p.loaded = true
			p.expires = p.now().Add(catalogFailTTL)
		}
	}
	body, err := p.fetch(ctx)
	if err != nil {
		// Keep any stale catalog. A caller-cancelled fetch says nothing
		// about the catalog, so it must not poison the cache either.
		if ctx.Err() == nil {
			p.loaded = true
			p.expires = p.now().Add(catalogFailTTL)
		}
		return p.catalog
	}
	cat, err := ParseModelsDevCatalog(body)
	if err != nil {
		if ctx.Err() == nil {
			p.loaded = true
			p.expires = p.now().Add(catalogFailTTL)
		}
		return p.catalog
	}
	p.storeDisk(body)
	p.catalog = cat
	p.loaded = true
	p.expires = p.now().Add(catalogTTL)
	return p.catalog
}

// Price returns the catalog price for a run's model, or nil when the
// catalog does not know it (or has no price for it).
func (p *ModelCatalogProvider) Price(ctx context.Context, harness contracts.Harness, model string) *ModelPrice {
	if p == nil {
		return nil
	}
	cat := p.Catalog(ctx)
	if cat == nil {
		return nil
	}
	m := cat.Lookup(harness, model)
	if m == nil {
		return nil
	}
	return m.Price
}

// fetch returns the raw catalog body, so the caller can both parse it and
// persist it verbatim — re-serializing would risk drifting from what was
// fetched.
func (p *ModelCatalogProvider) fetch(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "AgentTunnel")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("catalog fetch: %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, catalogMaxBytes))
}

// loadDisk reads the persisted catalog body, if any. Fresh means its
// modification time is within the TTL; a stale copy still parses and is
// returned with fresh=false so the caller can refresh behind it. Any
// error (missing, unreadable, corrupt) returns nil — the cache is an
// optimization, never a dependency.
func (p *ModelCatalogProvider) loadDisk() (*ModelCatalog, bool) {
	if p.cachePath == "" {
		return nil, false
	}
	info, err := os.Stat(p.cachePath)
	if err != nil || info.IsDir() {
		return nil, false
	}
	body, err := os.ReadFile(p.cachePath)
	if err != nil || len(body) == 0 {
		return nil, false
	}
	cat, err := ParseModelsDevCatalog(body)
	if err != nil {
		return nil, false
	}
	return cat, p.now().Before(info.ModTime().Add(catalogTTL))
}

// storeDisk persists a fetched catalog body atomically: write to a temp
// sibling, then rename, so a crash mid-write never leaves a torn file for
// the next start to trip over. Failures are silent — memory still holds
// the catalog for this process.
func (p *ModelCatalogProvider) storeDisk(body []byte) {
	if p.cachePath == "" {
		return
	}
	dir := filepath.Dir(p.cachePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".model-catalog-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(tmpName, p.cachePath)
}

// modelsDevFile is the wire shape of https://models.dev/api.json: a map of
// provider id to provider, each holding a map of model id to model. Only
// the fields pricing and listing need are decoded; the rest is ignored.
type modelsDevFile map[string]modelsDevProvider

type modelsDevProvider struct {
	Models map[string]modelsDevModel `json:"models"`
}

type modelsDevModel struct {
	ID               string         `json:"id"`
	CanonicalModelID string         `json:"canonical_model_id"`
	Cost             *modelsDevCost `json:"cost"`
}

type modelsDevCost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
}

// ParseModelsDevCatalog indexes a models.dev payload by every id that
// names a model: its provider/model id, its canonical id, and the bare
// id. Entries are visited in sorted order so the index is deterministic.
func ParseModelsDevCatalog(body []byte) (*ModelCatalog, error) {
	var file modelsDevFile
	if err := json.Unmarshal(body, &file); err != nil {
		return nil, fmt.Errorf("parse model catalog: %w", err)
	}
	cat := &ModelCatalog{
		byID:    map[string]*CatalogModel{},
		byCanon: map[string]*CatalogModel{},
	}
	providers := make([]string, 0, len(file))
	for id := range file {
		providers = append(providers, id)
	}
	sort.Strings(providers)
	for _, providerID := range providers {
		provider := file[providerID]
		modelIDs := make([]string, 0, len(provider.Models))
		for id := range provider.Models {
			modelIDs = append(modelIDs, id)
		}
		sort.Strings(modelIDs)
		for _, modelID := range modelIDs {
			raw := provider.Models[modelID]
			entry := catalogEntry(providerID, modelID, raw)
			cat.models = append(cat.models, entry)
			for _, id := range entry.IDs {
				if _, taken := cat.byID[id]; !taken {
					cat.byID[id] = entry
				}
			}
			cat.indexCanonical(entry)
		}
	}
	return cat, nil
}

// indexCanonical records an entry under its canonical id. The maker's own
// entry (whose provider/<model> id is the canonical id) wins over a
// reseller's regional entry that merely points at it, whichever is visited
// first; between two resellers the first in sorted order stands.
func (c *ModelCatalog) indexCanonical(entry *CatalogModel) {
	if entry.CanonicalID == "" {
		return
	}
	if existing, taken := c.byCanon[entry.CanonicalID]; taken {
		if isMakerEntry(existing, entry.CanonicalID) {
			return
		}
		if !isMakerEntry(entry, entry.CanonicalID) {
			return
		}
	}
	c.byCanon[entry.CanonicalID] = entry
}

func isMakerEntry(m *CatalogModel, canonical string) bool {
	for _, id := range m.IDs {
		if id == canonical {
			return true
		}
	}
	return false
}

func catalogEntry(providerID, modelID string, raw modelsDevModel) *CatalogModel {
	ids := []string{providerID + "/" + modelID}
	if raw.ID != "" && raw.ID != modelID {
		// Some providers key models by a regional id while the model's
		// own id is the bare name; both name the same model.
		ids = append(ids, providerID+"/"+raw.ID, raw.ID)
	}
	// The canonical id is indexed separately (see indexCanonical): it
	// names the same model across providers, so it must not also claim
	// the exact-id slot of the maker's own entry.
	seen := map[string]bool{}
	uniq := ids[:0]
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}
	entry := &CatalogModel{CanonicalID: raw.CanonicalModelID, IDs: uniq}
	if raw.Cost != nil && (raw.Cost.Input > 0 || raw.Cost.Output > 0) {
		entry.Price = &ModelPrice{
			InputPerM:      raw.Cost.Input,
			OutputPerM:     raw.Cost.Output,
			CacheReadPerM:  raw.Cost.CacheRead,
			CacheWritePerM: raw.Cost.CacheWrite,
		}
	}
	return entry
}
