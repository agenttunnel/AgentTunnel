package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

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
	st, err := d.requireThread(ctx, id)
	if err != nil {
		return nil, err
	}
	if !st.Interview {
		return nil, fmt.Errorf("%w: thread %q is not in review mode", domain.ErrInvalidCommand, id)
	}
	return st, nil
}

// reviewOpen points a review thread at a pull or merge request link: it fetches
// the request's head from origin, checks it out in a worktree of its own, and
// records the link. The project's own checkout is never switched. A thread
// opens its requests before its first message.
func (d *Dispatcher) reviewOpen(ctx context.Context, id contracts.ThreadID, link string) (any, error) {
	st, repo, err := d.reviewPrecheck(ctx, id)
	if err != nil {
		return nil, err
	}
	head, err := d.forgeClient().FetchRequest(ctx, repo, link)
	if err != nil {
		return nil, err
	}
	ref, err := reviewCheckout(ctx, repo, id, head)
	if err != nil {
		return nil, err
	}
	cut := contracts.Checkout{URL: strings.TrimSpace(link), Worktree: ref}
	if err := d.attachReview(ctx, id, repo, []contracts.Checkout{cut}); err != nil {
		return nil, err
	}
	d.nameReview(ctx, st, reviewTitle(head))
	return map[string]any{"worktree": ref}, nil
}

// reviewOpenMany opens several requests on one review thread, which reads them
// together. The first link becomes the thread's own worktree and the rest its
// checkouts. Every head is fetched, and every checkout cut, before the thread
// changes, so one bad link leaves nothing behind.
func (d *Dispatcher) reviewOpenMany(ctx context.Context, id contracts.ThreadID, links []string) (any, error) {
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
	cuts := make([]contracts.Checkout, 0, len(links))
	for i, link := range links {
		ref, err := reviewCheckout(ctx, repo, id, heads[i])
		if err != nil {
			discardCheckouts(ctx, repo, cuts)
			return nil, fmt.Errorf("open %s: %w", link, err)
		}
		cuts = append(cuts, contracts.Checkout{URL: link, Title: reviewTitle(heads[i]), Worktree: ref})
	}
	if err := d.attachReview(ctx, id, repo, cuts); err != nil {
		return nil, err
	}
	d.nameReview(ctx, st, reviewTitles(heads))
	return map[string]any{"threadId": id}, nil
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

// reviewLinks trims and checks the links of a review: one to MaxReviewBatch,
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
		return nil, fmt.Errorf("%w: a review takes 1 to %d requests", domain.ErrInvalidCommand, contracts.MaxReviewBatch)
	}
	return out, nil
}

// attachReview gives review thread id its checkouts: cuts[0] becomes its own
// worktree and the rest are recorded beside it, with the first link. Every cut
// is removed again if the worktree cannot be attached.
func (d *Dispatcher) attachReview(ctx context.Context, id contracts.ThreadID, repo string, cuts []contracts.Checkout) error {
	own := cuts[0].Worktree
	if err := d.dispatchWorktree(ctx, contracts.Command{Type: contracts.CmdWorktreeAttach, ThreadID: id, Worktree: &own}); err != nil {
		discardCheckouts(ctx, repo, cuts)
		return err
	}
	on := true
	err := d.dispatchWorktree(ctx, contracts.Command{
		Type: contracts.CmdInterviewSet, ThreadID: id, Interview: &on,
		ReviewURL: cuts[0].URL, Checkouts: cuts[1:],
	})
	if err != nil {
		// The thread records none of the cuts, so take back the worktree and
		// remove every checkout from disk.
		_ = d.dispatchWorktree(ctx, contracts.Command{Type: contracts.CmdWorktreeDetach, ThreadID: id})
		discardCheckouts(ctx, repo, cuts)
		return err
	}
	return nil
}

// reviewCheckout cuts the worktree a request's head is checked out in: a
// branch on the request's commit, landing on the branch the request targets.
func reviewCheckout(ctx context.Context, repo string, id contracts.ThreadID, head scm.RequestHead) (contracts.WorktreeRef, error) {
	name := fmt.Sprintf("review %d %s", head.Number, head.Title)
	return worktree.CreateFrom(ctx, repo, name, string(id), head.Commit, head.Base)
}

// discardCheckouts removes checkouts cut for a review or fix that did not land.
func discardCheckouts(ctx context.Context, repo string, cuts []contracts.Checkout) {
	for _, c := range cuts {
		worktree.Discard(ctx, repo, c.Worktree)
	}
}

// reviewTitle names a review after its request: "Review #N: title", or
// "Review #N" when the request has none.
func reviewTitle(head scm.RequestHead) string {
	if head.Title == "" {
		return fmt.Sprintf("Review #%d", head.Number)
	}
	return fmt.Sprintf("Review #%d: %s", head.Number, head.Title)
}

// reviewTitles names a review of several requests after their numbers: "Review
// #7, #8". A single request is named as reviewTitle names it.
func reviewTitles(heads []scm.RequestHead) string {
	if len(heads) == 1 {
		return reviewTitle(heads[0])
	}
	nums := make([]string, len(heads))
	for i, h := range heads {
		nums[i] = fmt.Sprintf("#%d", h.Number)
	}
	return "Review " + strings.Join(nums, ", ")
}

// nameReview titles a review thread that still carries its placeholder name.
func (d *Dispatcher) nameReview(ctx context.Context, st *domain.ThreadState, title string) {
	if strings.TrimSpace(st.Title) == "" || st.Title == contracts.DefaultThreadTitle {
		_ = d.dispatchWorktree(ctx, contracts.Command{
			Type: contracts.CmdThreadRename, ThreadID: st.ID, Title: title,
		})
	}
}

// reviewBranch is what the review view shows for one of its requests: index 0
// is the thread's own, index i the i-th checkout after it. The branch is the
// request's diff against the base it lands on, with the link it was opened on.
func (d *Dispatcher) reviewBranch(ctx context.Context, id contracts.ThreadID, index int) (any, error) {
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return nil, err
	}
	dir, base, url := d.threadWorkdir(ctx, id), st.ReviewBase(), st.ReviewURL
	if index < 0 || index > len(st.Checkouts) {
		return nil, fmt.Errorf("%w: review %q has %d requests, index %d is out of range", domain.ErrInvalidCommand, id, len(st.Checkouts)+1, index)
	}
	if index > 0 {
		c := st.Checkouts[index-1]
		if !dirExists(c.Worktree.Path) {
			if err := d.restoreCheckouts(ctx, st); err != nil {
				return nil, err
			}
		}
		dir, base, url = worktree.Resolve(&c.Worktree, ""), c.Worktree.Base, c.URL
	}
	view, diff, err := gitdiff.BranchDiff(ctx, dir, base)
	if err != nil {
		return nil, err
	}
	return map[string]any{"branch": view.Branch, "base": view.Base, "url": url, "clipped": view.Clipped, "diff": diff}, nil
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
// a subthread it gets its own worktree and reports back into the review's
// transcript. As a thread it gets a worktree of its own, cut from the reviewed
// branch, so its fix is a branch of its own on top of the pull request. As a
// build it goes back to the pipeline stage that made the branch. A fix of a
// review of several requests gets a checkout for each request its findings
// name, so a change that spans two requests is made in both.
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
	requests := st.ReviewRequests()
	picks := involvedRequests(requests, findings)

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
		child, err := d.startSubthread(ctx, id, task, "", picks)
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
	title := p.Title
	child := d.newThreadID()
	cuts, err := cutRequests(ctx, repo, worktreeText(title, task), string(child), picks)
	if err != nil {
		return nil, err
	}
	if len(requests) > 1 {
		task += checkoutsSection(cuts)
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: child,
		Title: title, ProjectID: st.ProjectID, Worktree: &cuts[0].Worktree, Checkouts: cuts[1:],
		Owner: contracts.ThreadOwnerUser,
	}); err != nil {
		discardCheckouts(ctx, repo, cuts)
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

// reviewPublishFinding names one finding to post on its request: Key is the
// review view's identity for it, and PR is the request it is about, so a review
// reading several requests comments on the right one.
type reviewPublishFinding struct {
	Key string `json:"key"`
	PR  int    `json:"pr"`
	scm.ReviewFinding
}

// reviewPublishParams names one finding to post on the review's request.
type reviewPublishParams struct {
	ThreadID contracts.ThreadID   `json:"threadId"`
	Finding  reviewPublishFinding `json:"finding"`
}

// reviewPublishManyParams names a batch of findings to post at once.
type reviewPublishManyParams struct {
	ThreadID contracts.ThreadID     `json:"threadId"`
	Findings []reviewPublishFinding `json:"findings"`
}

// reviewPublishResult says how one finding of a batch ended: the comment's URL
// when it was posted, or why it was not.
type reviewPublishResult struct {
	Key   string `json:"key"`
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// publishConcurrency bounds how many comments of one batch post in parallel:
// each forge call starts a CLI process, and a burst should still be gentle.
const publishConcurrency = 4

func checkFinding(f reviewPublishFinding) error {
	if strings.TrimSpace(f.Key) == "" || strings.TrimSpace(f.Title) == "" {
		return fmt.Errorf("%w: a finding needs a key and a title", domain.ErrInvalidCommand)
	}
	return nil
}

// reviewPublish posts one finding as a comment on the request under review and
// records it, so the same finding is never posted twice.
func (d *Dispatcher) reviewPublish(ctx context.Context, p reviewPublishParams) (any, error) {
	id, finding := p.ThreadID, p.Finding
	if err := checkFinding(finding); err != nil {
		return nil, err
	}

	inFlight, release, err := d.claimPublishes(id, []string{finding.Key})
	if err != nil {
		return nil, err
	}
	defer release()
	// Read again now the key is claimed: a publish that just finished has
	// recorded it.
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return nil, err
	}
	if st.PublishedURL(finding.Key) != "" {
		return nil, fmt.Errorf("%w: this finding is already published", domain.ErrInvalidCommand)
	}
	// Checked before posting, so no comment goes out that cannot be recorded.
	if len(st.ReviewPublished)+inFlight > contracts.MaxReviewPublished {
		return nil, fmt.Errorf("%w: a review publishes at most %d findings", domain.ErrInvalidCommand, contracts.MaxReviewPublished)
	}
	url, dir, err := d.findingTarget(ctx, id, st, finding.PR)
	if err != nil {
		return nil, err
	}

	// A dropped socket must not stop a post halfway: the comment could reach
	// the forge and never be recorded, and a retry would post it again.
	bg := context.WithoutCancel(ctx)
	link, err := d.forgeClient().PublishFinding(bg, dir, url, finding.ReviewFinding)
	if err != nil {
		return nil, err
	}
	if err := d.recordPublish(bg, id, finding.Key, link); err != nil {
		return nil, err
	}
	return map[string]any{"url": link}, nil
}

// reviewPublishMany posts several findings as comments on their requests in one
// call. The whole batch is claimed and checked before anything posts, so a
// duplicate or a batch that cannot fit the review's limit leaves nothing behind.
// Once posts start, a failure is reported per finding so the others still land.
func (d *Dispatcher) reviewPublishMany(ctx context.Context, p reviewPublishManyParams) (any, error) {
	id := p.ThreadID
	if len(p.Findings) == 0 {
		return nil, fmt.Errorf("%w: at least one finding is required", domain.ErrInvalidCommand)
	}
	keys := make([]string, len(p.Findings))
	seen := make(map[string]bool, len(p.Findings))
	for i, f := range p.Findings {
		if err := checkFinding(f); err != nil {
			return nil, err
		}
		if seen[f.Key] {
			return nil, fmt.Errorf("%w: finding %q is listed twice", domain.ErrInvalidCommand, f.Key)
		}
		seen[f.Key] = true
		keys[i] = f.Key
	}

	inFlight, release, err := d.claimPublishes(id, keys)
	if err != nil {
		return nil, err
	}
	defer release()
	// Read again now the keys are claimed: a publish that just finished has
	// recorded its key.
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if st.PublishedURL(key) != "" {
			return nil, fmt.Errorf("%w: finding %q is already published", domain.ErrInvalidCommand, key)
		}
	}
	// Checked before posting anything, so a batch that cannot fit posts nothing.
	if len(st.ReviewPublished)+inFlight > contracts.MaxReviewPublished {
		return nil, fmt.Errorf("%w: a review publishes at most %d findings", domain.ErrInvalidCommand, contracts.MaxReviewPublished)
	}
	type target struct{ url, dir string }
	targets := make([]target, len(p.Findings))
	for i, f := range p.Findings {
		url, dir, err := d.findingTarget(ctx, id, st, f.PR)
		if err != nil {
			return nil, err
		}
		targets[i] = target{url: url, dir: dir}
	}

	// A dropped socket must not stop posts halfway; the batch finishes and is
	// recorded, and a retry will see the recorded keys.
	bg := context.WithoutCancel(ctx)
	links := make([]string, len(p.Findings))
	postErrs := make([]error, len(p.Findings))
	sem := make(chan struct{}, publishConcurrency)
	var wg sync.WaitGroup
	for i := range p.Findings {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			links[i], postErrs[i] = d.forgeClient().PublishFinding(bg, targets[i].dir, targets[i].url, p.Findings[i].ReviewFinding)
		}(i)
	}
	wg.Wait()

	results := make([]reviewPublishResult, len(p.Findings))
	for i := range p.Findings {
		if postErrs[i] != nil {
			results[i] = reviewPublishResult{Key: keys[i], Error: postErrs[i].Error()}
			continue
		}
		if err := d.recordPublish(bg, id, keys[i], links[i]); err != nil {
			results[i] = reviewPublishResult{Key: keys[i], URL: links[i], Error: err.Error()}
			continue
		}
		results[i] = reviewPublishResult{Key: keys[i], URL: links[i]}
	}
	return map[string]any{"results": results}, nil
}

// findingTarget resolves the request and checkout a finding comments on. A
// finding that names no request, or one this review does not cover, comments
// on the first, as the review view shows it.
func (d *Dispatcher) findingTarget(ctx context.Context, id contracts.ThreadID, st *domain.ThreadState, pr int) (url, dir string, err error) {
	url, dir = st.ReviewURL, d.threadWorkdir(ctx, id)
	if pr != 0 {
		for i := range st.Checkouts {
			if c := &st.Checkouts[i]; scm.RequestNumber(c.URL) == pr {
				if !dirExists(c.Worktree.Path) {
					if err := d.restoreCheckouts(ctx, st); err != nil {
						return "", "", err
					}
				}
				url, dir = c.URL, worktree.Resolve(&c.Worktree, "")
				break
			}
		}
	}
	if url == "" {
		return "", "", fmt.Errorf("%w: this review was not opened on a pull or merge request", domain.ErrInvalidCommand)
	}
	return url, dir, nil
}

// recordPublish records a posted finding on the review thread, so it is never
// posted again.
func (d *Dispatcher) recordPublish(ctx context.Context, id contracts.ThreadID, key, link string) error {
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdReviewPublish, ThreadID: id,
		ReviewPublished: &contracts.ReviewFindingPublished{Key: key, URL: link},
	}); err != nil {
		return fmt.Errorf("the comment was posted at %s but could not be recorded: %w", link, err)
	}
	return nil
}

// claimPublishes marks keys as being posted, or refuses when one already is.
// It reports how many of the thread's findings are now in flight.
func (d *Dispatcher) claimPublishes(id contracts.ThreadID, keys []string) (int, func(), error) {
	d.publishMu.Lock()
	defer d.publishMu.Unlock()
	if d.publishing == nil {
		d.publishing = map[contracts.ThreadID]map[string]bool{}
	}
	if d.publishing[id] == nil {
		d.publishing[id] = map[string]bool{}
	}
	for _, key := range keys {
		if d.publishing[id][key] {
			return 0, nil, fmt.Errorf("%w: this finding is already being published", domain.ErrInvalidCommand)
		}
	}
	for _, key := range keys {
		d.publishing[id][key] = true
	}
	return len(d.publishing[id]), func() {
		d.publishMu.Lock()
		defer d.publishMu.Unlock()
		for _, key := range keys {
			delete(d.publishing[id], key)
		}
		if len(d.publishing[id]) == 0 {
			delete(d.publishing, id)
		}
	}, nil
}

// involvedRequests picks the requests a fix covers: the ones its findings name
// by PR number. A fix that names none, or names only requests the review does
// not have, covers them all.
func involvedRequests(all []contracts.Checkout, findings []contracts.ReviewFinding) []contracts.Checkout {
	named := make(map[int]bool, len(findings))
	for _, f := range findings {
		if f.PR != 0 {
			named[f.PR] = true
		}
	}
	var out []contracts.Checkout
	for _, c := range all {
		if named[scm.RequestNumber(c.URL)] {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

// cutRequests cuts one checkout for each request in reqs, each on a fresh branch
// from that request's review branch, landing on its base. The first is the
// worktree of the thread that owns them. With no request, the first is cut from
// the project's HEAD, as a fix of a review of the project's own branch is.
func cutRequests(ctx context.Context, repo, text, id string, reqs []contracts.Checkout) ([]contracts.Checkout, error) {
	if len(reqs) == 0 {
		ref, err := worktree.CreateFrom(ctx, repo, text, id, "HEAD", "")
		if err != nil {
			return nil, err
		}
		return []contracts.Checkout{{Worktree: ref}}, nil
	}
	cuts := make([]contracts.Checkout, 0, len(reqs))
	for _, req := range reqs {
		ref, err := worktree.CreateFrom(ctx, repo, text, id, req.Worktree.Branch, req.Worktree.Base)
		if err != nil {
			discardCheckouts(ctx, repo, cuts)
			return nil, err
		}
		cuts = append(cuts, contracts.Checkout{URL: req.URL, Title: req.Title, Worktree: ref})
	}
	return cuts, nil
}

// checkoutsSection tells a fix's agent which checkout each pull request lives in,
// so each change is made, and committed, where its request is. The daemon adds
// it to the task of a fix that spans a multi-request review.
func checkoutsSection(cuts []contracts.Checkout) string {
	var b strings.Builder
	b.WriteString("\n\n## Checkouts\nThis work covers several pull requests, each in its own checkout. Make each change in the checkout of the request it belongs to, and commit it there.\n")
	for _, c := range cuts {
		fmt.Fprintf(&b, "- PR #%d %s: directory %s, branch %s\n", scm.RequestNumber(c.URL), c.URL, c.Worktree.Path, c.Worktree.Branch)
	}
	return b.String()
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
