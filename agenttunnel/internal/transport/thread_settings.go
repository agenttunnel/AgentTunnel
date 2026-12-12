package transport

import (
	"context"
	"errors"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// registerThreadSettingHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerThreadSettingHandlers(m map[string]handler) {
	addHandler(m, "thread.setAutoMode", d.rpcThreadSetAutoMode)
	addHandler(m, "thread.setAutoApprovedModels", d.rpcThreadSetAutoApprovedModels)
	addHandler(m, "thread.setArchived", d.rpcThreadSetArchived)
	addHandler(m, "thread.markSeen", d.rpcThreadMarkSeen)
	addHandler(m, "thread.setStatusPeriod", d.rpcThreadSetStatusPeriod)
	addHandler(m, "thread.setPeerMailbox", d.rpcThreadSetPeerMailbox)
	addHandler(m, "thread.setLeadRuntime", d.rpcThreadSetLeadRuntime)
	addHandler(m, "thread.setSolo", d.rpcThreadSetSolo)
	addHandler(m, "thread.setDesign", d.rpcThreadSetDesign)
	addHandler(m, "thread.setPlan", d.rpcThreadSetPlan)
	addHandler(m, "thread.setInterview", d.rpcThreadSetInterview)
	addHandler(m, "thread.setRalph", d.rpcThreadSetRalph)
	addHandler(m, "thread.setRoleRuntime", d.rpcThreadSetRoleRuntime)
	addHandler(m, "thread.setLeads", d.rpcThreadSetLeads)
}

func (d *Dispatcher) rpcThreadSetAutoMode(ctx context.Context, req Request) (any, error) {
	var p setBoolParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdAutoModeSet, ThreadID: p.ThreadID, AutoMode: &p.Enabled,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetAutoApprovedModels(ctx context.Context, req Request) (any, error) {
	var p setAutoApprovedModelsParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.Models == nil {
		return nil, errors.New("models is required")
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdAutoModelsSet, ThreadID: p.ThreadID,
		AutoModels: p.Models,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetArchived(ctx context.Context, req Request) (any, error) {
	var p setBoolParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.setArchived(ctx, p.ThreadID, p.Enabled); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadMarkSeen(ctx context.Context, req Request) (any, error) {
	var p threadParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadSeen, ThreadID: p.ThreadID,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetStatusPeriod(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Seconds  *int               `json:"seconds"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.Seconds == nil {
		return nil, errors.New("seconds is required")
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdStatusPeriodSet, ThreadID: p.ThreadID, StatusPeriod: p.Seconds,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetPeerMailbox(ctx context.Context, req Request) (any, error) {
	var p setBoolParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdPeerMailboxSet, ThreadID: p.ThreadID, PeerMailbox: &p.Enabled,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetLeadRuntime(ctx context.Context, req Request) (any, error) {
	var p setLeadRuntimeParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdLeadRuntimeSet, ThreadID: p.ThreadID,
		LeadRuntime: &contracts.LeadRuntimeSet{
			Index:   p.Index,
			Runtime: contracts.LeadRuntime{Harness: p.Harness, Model: p.Model, Variant: p.Variant},
		},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetSolo(ctx context.Context, req Request) (any, error) {
	var p setSoloParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdSoloRuntimeSet, ThreadID: p.ThreadID,
		SoloRuntime: &contracts.SoloRuntimeSet{
			Runtime: contracts.LeadRuntime{Harness: p.Harness, Model: p.Model, Variant: p.Variant},
		},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetDesign(ctx context.Context, req Request) (any, error) {
	var p setDesignParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdDesignRuntimeSet, ThreadID: p.ThreadID,
		DesignRuntime: &contracts.DesignRuntimeSet{
			Runtime: contracts.LeadRuntime{Harness: p.Harness, Model: p.Model, Variant: p.Variant},
		},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetPlan(ctx context.Context, req Request) (any, error) {
	var p setPlanParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdPlanRuntimeSet, ThreadID: p.ThreadID,
		PlanRuntime: &contracts.PlanRuntimeSet{Runtimes: p.Runtimes},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetInterview(ctx context.Context, req Request) (any, error) {
	var p setInterviewParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdInterviewSet, ThreadID: p.ThreadID, Interview: &p.Enabled,
		ReviewAgents: p.Agents,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetRalph(ctx context.Context, req Request) (any, error) {
	var p setBoolParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdRalphSet, ThreadID: p.ThreadID, Ralph: &p.Enabled,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetRoleRuntime(ctx context.Context, req Request) (any, error) {
	var p setRoleRuntimeParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.Role == "" {
		return nil, errors.New("role is required")
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdRoleRuntimeSet, ThreadID: p.ThreadID,
		RoleRuntime: &contracts.RoleRuntimeSet{
			Role:    contracts.RoleID(p.Role),
			Runtime: contracts.LeadRuntime{Harness: p.Harness, Model: p.Model, Variant: p.Variant},
		},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadSetLeads(ctx context.Context, req Request) (any, error) {
	var p setLeadsParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdLeadsSet, ThreadID: p.ThreadID, Leads: &p.Count,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}
