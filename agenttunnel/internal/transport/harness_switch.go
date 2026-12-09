package transport

import (
	"context"
	"errors"
	"fmt"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

type switchHarnessParams struct {
	ThreadID contracts.ThreadID `json:"threadId"`
	Harness  contracts.Harness  `json:"harness"`
	// Model and Variant are empty for the harness's defaults: the source's
	// model belongs to the source's harness.
	Model   string `json:"model,omitempty"`
	Variant string `json:"variant,omitempty"`
}

// switchHarness moves a thread to another harness as a new thread: a fork of
// all of it — messages at their original times, the agents' logs, images, its
// worktree's files as they stand, uncommitted ones included, and what a team
// that worked it knew — that runs solo on the new harness. A team thread,
// however many leads and models it ran, continues as one agent. The source is only read. The fork's first turn
// writes the copied turns, tool calls and all, as a session in the new
// harness's own format and resumes it, so the new harness continues the
// conversation as if it had run it.
func (d *Dispatcher) switchHarness(ctx context.Context, p switchHarnessParams) (any, error) {
	if !p.Harness.Valid() {
		return nil, fmt.Errorf("unknown harness %q", p.Harness)
	}
	src, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if !src.Exists {
		return nil, fmt.Errorf("thread %q does not exist", p.ThreadID)
	}
	if src.Owner.Normalized() == contracts.ThreadOwnerMaster {
		return nil, fmt.Errorf("thread %q is a master conversation", p.ThreadID)
	}
	if len(src.Messages) == 0 {
		return nil, errors.New("the thread has no turns to carry; choose its harness instead")
	}
	id := d.newThreadID()
	title := src.Title + " (" + string(p.Harness) + ")"

	var wt *contracts.WorktreeRef
	if src.Worktree != nil && dirExists(src.Worktree.Path) {
		repo, err := d.projectPath(src.ProjectID)
		if err != nil {
			return nil, err
		}
		ref, err := worktree.CreateFork(ctx, repo, title, string(id), *src.Worktree)
		if err != nil {
			return nil, fmt.Errorf("the thread's worktree could not be forked: %w", err)
		}
		wt = &ref
	}

	transcript := make([]contracts.MessageSent, 0, len(src.Messages))
	for _, m := range src.Messages {
		transcript = append(transcript, contracts.MessageSent{
			MessageID: m.ID, Author: m.Author, Text: m.Text, At: m.At,
			Images: d.copyImages(p.ThreadID, id, m.Images),
		})
	}
	// A team that worked the source leaves its agents and notebook behind, so
	// the fork carries what it knew as text: the same handoff a solo turn on
	// the source would get.
	handoff := ""
	if d.runner != nil {
		handoff = d.runner.TeamHandoff(src)
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadFork, ThreadID: id,
		Title: title, ProjectID: src.ProjectID, General: src.General, Worktree: wt, Handoff: handoff,
		SoloRuntime: &contracts.SoloRuntimeSet{Runtime: contracts.LeadRuntime{Harness: p.Harness, Model: p.Model, Variant: p.Variant}},
		Transcript:  transcript,
	}); err != nil {
		if wt != nil {
			// The fork's copy of uncommitted files goes with it.
			if repo, rerr := d.projectPath(src.ProjectID); rerr == nil {
				_ = worktree.Remove(context.WithoutCancel(ctx), repo, wt.Path, true)
			}
		}
		return nil, err
	}
	// The fork's first turn reads the copied log for its tool calls.
	if d.logs != nil {
		if err := d.logs.Copy(p.ThreadID, id); err != nil {
			d.auditLog("thread.switchHarness.logs", map[string]any{"threadId": string(id), "error": err.Error()})
		}
	}
	d.auditLog("thread.harnessSwitched", map[string]any{
		"threadId": string(id), "from": string(p.ThreadID), "harness": string(p.Harness), "messages": len(transcript),
	})
	return map[string]any{"threadId": id}, nil
}

// copyImages saves a message's images again under the fork, which owns its
// own. One that cannot be read is left out.
func (d *Dispatcher) copyImages(from, to contracts.ThreadID, refs []contracts.ImageRef) []contracts.ImageRef {
	if d.attach == nil || len(refs) == 0 {
		return nil
	}
	var out []contracts.ImageRef
	for _, ref := range refs {
		_, data, err := d.attach.Open(from, ref.ID)
		if err != nil {
			continue
		}
		if saved, err := d.attach.Save(to, ref.Name, data); err == nil {
			out = append(out, saved)
		}
	}
	return out
}
