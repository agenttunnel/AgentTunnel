package transport

import (
	"net/http"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
)

// handleThreadRead answers `tool thread-read`: one thread's recent transcript,
// for an agent on a General thread. A General thread has no project to group
// threads under, so any of its agents may read another thread the user started
// (or a subthread), but only from this machine and only from a General thread.
// The orchestrator's master conversations are refused: they are not work.
func (s *Server) handleThreadRead(w http.ResponseWriter, r *http.Request, req toolCallRequest) {
	if !isLoopbackPeer(r) {
		http.Error(w, "tool calls are accepted only from this machine", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	caller, err := s.engine.State(ctx, req.ThreadID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !caller.General {
		http.Error(w, "thread-read is available only on a General thread", http.StatusForbidden)
		return
	}
	target := contracts.ThreadID(strings.TrimSpace(req.Target))
	if target == "" {
		http.Error(w, "target thread id is required", http.StatusBadRequest)
		return
	}
	st, err := s.engine.State(ctx, target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !st.Exists || st.Deleted || st.Provisional || st.Owner.Normalized() == contracts.ThreadOwnerMaster {
		http.Error(w, "unknown thread "+string(target), http.StatusBadRequest)
		return
	}
	projectName := ""
	if s.disp != nil && s.disp.settings != nil {
		if p, ok := s.disp.settings.Project(st.ProjectID); ok {
			projectName = p.Name
		}
	}
	s.envAudit(req, map[string]any{"target": string(target)})
	writeToolJSON(w, map[string]any{
		"ok": true, "text": orchestrator.ThreadRead(target, st, projectName),
	})
}
