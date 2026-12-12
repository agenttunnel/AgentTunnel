package transport

import (
	"context"
	"errors"
)

// registerAgentHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerAgentHandlers(m map[string]handler) {
	addHandler(m, "agents.stop", d.rpcAgentsStop)
	addHandler(m, "agents.resume", d.rpcAgentsResume)
	addHandler(m, "agents.list", d.rpcAgentsList)
	addHandler(m, "agents.logs", d.rpcAgentsLogs)
}

func (d *Dispatcher) rpcAgentsStop(ctx context.Context, req Request) (any, error) {
	var p agentParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.AgentID == "" {
		return nil, errors.New("agentId is required")
	}
	if d.runner == nil {
		return nil, errors.New("runner is unavailable")
	}
	return map[string]any{"ok": true, "stopped": d.runner.StopAgent(p.AgentID)}, nil
}

func (d *Dispatcher) rpcAgentsResume(ctx context.Context, req Request) (any, error) {
	var p agentLogParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.ThreadID == "" || p.AgentID == "" {
		return nil, errors.New("threadId and agentId are required")
	}
	if d.runner == nil {
		return nil, errors.New("runner is unavailable")
	}
	command, err := d.runner.ResumeCommand(ctx, p.ThreadID, p.AgentID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"command": command}, nil
}

func (d *Dispatcher) rpcAgentsList(ctx context.Context, req Request) (any, error) {
	var p threadParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	out := make([]AgentView, 0, len(st.AgentOrder))
	for _, id := range st.AgentOrder {
		out = append(out, AgentView{Agent: st.Agents[id], Usage: st.Usage[id].Usage})
	}
	return out, nil
}

func (d *Dispatcher) rpcAgentsLogs(ctx context.Context, req Request) (any, error) {
	var p agentLogParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return d.logs.AgentEntries(p.ThreadID, p.AgentID), nil
}
