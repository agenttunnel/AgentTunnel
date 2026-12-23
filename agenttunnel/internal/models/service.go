package models

import (
	"context"
	"sync"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

// Service merges three sources into one per-harness model list, in order:
// live CLI discovery, models the user added by hand, and — for harnesses
// with no listing command of their own (claude, codex) — the shared
// models.dev catalog. Nothing is hardcoded, so a harness with neither
// discovery nor a catalog prefix shows only what the user adds.
type Service struct {
	registry *providers.Registry
	settings *settings.Store
	catalog  *providers.ModelCatalogProvider

	mu         sync.Mutex
	discovered map[contracts.Harness][]string
	lastErr    map[contracts.Harness]string
}

// NewService wires a model service.
func NewService(registry *providers.Registry, store *settings.Store) *Service {
	return &Service{
		registry:   registry,
		settings:   store,
		discovered: map[contracts.Harness][]string{},
		lastErr:    map[contracts.Harness]string{},
	}
}

// WithCatalog attaches the shared model catalog. It fills in the lists of
// harnesses that cannot list their own models; discovery stays
// authoritative where a harness has a listing command.
func (s *Service) WithCatalog(c *providers.ModelCatalogProvider) *Service {
	s.catalog = c
	return s
}

// List returns the merged model list for a harness without running discovery.
func (s *Service) List(h contracts.Harness) []string { return s.merge(h) }

// Refresh runs live discovery for a harness, then returns the merged list.
func (s *Service) Refresh(ctx context.Context, h contracts.Harness) []string {
	// Warm the catalog with the caller's context, so the merge below reads
	// the cache the refresh just filled. Harnesses with no discoverer
	// (claude, codex) rely on this alone for their list.
	if s.catalog != nil {
		_ = s.catalog.Catalog(ctx)
	}
	if s.registry != nil {
		if disc, ok := s.registry.Discoverer(h); ok {
			found, err := disc.Discover(ctx)
			s.mu.Lock()
			if err != nil {
				s.lastErr[h] = err.Error()
			} else {
				s.discovered[h] = found
				delete(s.lastErr, h)
			}
			s.mu.Unlock()
		}
	}
	return s.merge(h)
}

// Add records a user-provided model for a harness.
func (s *Service) Add(h contracts.Harness, model string) {
	if s.settings != nil {
		s.settings.AddModel(h, model)
	}
}

// LastError returns the most recent discovery error for a harness, if any.
func (s *Service) LastError(h contracts.Harness) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr[h]
}

func (s *Service) merge(h contracts.Harness) []string {
	seen := map[string]bool{}
	var out []string
	add := func(list []string) {
		for _, m := range list {
			if m == "" || seen[m] {
				continue
			}
			seen[m] = true
			out = append(out, m)
		}
	}

	s.mu.Lock()
	discovered := append([]string(nil), s.discovered[h]...)
	s.mu.Unlock()
	add(discovered)

	if s.settings != nil {
		add(s.settings.CustomModels(h))
	}
	// The catalog fills in harnesses with no listing command (claude,
	// codex). ModelsForHarness returns nothing for the rest, so discovery
	// stays authoritative there and the picker is not flooded with every
	// provider model the catalog knows.
	if s.catalog != nil {
		if cat := s.catalog.Catalog(context.Background()); cat != nil {
			add(cat.ModelsForHarness(h))
		}
	}
	return out
}
