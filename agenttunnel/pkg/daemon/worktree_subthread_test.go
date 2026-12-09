package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// A subthread's worktree is stacked on its parent's branch. When the parent's
// directory has vanished, the spawn re-cuts it first, so the subthread is cut
// from the parent's live branch, and its agents run in the subthread's own
// checkout, never the parent's or the project's.
func TestSubthreadSpawnRecutsVanishedParentWorktree(t *testing.T) {
	d, c, logPath := newWorktreeDaemon(t)
	repo := newWorktreeRepo(t)
	_, parent := setupGitThread(t, c, repo)

	call(t, c, "turn", "thread.turn.start", map[string]any{"threadId": parent, "text": "first"})
	old := threadRef(t, d, parent)
	if err := os.RemoveAll(old.Path); err != nil {
		t.Fatal(err)
	}

	events, unsub := d.Engine.Subscribe(parent)
	defer unsub()
	_, base := dialWS(t, d)
	status, body := postToolKind(t, base, map[string]any{
		"threadId": parent, "agentId": "agent-orchestrator", "kind": "subthread", "task": "side task",
	})
	if status != http.StatusOK {
		t.Fatalf("subthread call: status %d: %s", status, body)
	}
	var started struct {
		ThreadID contracts.ThreadID `json:"threadId"`
	}
	json.Unmarshal(body, &started)
	child := started.ThreadID

	waitForReport(t, events, "subthread")

	fresh := threadRef(t, d, parent)
	if fresh.Path == old.Path {
		t.Fatalf("parent kept the vanished worktree %q", old.Path)
	}
	if fi, err := os.Stat(fresh.Path); err != nil || !fi.IsDir() {
		t.Fatalf("re-cut worktree %q is not a live directory: %v", fresh.Path, err)
	}
	st, err := d.Engine.State(context.Background(), child)
	if err != nil {
		t.Fatal(err)
	}
	own := st.Worktree
	if own == nil || own.Inherited || own.Path == fresh.Path || own.Base != fresh.Branch {
		t.Fatalf("subthread ref = %+v, want its own worktree based on %q", own, fresh.Branch)
	}
	cwds := recordedCwds(t, logPath)
	if last := cwds[len(cwds)-1]; !worktree.SamePath(last, own.Path) {
		t.Fatalf("subthread ran in %q, want its own worktree %q", last, own.Path)
	}
	assertProjectUntouched(t, repo)
}

// A subthread started with --project runs in that project, on a worktree of
// its own there: it neither shares the parent's checkout nor touches the other
// project's.
func TestSubthreadInAnotherProjectGetsItsOwnWorktreeThere(t *testing.T) {
	d, c, logPath := newWorktreeDaemon(t)
	_, parent := setupGitThread(t, c, newWorktreeRepo(t))
	call(t, c, "turn", "thread.turn.start", map[string]any{"threadId": parent, "text": "first"})

	other := newWorktreeRepo(t)
	var proj struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
	}
	json.Unmarshal(call(t, c, "p2", "project.create", map[string]any{"name": "Other", "path": other}), &proj)

	events, unsub := d.Engine.Subscribe(parent)
	defer unsub()
	_, base := dialWS(t, d)
	status, body := postToolKind(t, base, map[string]any{
		"threadId": parent, "agentId": "agent-orchestrator", "kind": "subthread",
		"task": "explore the billing module", "project": proj.Project.ID,
	})
	if status != http.StatusOK {
		t.Fatalf("subthread call: status %d: %s", status, body)
	}
	var started struct {
		ThreadID contracts.ThreadID `json:"threadId"`
	}
	json.Unmarshal(body, &started)
	waitForReport(t, events, "subthread")

	st, err := d.Engine.State(context.Background(), started.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if st.ProjectID != proj.Project.ID || st.ParentThreadID != parent {
		t.Fatalf("subthread filed under %q (parent %q)", st.ProjectID, st.ParentThreadID)
	}
	if st.Worktree == nil || st.Worktree.Inherited || st.Worktree.Path == threadRef(t, d, parent).Path {
		t.Fatalf("subthread ref = %+v, want its own worktree", st.Worktree)
	}
	cwds := recordedCwds(t, logPath)
	if last := cwds[len(cwds)-1]; !worktree.SamePath(last, st.Worktree.Path) {
		t.Fatalf("subthread ran in %q, want %q", last, st.Worktree.Path)
	}
	assertProjectUntouched(t, other)

	status, body = postToolKind(t, base, map[string]any{
		"threadId": parent, "agentId": "agent-orchestrator", "kind": "subthread",
		"task": "x", "project": "pr_missing",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("unknown project = %d: %s, want 400", status, body)
	}
}
