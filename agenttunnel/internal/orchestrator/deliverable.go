package orchestrator

import (
	"context"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
)

// fileTurnDeliverable makes sure every finished turn leaves an artifact: when
// the agents filed no deliverable in the thread's folder since turnStart, the
// closing report is written there as turn-<UTC time to the millisecond>.md.
// Either way the deliverables folder is kept out of git. A General thread runs
// in the user's home folder and files nothing. A failed write is audited,
// never the turn's failure.
func (r *Runner) fileTurnDeliverable(ctx context.Context, threadID contracts.ThreadID, turnStart time.Time, output string) {
	if strings.TrimSpace(output) == "" {
		return
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st.General {
		return
	}
	root := r.workdirFor(ctx, threadID)
	if root == "" {
		return
	}
	existing, err := files.ListDeliverables(root, string(threadID))
	if err != nil {
		r.auditDeliverable(threadID, err)
		return
	}
	if len(existing) > 0 {
		if err := files.IgnoreDeliverables(root); err != nil {
			r.auditDeliverable(threadID, err)
		}
	}
	// File mtimes can be coarser than the clock, so a file from the turn's
	// first second counts as the turn's own.
	since := turnStart.Truncate(time.Second)
	for _, d := range existing {
		if !d.ModifiedAt.Before(since) {
			return
		}
	}
	name := "turn-" + time.Now().UTC().Format("20060102T150405.000Z") + ".md"
	if _, err := files.WriteDeliverable(root, string(threadID), name, output); err != nil {
		r.auditDeliverable(threadID, err)
	}
}

func (r *Runner) auditDeliverable(threadID contracts.ThreadID, err error) {
	if r.audit != nil {
		r.audit("deliverable.turn", map[string]any{"threadId": string(threadID), "error": err.Error()})
	}
}
