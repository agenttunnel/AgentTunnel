package transport

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

const prLink8 = "https://github.com/o/r/pull/8"

// addPullRequest pushes a one-file change as the head of pull request number,
// the way GitHub keeps one, and leaves the project checkout on main.
func addPullRequest(t *testing.T, f *wtFixture, number int) {
	t.Helper()
	branch := fmt.Sprintf("pr-%d", number)
	gitRun(t, f.repo, "checkout", "-q", "-b", branch)
	file := fmt.Sprintf("pr-%d.txt", number)
	if err := os.WriteFile(filepath.Join(f.repo, file), []byte("change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.repo, "add", file)
	gitRun(t, f.repo, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", branch)
	gitRun(t, f.repo, "push", "-q", "origin", "HEAD:refs/pull/"+fmt.Sprint(number)+"/head")
	gitRun(t, f.repo, "checkout", "-q", "main")
	gitRun(t, f.repo, "branch", "-q", "-D", branch)
}

// leftWorktrees counts the directories under the project's worktree folder.
func leftWorktrees(f *wtFixture) int {
	entries, err := os.ReadDir(worktree.Dir(f.repo))
	if err != nil {
		return 0
	}
	return len(entries)
}

// branchesOf lists the branches in the project repository besides main.
func branchesOf(t *testing.T, repo string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "for-each-ref", "--format=%(refname:short)", "--exclude=refs/heads/main", "refs/heads").CombinedOutput()
	if err != nil {
		t.Fatalf("list branches: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// Two requests open on one review thread: the first is its worktree and the
// second its checkout. No other thread is made, and the review reads both.
func TestReviewOpenManyPutsEveryRequestOnOneThread(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.mustCall("thread.setInterview", map[string]any{"threadId": id, "enabled": true, "agents": 3})
	before, _ := f.eng.Threads(f.ctx)

	out := f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}}).(map[string]any)
	if out["threadId"] != id {
		t.Fatalf("threadId = %v, want the named thread", out["threadId"])
	}
	after, _ := f.eng.Threads(f.ctx)
	if len(after) != len(before) {
		t.Fatalf("threads %d -> %d, want the one review thread", len(before), len(after))
	}

	st := f.state(id)
	if st.ReviewURL != prLink || st.ReviewAgents != 3 || len(st.Checkouts) != 1 {
		t.Fatalf("review = %q checkouts %+v agents %d", st.ReviewURL, st.Checkouts, st.ReviewAgents)
	}
	if st.Title != "Review #7, #8" {
		t.Fatalf("title = %q, want both numbers", st.Title)
	}
	if !f.exists(filepath.Join(st.Worktree.Path, "pr.txt")) || f.exists(filepath.Join(st.Worktree.Path, "pr-8.txt")) {
		t.Fatal("the first request's worktree does not hold request 7")
	}
	second := st.Checkouts[0]
	if second.URL != prLink8 || second.Title != "Review #8" || !f.exists(filepath.Join(second.Worktree.Path, "pr-8.txt")) {
		t.Fatalf("second checkout = %+v, want a checkout of request 8", second)
	}
	if reqs := st.ReviewRequests(); len(reqs) != 2 || reqs[1].URL != prLink8 {
		t.Fatalf("review requests = %+v", reqs)
	}
	if f.exists(filepath.Join(f.repo, "pr.txt")) || f.exists(filepath.Join(f.repo, "pr-8.txt")) {
		t.Fatal("the project's own checkout was switched")
	}
}

// Every head is fetched before anything is cut: one bad link fails the whole
// call and leaves no thread, worktree or branch behind.
func TestReviewOpenManyFailsWholeOnOneBadLink(t *testing.T) {
	f, id := newReviewFixture(t)
	before, _ := f.eng.Threads(f.ctx)

	if _, err := f.call("review.openMany", map[string]any{
		"threadId": id, "urls": []string{prLink, "https://github.com/o/r/pull/99"},
	}); err == nil || !strings.Contains(err.Error(), "#99") {
		t.Fatalf("a request origin does not have: err = %v", err)
	}
	after, _ := f.eng.Threads(f.ctx)
	if len(after) != len(before) || f.state(id).Worktree != nil || len(f.state(id).Checkouts) != 0 {
		t.Fatalf("a refused review left threads %d -> %d, worktree %+v", len(before), len(after), f.state(id).Worktree)
	}
	if n := leftWorktrees(f); n != 0 {
		t.Fatalf("a refused review left %d worktree directories", n)
	}
}

// A checkout that cannot be cut after another was cut removes the one already
// made, branch and directory both, and the error names its link.
func TestReviewOpenManyRemovesTheCheckoutsItCut(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)

	// Pull request 8 fetches, but its head reads back as a commit that does not
	// exist, so its checkout fails after pull request 7 was cut.
	const missing = "1111111111111111111111111111111111111111"
	inner := f.disp.forge.Run
	corrupt := false
	f.disp.forge.Run = func(ctx context.Context, dir, name string, args ...string) ([]byte, string, error) {
		joined := strings.Join(args, " ")
		if strings.HasPrefix(joined, "fetch ") && strings.Contains(joined, "pull/8/head") {
			corrupt = true
		}
		if corrupt && joined == "rev-parse --verify FETCH_HEAD" {
			corrupt = false
			return []byte(missing + "\n"), "", nil
		}
		return inner(ctx, dir, name, args...)
	}

	_, err := f.call("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})
	if err == nil || !strings.Contains(err.Error(), "pull/8") {
		t.Fatalf("err = %v, want the failed link named", err)
	}
	if st := f.state(id); st.Worktree != nil || len(st.Checkouts) != 0 || !st.Interview {
		t.Fatalf("the review changed: worktree %+v checkouts %+v", st.Worktree, st.Checkouts)
	}
	if n := leftWorktrees(f); n != 0 {
		t.Fatalf("a failed review left %d worktree directories", n)
	}
	if b := branchesOf(t, f.repo); b != "" {
		t.Fatalf("a failed review left branches %q", b)
	}
}

// review.branch reads each request: index 0 is the thread's own, index 1 the
// checkout of the second request. An index past the last is refused.
func TestReviewBranchReadsEachRequest(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})

	first := f.mustCall("review.branch", map[string]any{"threadId": id}).(map[string]any)
	if d := first["diff"].(gitdiff.Diff); len(d.Files) != 1 || d.Files[0].Path != "pr.txt" || first["url"] != prLink {
		t.Fatalf("review.branch index 0 = %+v", first)
	}
	second := f.mustCall("review.branch", map[string]any{"threadId": id, "index": 1}).(map[string]any)
	if d := second["diff"].(gitdiff.Diff); len(d.Files) != 1 || d.Files[0].Path != "pr-8.txt" || second["url"] != prLink8 {
		t.Fatalf("review.branch index 1 = %+v, want request 8's diff", second)
	}
	if _, err := f.call("review.branch", map[string]any{"threadId": id, "index": 2}); err == nil {
		t.Fatal("an index past the review's requests was accepted")
	}
}

// A fix of a finding in request 8 alone is cut from request 8's branch, and
// carries no checkout beside it.
func TestReviewFixOfOneRequestIsCutFromIt(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.withTurns()
	f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})

	out := f.mustCall("review.fix", map[string]any{
		"threadId": id, "task": "Fix eight", "title": "Fix eight", "kind": "thread",
		"findings": []map[string]any{{"key": "pr-8.txt:1:nil", "title": "Nil", "pr": 8}},
	}).(map[string]any)
	child := f.state(out["threadId"].(contracts.ThreadID))
	if child.Worktree == nil || !f.exists(filepath.Join(child.Worktree.Path, "pr-8.txt")) || f.exists(filepath.Join(child.Worktree.Path, "pr.txt")) {
		t.Fatalf("fix worktree = %+v, want request 8's checkout", child.Worktree)
	}
	if child.Worktree.Base != "main" || len(child.Checkouts) != 0 {
		t.Fatalf("fix base %q checkouts %+v", child.Worktree.Base, child.Checkouts)
	}
}

// A fix that spans both requests gets a checkout for each.
func TestReviewFixSpanningRequestsGetsEachCheckout(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.withTurns()
	f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})

	out := f.mustCall("review.fix", map[string]any{
		"threadId": id, "task": "Fix both", "title": "Fix both", "kind": "thread",
		"findings": []map[string]any{
			{"key": "pr.txt:1:a", "title": "a", "pr": 7},
			{"key": "pr-8.txt:1:b", "title": "b", "pr": 8},
		},
	}).(map[string]any)
	child := f.state(out["threadId"].(contracts.ThreadID))
	if child.Worktree == nil || !f.exists(filepath.Join(child.Worktree.Path, "pr.txt")) {
		t.Fatalf("fix worktree = %+v, want request 7's checkout", child.Worktree)
	}
	if len(child.Checkouts) != 1 || !f.exists(filepath.Join(child.Checkouts[0].Worktree.Path, "pr-8.txt")) {
		t.Fatalf("fix checkouts = %+v, want request 8's checkout", child.Checkouts)
	}
}

// Deleting the review removes every checkout it owns.
func TestDeleteReviewRemovesItsCheckouts(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})
	st := f.state(id)
	own, extra := st.Worktree.Path, st.Checkouts[0].Worktree.Path

	f.mustCall("thread.delete", map[string]any{"threadId": id, "removeWorktree": true})
	if f.exists(own) || f.exists(extra) {
		t.Fatal("delete with removeWorktree left a checkout behind")
	}
}

// A dirty checkout refuses the delete, and nothing is removed.
func TestDeleteReviewKeepsEveryCheckoutWhenOneIsDirty(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})
	st := f.state(id)
	own, extra := st.Worktree.Path, st.Checkouts[0].Worktree.Path
	if err := os.WriteFile(filepath.Join(extra, "pr-8.txt"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := f.call("thread.delete", map[string]any{"threadId": id, "removeWorktree": true}); err == nil {
		t.Fatal("delete removed a dirty checkout")
	}
	if !f.exists(own) || !f.exists(extra) {
		t.Fatal("a refused delete removed a checkout")
	}
}

// A checkout whose directory is gone is cut again from its branch before the
// review's next turn, and the worktree listing names the review as its owner.
func TestLostCheckoutIsCutAgainFromItsBranch(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})
	st := f.state(id)
	extra := st.Checkouts[0].Worktree.Path
	if err := os.RemoveAll(extra); err != nil {
		t.Fatal(err)
	}

	if err := f.disp.ensureWorktree(f.ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if !f.exists(filepath.Join(extra, "pr-8.txt")) {
		t.Fatal("the lost checkout was not cut again")
	}

	list := f.mustCall("worktree.list", map[string]any{"projectId": st.ProjectID}).([]WorktreeView)
	for _, row := range list {
		if row.Path == extra && (len(row.ThreadIDs) != 1 || row.ThreadIDs[0] != id) {
			t.Fatalf("worktree %s owners = %v, want the review", extra, row.ThreadIDs)
		}
	}
}

// A checkout the user removed stays removed: the review's next turn does not cut
// it again, and the thread no longer lists it.
func TestRemovedCheckoutIsNotCutAgain(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})
	st := f.state(id)
	extra := st.Checkouts[0].Worktree.Path

	f.mustCall("worktree.remove", map[string]any{"projectId": st.ProjectID, "path": extra})
	if f.exists(extra) {
		t.Fatal("worktree.remove left the checkout on disk")
	}
	if err := f.disp.ensureWorktree(f.ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if f.exists(extra) {
		t.Fatal("the review's next turn cut a removed checkout again")
	}
	if n := len(f.state(id).Checkouts); n != 0 {
		t.Fatalf("thread still lists %d checkouts after the user removed one", n)
	}
}

// The review's fingerprint moves with an extra checkout, so review.changed
// reaches a client when request 8 gets a commit.
func TestReviewFingerprintCoversEveryCheckout(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink, prLink8}})
	before, err := f.disp.reviewFingerprint(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.state(id).Checkouts[0].Worktree.Path, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "--allow-empty", "-m", "more")
	after, err := f.disp.reviewFingerprint(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("a commit in the second checkout did not move the review's fingerprint")
	}
}

// Titles and involved requests are pure: one request keeps its own title,
// several share a number list, and a fix names the requests it covers.
func TestReviewTitlesAndInvolvedRequests(t *testing.T) {
	if got := reviewTitles([]scm.RequestHead{{RequestURL: scm.RequestURL{Number: 8}, Title: "Add PR view"}}); got != "Review #8: Add PR view" {
		t.Fatalf("one request title = %q", got)
	}
	if got := reviewTitles([]scm.RequestHead{{RequestURL: scm.RequestURL{Number: 7}}, {RequestURL: scm.RequestURL{Number: 8}}}); got != "Review #7, #8" {
		t.Fatalf("two request title = %q", got)
	}

	all := []contracts.Checkout{{URL: prLink}, {URL: prLink8}}
	if got := involvedRequests(all, []contracts.ReviewFinding{{PR: 8}}); len(got) != 1 || got[0].URL != prLink8 {
		t.Fatalf("finding in 8 involves %+v", got)
	}
	if got := involvedRequests(all, []contracts.ReviewFinding{{Key: "x"}}); len(got) != 2 {
		t.Fatalf("unnamed finding involves %+v, want all", got)
	}
	if got := involvedRequests(all, []contracts.ReviewFinding{{PR: 99}}); len(got) != 2 {
		t.Fatalf("unknown request involves %+v, want all", got)
	}
}

// The checkouts section names every request's number, link, directory and branch.
func TestCheckoutsSectionNamesEveryRequest(t *testing.T) {
	section := checkoutsSection([]contracts.Checkout{
		{URL: prLink, Worktree: contracts.WorktreeRef{Path: "/wt/7", Branch: "agenttunnel/a"}},
		{URL: prLink8, Worktree: contracts.WorktreeRef{Path: "/wt/8", Branch: "agenttunnel/b"}},
	})
	for _, want := range []string{"## Checkouts", "PR #7 " + prLink + ": directory /wt/7, branch agenttunnel/a", "PR #8 " + prLink8 + ": directory /wt/8, branch agenttunnel/b"} {
		if !strings.Contains(section, want) {
			t.Fatalf("section lacks %q:\n%s", want, section)
		}
	}
}

// Links are trimmed, named once, and opened 1 to MaxReviewBatch at a time; a
// title is "Review #N" with the request's title when it has one. Both are pure.
func TestReviewLinksAndTitles(t *testing.T) {
	got, err := reviewLinks([]string{" a ", "b"})
	if err != nil || len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("reviewLinks = %q, %v", got, err)
	}
	for name, urls := range map[string][]string{
		"empty":    {},
		"repeated": {"a", " a "},
		"blank":    {"a", " "},
		"too many": tooManyLinks(),
		// The same request spelled two ways is still one request: the trailing
		// slash and the host's case are not part of its identity.
		"repeated request": {
			"https://github.com/o/r/pull/1",
			"https://GitHub.com/o/r/pull/1/",
		},
	} {
		if _, err := reviewLinks(urls); err == nil {
			t.Fatalf("%s batch was accepted", name)
		}
	}
	// Distinct requests in one repository are two checkouts, so the identity
	// check must not collapse them down to their repository.
	if got, err := reviewLinks([]string{
		"https://github.com/o/r/pull/1",
		"https://github.com/o/r/pull/2",
	}); err != nil || len(got) != 2 {
		t.Fatalf("two distinct requests = %q, %v", got, err)
	}
	if title := reviewTitle(scm.RequestHead{RequestURL: scm.RequestURL{Number: 8}}); title != "Review #8" {
		t.Fatalf("untitled request = %q", title)
	}
	if title := reviewTitle(scm.RequestHead{RequestURL: scm.RequestURL{Number: 8}, Title: "Add PR view"}); title != "Review #8: Add PR view" {
		t.Fatalf("titled request = %q", title)
	}
}

// tooManyLinks is one more distinct request than a review takes.
func tooManyLinks() []string {
	out := make([]string, contracts.MaxReviewBatch+1)
	for i := range out {
		out[i] = fmt.Sprintf("https://github.com/o/r/pull/%d", i+1)
	}
	return out
}
