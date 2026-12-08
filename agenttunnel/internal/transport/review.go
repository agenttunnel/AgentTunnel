package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// forgeClient is the client that fetches pull request heads: the real git and
// forge CLIs unless a test injected its own.
func (d *Dispatcher) forgeClient() scm.Client {
	if d.forge.Run != nil {
		return d.forge
	}
	return scm.Live()
}

// reviewThread loads a thread that is in review mode, or says why it is not.
func (d *Dispatcher) reviewThread(ctx context.Context, id contracts.ThreadID) (*domain.ThreadState, error) {
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		return nil, fmt.Errorf("%w: thread %q", domain.ErrThreadNotFound, id)
	}
	if !st.Interview {
		return nil, fmt.Errorf("%w: thread %q is not in review mode", domain.ErrInvalidCommand, id)
	}
	return st, nil
}

// reviewOpen points a review thread at a pull or merge request link: it fetches
// the request's head from origin, checks it out in a worktree of its own, and
// records the link. The project's own checkout is never switched. A thread
// opens one request, before its first message.
func (d *Dispatcher) reviewOpen(ctx context.Context, id contracts.ThreadID, link string) (any, error) {
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return nil, err
	}
	if st.Worktree != nil || len(st.Messages) > 0 {
		return nil, fmt.Errorf("%w: a review opens its pull request before the first message", domain.ErrInvalidCommand)
	}
	repo, err := d.projectPath(st.ProjectID)
	if err != nil {
		return nil, err
	}
	head, err := d.forgeClient().FetchRequest(ctx, repo, link)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("review %d %s", head.Number, head.Title)
	ref, err := worktree.CreateFrom(ctx, repo, name, string(id), head.Commit, head.Base)
	if err != nil {
		return nil, err
	}
	if err := d.dispatchWorktree(ctx, contracts.Command{Type: contracts.CmdWorktreeAttach, ThreadID: id, Worktree: &ref}); err != nil {
		_ = worktree.Remove(context.WithoutCancel(ctx), repo, ref.Path, false)
		return nil, err
	}
	on := true
	if err := d.dispatchWorktree(ctx, contracts.Command{
		Type: contracts.CmdInterviewSet, ThreadID: id, Interview: &on, ReviewURL: strings.TrimSpace(link),
	}); err != nil {
		return nil, err
	}
	if head.Title != "" && (strings.TrimSpace(st.Title) == "" || st.Title == contracts.DefaultThreadTitle) {
		_ = d.dispatchWorktree(ctx, contracts.Command{
			Type: contracts.CmdThreadRename, ThreadID: id, Title: fmt.Sprintf("Review #%d: %s", head.Number, head.Title),
		})
	}
	return map[string]any{"worktree": ref}, nil
}

// reviewBranch is what the review view shows: the branch the thread reviews
// against its base, with the link it was opened on.
func (d *Dispatcher) reviewBranch(ctx context.Context, id contracts.ThreadID) (any, error) {
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return nil, err
	}
	view, diff, err := gitdiff.BranchDiff(ctx, d.threadWorkdir(ctx, id), st.ReviewBase())
	if err != nil {
		return nil, err
	}
	return map[string]any{"branch": view.Branch, "base": view.Base, "url": st.ReviewURL, "clipped": view.Clipped, "diff": diff}, nil
}

// reviewFixParams hands a group of a review's findings to one fix. Kind says
// where it runs; Subthread is the older boolean form of kind "subthread".
type reviewFixParams struct {
	ThreadID  contracts.ThreadID        `json:"threadId"`
	Task      string                    `json:"task"`
	Title     string                    `json:"title"`
	Kind      contracts.ReviewFixKind   `json:"kind"`
	Subthread bool                      `json:"subthread"`
	Findings  []contracts.ReviewFinding `json:"findings"`
}

// reviewFix hands issues found in a review to one piece of work and records
// which findings went where, so the review and the fix link to each other. As
// a subthread it shares the review's checkout and reports back into the
// review's transcript. As a thread it gets a worktree of its own, cut from the
// reviewed branch, so its fix is a branch of its own on top of the pull
// request. As a build it goes back to the pipeline stage that made the branch.
func (d *Dispatcher) reviewFix(ctx context.Context, p reviewFixParams) (any, error) {
	id := p.ThreadID
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return nil, err
	}
	task := p.Task
	if strings.TrimSpace(task) == "" {
		return nil, errors.New("task is required")
	}
	kind := p.Kind
	if kind == "" {
		kind = contracts.ReviewFixThread
		if p.Subthread {
			kind = contracts.ReviewFixSubthread
		}
	}
	if !kind.Valid() {
		return nil, fmt.Errorf("%w: unknown fix kind %q", domain.ErrInvalidCommand, kind)
	}
	findings := p.Findings
	if len(findings) == 0 {
		// A fix with no finding named is still traceable: it is its own entry.
		findings = []contracts.ReviewFinding{{Key: "custom:" + d.nextID(), Title: firstLine(p.Title, task)}}
	}
	link := func(child contracts.ThreadID) error {
		return d.engine.Dispatch(ctx, contracts.Command{
			ID: d.nextID(), Type: contracts.CmdReviewFixLink, ThreadID: id,
			ReviewFix: &contracts.ReviewFixLinked{ThreadID: child, Kind: kind, Findings: findings},
		})
	}

	switch kind {
	case contracts.ReviewFixBuild:
		out, err := d.pipelineReturn(ctx, id, task)
		if err != nil {
			return nil, err
		}
		if err := link(st.PipelineFrom); err != nil {
			return nil, err
		}
		return out, nil

	case contracts.ReviewFixSubthread:
		// A review of the project's own branch has no checkout of its own, and a
		// subthread would edit the user's files.
		if st.Worktree == nil {
			return nil, fmt.Errorf("%w: this review reads the project checkout directly; start the fix in a new thread, which gets its own worktree", domain.ErrInvalidCommand)
		}
		child, err := d.startSubthread(ctx, id, task, "")
		if err != nil {
			return nil, err
		}
		if err := link(child); err != nil {
			return nil, err
		}
		return map[string]any{"threadId": child}, nil
	}

	repo, err := d.projectPath(st.ProjectID)
	if err != nil {
		return nil, err
	}
	start, base := "HEAD", ""
	if st.Worktree != nil {
		start, base = st.Worktree.Branch, st.Worktree.Base
	}
	title := p.Title
	child := d.newThreadID()
	ref, err := worktree.CreateFrom(ctx, repo, worktreeText(title, task), string(child), start, base)
	if err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: child,
		Title: title, ProjectID: st.ProjectID, Worktree: &ref, Owner: contracts.ThreadOwnerUser,
	}); err != nil {
		_ = worktree.Remove(context.WithoutCancel(ctx), repo, ref.Path, false)
		return nil, err
	}
	// Linked before the first turn, so a thread whose turn fails to start is
	// still listed against the findings it was made for.
	if err := link(child); err != nil {
		return nil, err
	}
	turn := contracts.Command{ID: d.nextID(), Type: contracts.CmdTurnStart, ThreadID: child, Text: task}
	if _, err := d.startDetachedTurn(ctx, child, task, turn); err != nil {
		return nil, fmt.Errorf("thread %s was created but its first turn did not start: %w", child, err)
	}
	return map[string]any{"threadId": child}, nil
}

// firstLine is the title a custom fix is listed under: the given title, else
// the task's first line, kept short.
func firstLine(title, task string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		t, _, _ = strings.Cut(strings.TrimSpace(task), "\n")
	}
	if r := []rune(t); len(r) > 80 {
		t = string(r[:80])
	}
	return t
}
