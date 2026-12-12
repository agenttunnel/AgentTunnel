package transport

import (
	"context"
	"sort"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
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

// registerDeliverableHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerDeliverableHandlers(m map[string]handler) {
	addHandler(m, "deliverable.read", d.rpcDeliverableRead)
	addHandler(m, "deliverable.list", d.rpcDeliverableList)
}

func (d *Dispatcher) rpcDeliverableRead(ctx context.Context, req Request) (any, error) {
	// Like markdown.read, a thread's own checkout only: the client names a
	// file in the thread's deliverables folder, never a workdir.
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Path     string             `json:"path"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return files.ReadDeliverable(d.threadWorkdir(ctx, p.ThreadID), string(p.ThreadID), p.Path)
}

func (d *Dispatcher) rpcDeliverableList(ctx context.Context, req Request) (any, error) {
	return d.deliverableList(ctx)
}
