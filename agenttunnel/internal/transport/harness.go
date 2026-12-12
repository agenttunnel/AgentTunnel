package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// registerHarnessHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerHarnessHandlers(m map[string]handler) {
	addHandler(m, "roles.list", d.rpcRolesList)
	addHandler(m, "harness.list", d.rpcHarnessList)
	addHandler(m, "harness.updates", d.rpcHarnessUpdates)
	addHandler(m, "harness.update", d.rpcHarnessUpdate)
	addHandler(m, "models.refresh", d.rpcModelsRefresh)
	addHandler(m, "models.add", d.rpcModelsAdd)
}

func (d *Dispatcher) rpcRolesList(ctx context.Context, req Request) (any, error) {
	return d.roles.List(), nil
}

func (d *Dispatcher) rpcHarnessList(ctx context.Context, req Request) (any, error) {
	enabled := make([]contracts.Harness, 0, len(contracts.AllHarnesses()))
	modelsByHarness := make(map[string][]string, len(contracts.AllHarnesses()))
	imageSupport := make(map[string]string, len(contracts.AllHarnesses()))
	for _, h := range contracts.AllHarnesses() {
		if d.settings == nil || d.settings.HarnessEnabled(h) {
			enabled = append(enabled, h)
		}
		if d.models != nil {
			modelsByHarness[string(h)] = d.models.List(h)
		}
		imageSupport[string(h)] = d.registry.ImageSupport(h).String()
	}
	return map[string]any{
		"all":          contracts.AllHarnesses(),
		"available":    d.registry.Available(),
		"enabled":      enabled,
		"models":       modelsByHarness,
		"imageSupport": imageSupport,
	}, nil
}

func (d *Dispatcher) rpcHarnessUpdates(ctx context.Context, req Request) (any, error) {
	var p struct {
		Refresh bool `json:"refresh"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if d.harnessUpdates == nil {
		return providers.UpdateReport{CheckedAt: time.Now(), Harnesses: []providers.HarnessUpdate{}}, nil
	}
	return d.harnessUpdates.Check(ctx, p.Refresh), nil
}

func (d *Dispatcher) rpcHarnessUpdate(ctx context.Context, req Request) (any, error) {
	var p struct {
		Harnesses []string `json:"harnesses"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if d.harnessUpdates == nil {
		return nil, errors.New("harness updates are unavailable")
	}
	only := make([]contracts.Harness, 0, len(p.Harnesses))
	for _, name := range p.Harnesses {
		h := contracts.Harness(name)
		if !h.Valid() {
			return nil, fmt.Errorf("unknown harness %q", name)
		}
		only = append(only, h)
	}
	return d.harnessUpdates.Update(ctx, only)
}

func (d *Dispatcher) rpcModelsRefresh(ctx context.Context, req Request) (any, error) {
	var p struct {
		Harness string `json:"harness"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	h := contracts.Harness(p.Harness)
	if !h.Valid() {
		return nil, fmt.Errorf("unknown harness %q", p.Harness)
	}
	if d.models == nil {
		return nil, errors.New("model discovery is unavailable")
	}
	return map[string]any{
		"harness": string(h),
		"models":  d.models.Refresh(ctx, h),
		"error":   d.models.LastError(h),
	}, nil
}

func (d *Dispatcher) rpcModelsAdd(ctx context.Context, req Request) (any, error) {
	var p struct {
		Harness string `json:"harness"`
		Model   string `json:"model"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	h := contracts.Harness(p.Harness)
	if !h.Valid() {
		return nil, fmt.Errorf("unknown harness %q", p.Harness)
	}
	if strings.TrimSpace(p.Model) == "" {
		return nil, errors.New("model is required")
	}
	if d.models == nil {
		return nil, errors.New("model discovery is unavailable")
	}
	d.models.Add(h, p.Model)
	return map[string]any{"harness": string(h), "models": d.models.List(h)}, nil
}
