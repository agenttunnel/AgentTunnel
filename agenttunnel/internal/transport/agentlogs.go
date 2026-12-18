package transport

import (
	"net/http"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
)

// handleAgentLogsCall serves agent-logs: the full output log of one of the
// thread's agents, oldest first, for when a clipped result is missing detail.
// The thread's leads and its subagents may call it, from this machine only; any
// other call is refused here, not queued, so the refusal reaches the caller.
//
// Name resolution and log rendering are shared with the revive tool
// (orchestrator.ResolveLogTarget, orchestrator.RenderAgentLog), so the same
// --to value names the same agent and its log renders identically through
// both surfaces.
func (s *Server) handleAgentLogsCall(w http.ResponseWriter, r *http.Request, req toolCallRequest) {
	if !isLoopbackPeer(r) {
		http.Error(w, "tool calls are accepted only from this machine", http.StatusForbidden)
		return
	}
	if s.runner == nil {
		http.Error(w, "agent logs are unavailable", http.StatusServiceUnavailable)
		return
	}
	to := strings.TrimSpace(req.To)
	if to == "" {
		http.Error(w, "to is required", http.StatusBadRequest)
		return
	}
	st, err := s.engine.State(r.Context(), req.ThreadID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !st.Exists {
		http.Error(w, "unknown thread "+string(req.ThreadID), http.StatusBadRequest)
		return
	}
	if _, member := st.Agents[req.AgentID]; !member && !orchestrator.IsLead(req.AgentID) {
		http.Error(w, "only this thread's agents can read its logs", http.StatusForbidden)
		return
	}
	id, ok := orchestrator.ResolveLogTarget(st, to)
	var entries []contracts.LogEntry
	if ok {
		entries = s.runner.Logs().AgentEntries(req.ThreadID, id)
	} else {
		// A fork has its source's logs but not its agents: the handoff names
		// them by id, which their log lines carry.
		id = contracts.AgentID(to)
		entries = s.runner.Logs().AgentEntries(req.ThreadID, id)
		if len(entries) == 0 {
			http.Error(w, "unknown agent "+to, http.StatusBadRequest)
			return
		}
	}
	name := st.Agents[id].Name
	text, truncated := orchestrator.RenderAgentLog(entries)
	s.envAudit(req, map[string]any{"target": string(id)})
	writeToolJSON(w, map[string]any{
		"ok": true, "agent": string(id), "name": name,
		"lines": len(entries), "truncated": truncated, "text": text,
	})
}
