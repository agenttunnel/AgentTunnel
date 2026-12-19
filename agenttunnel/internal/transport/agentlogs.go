package transport

import (
	"errors"
	"net/http"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
)

// handleInboxCall answers a running agent's `tool inbox`: the messages
// waiting for the caller, without draining them. A babysittered executor
// reads its answers here mid-run — the one moment the prompt-building drain
// cannot reach it. It respects the same thread gate as tool message, so a
// thread with peer messaging off reads nothing; any agent may read its own
// inbox, because the messages are addressed to it alone.
func (s *Server) handleInboxCall(w http.ResponseWriter, r *http.Request, req toolCallRequest) {
	if s.runner == nil {
		http.Error(w, "peer messaging is unavailable", http.StatusServiceUnavailable)
		return
	}
	msgs, err := s.runner.InboxMessages(r.Context(), req.ThreadID, req.AgentID)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, orchestrator.ErrPeerMailboxDisabled) {
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}
	type inboxMessage struct {
		From string `json:"from"`
		To   string `json:"to"`
		Body string `json:"body"`
	}
	rows := make([]inboxMessage, 0, len(msgs))
	for _, m := range msgs {
		rows = append(rows, inboxMessage{From: string(m.From), To: string(m.To), Body: m.Body})
	}
	s.envAudit(req, map[string]any{"count": len(rows)})
	writeToolJSON(w, map[string]any{"ok": true, "messages": rows})
}

// handleAgentLogsCall serves agent-logs on behalf of a team lead: the full
// output log of one dispatched subagent, oldest first. A lead asks for it when
// a result summary is missing detail. Only a lead on this machine may call it;
// a remote peer's or a subagent's call is refused here, not queued, so the
// refusal reaches the caller.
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
	if !orchestrator.IsLead(req.AgentID) {
		http.Error(w, "only the orchestrator can read a subagent's logs", http.StatusForbidden)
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
