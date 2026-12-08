package transport

import (
	"context"
	"sort"

	"github.com/agenttunnel/agenttunnel-go/internal/files"
)

// deliverableView is one deliverable plus the project its thread belongs to,
// so the page can group rows and open the thread without a second lookup.
type deliverableView struct {
	ProjectID string `json:"projectId"`
	files.Deliverable
}

// deliverableList returns every thread's deliverables across the environment,
// newest first. It is metadata only: a client reads a file's text through
// markdown.read. A thread whose checkout cannot be read is skipped, so one
// broken worktree never blanks the page.
func (d *Dispatcher) deliverableList(ctx context.Context) (any, error) {
	ids, err := d.engine.Threads(ctx)
	if err != nil {
		return nil, err
	}
	out := []deliverableView{}
	for _, id := range ids {
		st, err := d.engine.State(ctx, id)
		if err != nil || !st.Exists {
			continue
		}
		items, err := files.ListDeliverables(d.stateWorkdir(st), string(id))
		if err != nil {
			continue
		}
		for _, item := range items {
			out = append(out, deliverableView{ProjectID: st.ProjectID, Deliverable: item})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModifiedAt.After(out[j].ModifiedAt) })
	return map[string]any{"deliverables": out}, nil
}
