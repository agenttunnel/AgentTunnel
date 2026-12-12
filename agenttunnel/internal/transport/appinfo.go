package transport

import (
	"context"
	"errors"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/deps"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// registerAppHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerAppHandlers(m map[string]handler) {
	addHandler(m, "usage.get", d.rpcUsageGet)
	addHandler(m, "usage.limits", d.rpcUsageLimits)
	addHandler(m, "stats.harnesses", d.rpcStatsHarnesses)
	addHandler(m, "app.info", d.rpcAppInfo)
	addHandler(m, "stats.teams", d.rpcStatsTeams)
	addHandler(m, "stats.models", d.rpcStatsModels)
	addHandler(m, "update.check", d.rpcUpdateCheck)
	addHandler(m, "update.apply", d.rpcUpdateApply)
	addHandler(m, "update.takeReleaseNotes", d.rpcUpdateTakeReleaseNotes)
	addHandler(m, "deps.check", d.rpcDepsCheck)
}

func (d *Dispatcher) rpcUsageGet(ctx context.Context, req Request) (any, error) {
	return d.ledger.Snapshot(), nil
}

func (d *Dispatcher) rpcUsageLimits(ctx context.Context, req Request) (any, error) {
	// refresh bypasses the provider cache; the UI sends it on a manual refresh.
	var p struct {
		Refresh bool `json:"refresh"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if d.limits == nil {
		return []contracts.HarnessLimits{}, nil
	}
	return d.limits.Get(ctx, p.Refresh), nil
}

func (d *Dispatcher) rpcStatsHarnesses(ctx context.Context, req Request) (any, error) {
	// No params is the whole environment; a threadId or projectId narrows it.
	var p struct {
		ThreadID  contracts.ThreadID `json:"threadId"`
		ProjectID string             `json:"projectId"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return d.engine.HarnessStats(ctx, domain.HarnessScope{ThreadID: p.ThreadID, ProjectID: p.ProjectID})
}

func (d *Dispatcher) rpcAppInfo(ctx context.Context, req Request) (any, error) {
	version := d.version
	if version == "" {
		version = "dev"
	}
	return map[string]any{"version": version}, nil
}

func (d *Dispatcher) rpcStatsTeams(ctx context.Context, req Request) (any, error) {
	// Same scope as stats.harnesses: no params is the environment.
	var p struct {
		ThreadID  contracts.ThreadID `json:"threadId"`
		ProjectID string             `json:"projectId"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return d.engine.TeamStats(ctx, domain.HarnessScope{ThreadID: p.ThreadID, ProjectID: p.ProjectID})
}

func (d *Dispatcher) rpcStatsModels(ctx context.Context, req Request) (any, error) {
	// Same scope as stats.harnesses: no params is the environment.
	var p struct {
		ThreadID  contracts.ThreadID `json:"threadId"`
		ProjectID string             `json:"projectId"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return d.engine.ModelStats(ctx, domain.HarnessScope{ThreadID: p.ThreadID, ProjectID: p.ProjectID})
}

func (d *Dispatcher) rpcUpdateCheck(ctx context.Context, req Request) (any, error) {
	if d.updater == nil {
		return nil, errors.New("updates are unavailable")
	}
	return d.updater.Check(ctx)
}

func (d *Dispatcher) rpcUpdateApply(ctx context.Context, req Request) (any, error) {
	if d.updater == nil {
		return nil, errors.New("updates are unavailable")
	}
	return d.updater.Apply(ctx)
}

func (d *Dispatcher) rpcUpdateTakeReleaseNotes(ctx context.Context, req Request) (any, error) {
	// Read-and-clear: null when nothing is pending for the running build.
	if d.updater == nil {
		return nil, nil
	}
	n, ok, err := d.updater.TakeReleaseNotes()
	if err != nil || !ok {
		return nil, err
	}
	return n, nil
}

func (d *Dispatcher) rpcDepsCheck(ctx context.Context, req Request) (any, error) {
	// Probes the forge CLIs on PATH with `--version`; local and read-only,
	// so the headless daemon reports the same answer as the desktop app.
	return deps.Probe(ctx), nil
}
