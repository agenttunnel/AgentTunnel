package transport

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

// registerSettingsHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerSettingsHandlers(m map[string]handler) {
	addHandler(m, "settings.get", d.rpcSettingsGet)
	addHandler(m, "settings.set", d.rpcSettingsSet)
}

func (d *Dispatcher) rpcSettingsGet(ctx context.Context, req Request) (any, error) {
	return d.settingsView(), nil
}

func (d *Dispatcher) rpcSettingsSet(ctx context.Context, req Request) (any, error) {
	if d.settings == nil {
		return nil, errors.New("settings are not available")
	}
	var p settingsPatch
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	// Validate the whole patch before mutating anything.
	if p.ApprovedByHarness != nil {
		for h := range *p.ApprovedByHarness {
			if !contracts.Harness(h).Valid() {
				return nil, fmt.Errorf("unknown harness %q", h)
			}
		}
	}
	if p.RoleEnabled != nil && !p.RoleEnabled.Enabled {
		if role, ok := d.roles.Get(contracts.RoleID(p.RoleEnabled.ID)); ok && role.Required {
			return nil, fmt.Errorf("required role %q cannot be disabled", role.ID)
		}
	}
	if p.Role != nil && p.Role.Harness != "" && !contracts.Harness(p.Role.Harness).Valid() {
		return nil, fmt.Errorf("unknown harness %q", p.Role.Harness)
	}
	if p.Lead != nil && p.Lead.Harness != "" && !contracts.Harness(p.Lead.Harness).Valid() {
		return nil, fmt.Errorf("unknown harness %q", p.Lead.Harness)
	}
	if p.Autopilot != nil {
		switch p.Autopilot.Mode {
		case contracts.AutopilotOff, contracts.AutopilotShadow, contracts.AutopilotOn:
		default:
			return nil, fmt.Errorf("unknown autopilot mode %q", p.Autopilot.Mode)
		}
		if u, err := url.Parse(strings.TrimSpace(p.Autopilot.Endpoint)); p.Autopilot.Endpoint != "" && (err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "") {
			return nil, fmt.Errorf("autopilot server %q must be an http or https URL", p.Autopilot.Endpoint)
		}
		d.settings.SetAutopilot(*p.Autopilot)
	}
	if p.Workdir != nil {
		d.settings.SetWorkdir(*p.Workdir)
	}
	if p.AutoMode != nil {
		d.settings.SetAutoMode(*p.AutoMode)
	}
	if p.ApprovedModels != nil {
		d.settings.SetApprovedModels(*p.ApprovedModels)
	}
	if p.ApprovedByHarness != nil {
		for h, models := range *p.ApprovedByHarness {
			d.settings.SetHarnessApprovedModels(contracts.Harness(h), models)
		}
	}
	if p.StaleAfterMinutes != nil {
		d.settings.SetStaleAfterMinutes(*p.StaleAfterMinutes)
	}
	if p.Role != nil {
		d.settings.SetRoleConfig(contracts.RoleID(p.Role.ID), settings.RoleConfig{
			Harness: contracts.Harness(p.Role.Harness),
			Model:   p.Role.Model,
			Variant: p.Role.Variant,
		})
	}
	if p.Lead != nil {
		// The lead runs on the Orchestrator role's runtime, so pinning it
		// is the same persisted setting, not a second source of truth.
		d.settings.SetRoleConfig(contracts.RoleOrchestrator, settings.RoleConfig{
			Harness: contracts.Harness(p.Lead.Harness),
			Model:   strings.TrimSpace(p.Lead.Model),
			Variant: strings.TrimSpace(p.Lead.Variant),
		})
	}
	if p.Harness != nil {
		d.settings.SetHarnessEnabled(contracts.Harness(p.Harness.ID), p.Harness.Enabled)
	}
	if p.RoleEnabled != nil {
		d.settings.SetRoleEnabled(contracts.RoleID(p.RoleEnabled.ID), p.RoleEnabled.Enabled)
	}
	if p.ExperimentalRoles != nil {
		d.settings.SetExperimentalRoles(*p.ExperimentalRoles)
	}
	if p.FluidUI != nil {
		d.settings.SetFluidUI(*p.FluidUI)
	}
	if p.Workflows != nil {
		d.settings.SetWorkflows(*p.Workflows)
	}
	if p.ReviewRules != nil {
		d.settings.SetReviewRules(*p.ReviewRules)
	}
	view := d.settingsView()
	if d.settingsNotifier != nil {
		d.settingsNotifier(view)
	}
	return view, nil
}
