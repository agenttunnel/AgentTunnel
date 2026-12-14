package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
)

// fileTurnDeliverable makes sure every finished turn leaves an artifact: when
// the agents filed no deliverable in the thread's folder since turnStart, the
// closing report is written there as turn-<UTC time>.md. A General thread runs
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
	// File mtimes can be coarser than the clock, so a file from the turn's
	// first second counts as the turn's own.
	since := turnStart.Truncate(time.Second)
	for _, d := range existing {
		if !d.ModifiedAt.Before(since) {
			return
		}
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	for i := 1; ; i++ {
		name := "turn-" + stamp + ".md"
		if i > 1 {
			name = fmt.Sprintf("turn-%s-%d.md", stamp, i)
		}
		_, err = files.WriteDeliverable(root, string(threadID), name, output)
		if !errors.Is(err, fs.ErrExist) || i >= 100 {
			break
		}
	}
	if err != nil {
		r.auditDeliverable(threadID, err)
	}
}

func (r *Runner) auditDeliverable(threadID contracts.ThreadID, err error) {
	if r.audit != nil {
		r.audit("deliverable.turn", map[string]any{"threadId": string(threadID), "error": err.Error()})
	}
}
