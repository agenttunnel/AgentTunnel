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
	st, repo, err := d.reviewPrecheck(ctx, id)
	if err != nil {
		return nil, err
	}
	head, err := d.forgeClient().FetchRequest(ctx, repo, link)
	if err != nil {
		return nil, err
	}
	ref, err := d.attachReview(ctx, id, repo, head, link, "")
	if err != nil {
		return nil, err
	}
	d.nameReview(ctx, st, head)
	return map[string]any{"worktree": ref}, nil
}

// reviewOpenMany opens several requests at once: one review thread each, every
// one linked to the others by a batch id, the first thread's id. The thread the
// call names takes the first link and the others become new threads cut from
// their own request heads. Every head is fetched before anything is created, so
// one bad link fails the whole call. A non-empty prompt starts the first turn
// on the new threads only; the caller starts the first thread itself.
func (d *Dispatcher) reviewOpenMany(ctx context.Context, id contracts.ThreadID, links []string, prompt string) (any, error) {
	st, repo, err := d.reviewPrecheck(ctx, id)
	if err != nil {
		return nil, err
	}
	links, err = reviewLinks(links)
	if err != nil {
		return nil, err
	}
	heads := make([]scm.RequestHead, len(links))
	for i, link := range links {
		if heads[i], err = d.forgeClient().FetchRequest(ctx, repo, link); err != nil {
			return nil, err
		}
	}
	if len(links) == 1 {
		if _, err := d.attachReview(ctx, id, repo, heads[0], links[0], ""); err != nil {
			return nil, err
		}
		d.nameReview(ctx, st, heads[0])
		return map[string]any{"threadIds": []contracts.ThreadID{id}}, nil
	}

	// From here the batch is created on a context the client cannot cancel: a
	// dropped socket must not leave some threads created and others not.
	bg := context.WithoutCancel(ctx)
	batch := string(id)
	ids := []contracts.ThreadID{id}
	for range links[1:] {
		ids = append(ids, d.newThreadID())
	}
	if _, err := d.attachReview(bg, id, repo, heads[0], links[0], batch); err != nil {
		return nil, err
	}
	d.nameReview(bg, st, heads[0])
	// Creation stops at the first sibling that fails. The ones already made stay
	// open and are started below, and the error names the link that failed.
	created := ids[:1]
	var createErr error
	for i := 1; i < len(links); i++ {
		if err := d.openSiblingReview(bg, st, repo, ids[i], heads[i], links[i], batch); err != nil {
			createErr = fmt.Errorf("open %s: %w", links[i], err)
			break
		}
		created = append(created, ids[i])
	}
	if strings.TrimSpace(prompt) != "" {
		for _, child := range created[1:] {
			turn := contracts.Command{ID: d.nextID(), Type: contracts.CmdTurnStart, ThreadID: child, Text: prompt}
			if _, err := d.startDetachedTurn(bg, child, prompt, turn); err != nil {
				// A sibling that cannot start is recorded, not an error: the
				// review is open and its owner can start it by hand.
				d.auditLog("review.batch.start.failed", map[string]any{"threadId": string(child), "error": err.Error()})
			}
		}
	}
	if createErr != nil {
		return nil, createErr
	}
	return map[string]any{"threadIds": ids}, nil
}

// reviewPrecheck loads the review thread a link opens on and checks that it is
// still free to open one: no checkout and no message. It returns the project
// repository the request is fetched from.
func (d *Dispatcher) reviewPrecheck(ctx context.Context, id contracts.ThreadID) (*domain.ThreadState, string, error) {
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if st.Worktree != nil || len(st.Messages) > 0 {
		return nil, "", fmt.Errorf("%w: a review opens its pull request before the first message", domain.ErrInvalidCommand)
	}
	repo, err := d.projectPath(st.ProjectID)
	if err != nil {
		return nil, "", err
	}
	return st, repo, nil
}

// reviewLinks trims and checks the links of a batch: one to MaxReviewBatch,
// none empty, none repeated. Two links that resolve to the same request count
// as repeated even when they are spelled differently, since the trailing slash
// and the host's case are not part of a request's identity.
func reviewLinks(links []string) ([]string, error) {
	out := make([]string, 0, len(links))
	seen := make(map[string]bool, len(links))
	for _, raw := range links {
		link := strings.TrimSpace(raw)
		if link == "" {
			return nil, errors.New("link is required")
		}
		key := link
		if req, err := scm.ParseRequestURL(link); err == nil {
			key = fmt.Sprintf("%s/%s/%s#%d", req.Provider, req.Host, req.Repo, req.Number)
		}
		if seen[key] {
			return nil, fmt.Errorf("%w: %s is listed twice", domain.ErrInvalidCommand, link)
		}
		seen[key] = true
		out = append(out, link)
	}
	if len(out) == 0 || len(out) > contracts.MaxReviewBatch {
		return nil, fmt.Errorf("%w: a review batch takes 1 to %d requests", domain.ErrInvalidCommand, contracts.MaxReviewBatch)
	}
	return out, nil
}

// attachReview gives the existing review thread id a checkout of head and
// records the link (and batch, when it is one of several). The worktree is
// removed again if it cannot be attached.
func (d *Dispatcher) attachReview(ctx context.Context, id contracts.ThreadID, repo string, head scm.RequestHead, link, batch string) (contracts.WorktreeRef, error) {
	ref, err := reviewCheckout(ctx, repo, id, head)
	if err != nil {
		return ref, err
	}
	if err := d.dispatchWorktree(ctx, contracts.Command{Type: contracts.CmdWorktreeAttach, ThreadID: id, Worktree: &ref}); err != nil {
		_ = worktree.Remove(context.WithoutCancel(ctx), repo, ref.Path, false)
		return ref, err
	}
	on := true
	if err := d.dispatchWorktree(ctx, contracts.Command{
		Type: contracts.CmdInterviewSet, ThreadID: id, Interview: &on,
		ReviewURL: strings.TrimSpace(link), ReviewBatch: batch,
	}); err != nil {
		return ref, err
	}
	return ref, nil
}

// openSiblingReview creates a review thread for one more request of a batch. It
// takes the first thread's solo runtime and reviewer count, and its own checkout.
func (d *Dispatcher) openSiblingReview(ctx context.Context, st *domain.ThreadState, repo string, child contracts.ThreadID, head scm.RequestHead, link, batch string) error {
	ref, err := reviewCheckout(ctx, repo, child, head)
	if err != nil {
		return err
	}
	cmds := []contracts.Command{
		{ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: child, Title: reviewTitle(head), ProjectID: st.ProjectID, Worktree: &ref, Owner: contracts.ThreadOwnerUser},
		{ID: d.nextID(), Type: contracts.CmdSoloRuntimeSet, ThreadID: child, SoloRuntime: &contracts.SoloRuntimeSet{Runtime: *st.SoloRuntime}},
	}
	on := true
	agents := st.ReviewAgents
	cmds = append(cmds, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdInterviewSet, ThreadID: child, Interview: &on,
		ReviewURL: strings.TrimSpace(link), ReviewBatch: batch, ReviewAgents: &agents,
	})
	for _, cmd := range cmds {
		if err := d.engine.Dispatch(ctx, cmd); err != nil {
			_ = worktree.Remove(context.WithoutCancel(ctx), repo, ref.Path, false)
			return err
		}
	}
	return nil
}

// reviewCheckout cuts the worktree a request's head is checked out in: a
// branch on the request's commit, landing on the branch the request targets.
func reviewCheckout(ctx context.Context, repo string, id contracts.ThreadID, head scm.RequestHead) (contracts.WorktreeRef, error) {
	name := fmt.Sprintf("review %d %s", head.Number, head.Title)
	return worktree.CreateFrom(ctx, repo, name, string(id), head.Commit, head.Base)
}

// reviewTitle names a review after its request: "Review #N: title", or
// "Review #N" when the request has none.
func reviewTitle(head scm.RequestHead) string {
	if head.Title == "" {
		return fmt.Sprintf("Review #%d", head.Number)
	}
	return fmt.Sprintf("Review #%d: %s", head.Number, head.Title)
}

// nameReview titles a review thread that still carries its placeholder name.
func (d *Dispatcher) nameReview(ctx context.Context, st *domain.ThreadState, head scm.RequestHead) {
	if strings.TrimSpace(st.Title) == "" || st.Title == contracts.DefaultThreadTitle {
		_ = d.dispatchWorktree(ctx, contracts.Command{
			Type: contracts.CmdThreadRename, ThreadID: st.ID, Title: reviewTitle(head),
		})
	}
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

// reviewPublishParams names one finding to post on the review's request. Key
// is the review view's identity for it.
type reviewPublishParams struct {
	ThreadID contracts.ThreadID `json:"threadId"`
	Finding  struct {
		Key string `json:"key"`
		scm.ReviewFinding
	} `json:"finding"`
}

// reviewPublish posts one finding as a comment on the request under review and
// records it, so the same finding is never posted twice.
func (d *Dispatcher) reviewPublish(ctx context.Context, p reviewPublishParams) (any, error) {
	id, key := p.ThreadID, p.Finding.Key
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return nil, err
	}
	if st.ReviewURL == "" {
		return nil, fmt.Errorf("%w: this review was not opened on a pull or merge request", domain.ErrInvalidCommand)
	}
	if strings.TrimSpace(key) == "" || strings.TrimSpace(p.Finding.Title) == "" {
		return nil, fmt.Errorf("%w: a finding needs a key and a title", domain.ErrInvalidCommand)
	}

	inFlight, release, err := d.claimPublish(id, key)
	if err != nil {
		return nil, err
	}
	defer release()
	// Read again now the key is claimed: a publish that just finished has
	// recorded it.
	if st, err = d.reviewThread(ctx, id); err != nil {
		return nil, err
	}
	if st.PublishedURL(key) != "" {
		return nil, fmt.Errorf("%w: this finding is already published", domain.ErrInvalidCommand)
	}
	// Checked before posting, so no comment goes out that cannot be recorded.
	if len(st.ReviewPublished)+inFlight > contracts.MaxReviewPublished {
		return nil, fmt.Errorf("%w: a review publishes at most %d findings", domain.ErrInvalidCommand, contracts.MaxReviewPublished)
	}

	// A dropped socket must not stop a post halfway: the comment could reach
	// the forge and never be recorded, and a retry would post it again.
	bg := context.WithoutCancel(ctx)
	link, err := d.forgeClient().PublishFinding(bg, d.threadWorkdir(bg, id), st.ReviewURL, p.Finding.ReviewFinding)
	if err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(bg, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdReviewPublish, ThreadID: id,
		ReviewPublished: &contracts.ReviewFindingPublished{Key: key, URL: link},
	}); err != nil {
		return nil, fmt.Errorf("the comment was posted at %s but could not be recorded: %w", link, err)
	}
	return map[string]any{"url": link}, nil
}

// claimPublish marks a finding as being posted, or refuses when it already is.
// It reports how many of the thread's findings are now in flight.
func (d *Dispatcher) claimPublish(id contracts.ThreadID, key string) (int, func(), error) {
	d.publishMu.Lock()
	defer d.publishMu.Unlock()
	if d.publishing[id][key] {
		return 0, nil, fmt.Errorf("%w: this finding is already being published", domain.ErrInvalidCommand)
	}
	if d.publishing == nil {
		d.publishing = map[contracts.ThreadID]map[string]bool{}
	}
	if d.publishing[id] == nil {
		d.publishing[id] = map[string]bool{}
	}
	d.publishing[id][key] = true
	return len(d.publishing[id]), func() {
		d.publishMu.Lock()
		defer d.publishMu.Unlock()
		delete(d.publishing[id], key)
		if len(d.publishing[id]) == 0 {
			delete(d.publishing, id)
		}
	}, nil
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
