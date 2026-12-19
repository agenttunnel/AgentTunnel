package transport

import (
	"errors"
	"net/http"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
)

// handleInboxCall answers a running agent's `tool inbox`: the messages
// waiting for the caller, without draining them. A babysittered executor
// reads its answers here mid-run — the one moment the prompt-building drain
// cannot reach it. It respects the same thread gate as tool message, so a
// thread with peer messaging off reads nothing; any agent may read its own
// inbox, because the messages are addressed to it alone. The agent id is
// self-attested, so the read is confined to loopback peers like agent-logs:
// a remote caller holding the daemon token must not read another agent's
// pending mail by naming it.
func (s *Server) handleInboxCall(w http.ResponseWriter, r *http.Request, req toolCallRequest) {
	if !isLoopbackPeer(r) {
		http.Error(w, "tool calls are accepted only from this machine", http.StatusForbidden)
		return
	}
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

// pairedBabysitter reports whether callerID is a babysitter paired with the
// agent `to` names, in either direction: the caller's Babysit ref resolves
// to the target, or the target's Babysit ref resolves back to the caller.
// Refs match by agent id or roster name, the same refs the projector
// accepts for a pairing.
func pairedBabysitter(st *domain.ThreadState, callerID contracts.AgentID, to string) bool {
	caller, ok := st.Agents[callerID]
	if !ok || caller.Role != contracts.RoleBabysitter {
		return false
	}
	targetID, ok := orchestrator.ResolveLogTarget(st, to)
	if !ok {
		return false
	}
	target := st.Agents[targetID]
	names := func(ref string, a contracts.Agent) bool {
		ref = strings.TrimSpace(ref)
		return ref != "" && (ref == string(a.ID) || (a.Name != "" && ref == a.Name))
	}
	return names(caller.Babysit, target) || names(target.Babysit, caller)
}

// handleAgentLogsCall serves agent-logs on behalf of a team lead: the full
// output log of one dispatched subagent, oldest first. A lead asks for it when
// a result summary is missing detail. A babysitter paired with the target may
// read its pair's log the same way — watching that log live is its job; every
// other caller is refused. Only a caller on this machine may call it; a remote
// peer's call is refused here, not queued, so the refusal reaches the caller.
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
	to := strings.TrimSpace(req.To)
	var st *domain.ThreadState
	if !orchestrator.IsLead(req.AgentID) {
		// A non-lead may read only its paired executor's log. That check
		// needs the thread state, and any failure to establish the pairing
		// is a flat refusal: a non-lead learns nothing about the thread.
		if s.engine == nil {
			http.Error(w, "only the orchestrator or that agent's paired babysitter can read its logs", http.StatusForbidden)
			return
		}
		loaded, err := s.engine.State(r.Context(), req.ThreadID)
		if err != nil || !loaded.Exists || !pairedBabysitter(loaded, req.AgentID, to) {
			http.Error(w, "only the orchestrator or that agent's paired babysitter can read its logs", http.StatusForbidden)
			return
		}
		st = loaded
	}
	if s.runner == nil {
		http.Error(w, "agent logs are unavailable", http.StatusServiceUnavailable)
		return
	}
	if to == "" {
		http.Error(w, "to is required", http.StatusBadRequest)
		return
	}
	if st == nil {
		var err error
		st, err = s.engine.State(r.Context(), req.ThreadID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !st.Exists {
			http.Error(w, "unknown thread "+string(req.ThreadID), http.StatusBadRequest)
			return
		}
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
	since := req.Since
	if since < 0 {
		http.Error(w, "since must not be negative", http.StatusBadRequest)
		return
	}
	if since > len(entries) {
		http.Error(w, "since is past the end of the log", http.StatusBadRequest)
		return
	}
	window := entries[since:]
	text, truncated := orchestrator.RenderAgentLog(window)
	s.envAudit(req, map[string]any{"target": string(id)})
	writeToolJSON(w, map[string]any{
		"ok": true, "agent": string(id), "name": name,
		"status": string(st.Agents[id].Status),
		"lines":  len(window), "truncated": truncated, "text": text,
		"since": since, "nextSince": len(entries),
	})
}
