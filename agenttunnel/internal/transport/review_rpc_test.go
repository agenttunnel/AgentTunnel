package transport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
)

const prLink = "https://github.com/o/r/pull/7"

// reviewFixture is a project whose origin holds main and a pull request head at
// refs/pull/7/head, the way GitHub keeps one. Origin is reported as o/r on
// github.com so the link matches; every git command still runs for real.
func newReviewFixture(t *testing.T) (*wtFixture, contracts.ThreadID) {
	t.Helper()
	f := newWorktreeFixture(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	gitRun(t, filepath.Dir(origin), "init", "-q", "--bare", "-b", "main", origin)
	gitRun(t, f.repo, "remote", "add", "origin", origin)
	gitRun(t, f.repo, "push", "-q", "-u", "origin", "main")

	gitRun(t, f.repo, "checkout", "-q", "-b", "the-pr")
	if err := os.WriteFile(filepath.Join(f.repo, "pr.txt"), []byte("the change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.repo, "add", "pr.txt")
	gitRun(t, f.repo, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "the pr")
	gitRun(t, f.repo, "push", "-q", "origin", "HEAD:refs/pull/7/head")
	gitRun(t, f.repo, "checkout", "-q", "main")
	gitRun(t, f.repo, "branch", "-q", "-D", "the-pr")

	live := scm.Live()
	f.disp.forge = scm.Client{LookPath: live.LookPath, Run: func(ctx context.Context, dir, name string, args ...string) ([]byte, string, error) {
		switch {
		case name == "git" && strings.Join(args, " ") == "remote get-url origin":
			return []byte("git@github.com:o/r.git\n"), "", nil
		case name == "gh" || name == "glab":
			return nil, "not installed", errors.New("exit 1")
		}
		return live.Run(ctx, dir, name, args...)
	}}

	out := f.mustCall("thread.open", map[string]any{"dir": f.repo})
	id := out.(map[string]any)["threadId"].(contracts.ThreadID)
	f.mustCall("thread.setSolo", map[string]any{"threadId": id, "harness": "claude"})
	f.mustCall("thread.setInterview", map[string]any{"threadId": id, "enabled": true})
	return f, id
}

// A link opens the request's head in a worktree of its own: the project's
// checkout stays on main, and the review shows the request's diff against it.
func TestReviewOpenChecksOutThePullRequestHead(t *testing.T) {
	f, id := newReviewFixture(t)

	f.mustCall("review.open", map[string]any{"threadId": id, "url": prLink})

	st := f.state(id)
	if !st.Interview || st.ReviewURL != prLink {
		t.Fatalf("interview = %v, url = %q", st.Interview, st.ReviewURL)
	}
	if st.Worktree == nil || st.Worktree.Base != "main" || !f.exists(filepath.Join(st.Worktree.Path, "pr.txt")) {
		t.Fatalf("worktree = %+v, want a checkout of the request head", st.Worktree)
	}
	if f.exists(filepath.Join(f.repo, "pr.txt")) {
		t.Fatal("the project's own checkout was switched")
	}

	// The turn-start gate leaves a review's worktree alone.
	if err := f.disp.ensureWorktree(f.ctx, id, ""); err != nil {
		t.Fatal(err)
	}

	res := f.mustCall("review.branch", map[string]any{"threadId": id}).(map[string]any)
	diff := res["diff"].(gitdiff.Diff)
	if res["base"] != "origin/main" || res["url"] != prLink || len(diff.Files) != 1 || diff.Files[0].Path != "pr.txt" || diff.Raw != "" {
		t.Fatalf("review.branch = %+v", res)
	}
}

func TestReviewOpenRefusesWhatItCannotReview(t *testing.T) {
	f, id := newReviewFixture(t)

	if _, err := f.call("review.open", map[string]any{"threadId": id, "url": "https://github.com/someone/else/pull/7"}); err == nil || !strings.Contains(err.Error(), "someone/else") {
		t.Fatalf("a link to another repository: err = %v", err)
	}
	if _, err := f.call("review.open", map[string]any{"threadId": id, "url": "https://github.com/o/r/pull/99"}); err == nil || !strings.Contains(err.Error(), "#99") {
		t.Fatalf("a request origin does not have: err = %v", err)
	}
	if f.state(id).Worktree != nil || f.exists(filepath.Join(f.repo+".worktrees")) {
		t.Fatal("a refused link left a worktree behind")
	}

	f.mustCall("review.open", map[string]any{"threadId": id, "url": prLink})
	if _, err := f.call("review.open", map[string]any{"threadId": id, "url": prLink}); err == nil {
		t.Fatal("a review opens one request")
	}

	plain := f.createThread("plain", false)
	if _, err := f.call("review.open", map[string]any{"threadId": plain, "url": prLink}); err == nil {
		t.Fatal("a thread not in review mode must not open a request")
	}
}

// A fix in a new thread starts from the reviewed branch, so it sits on top of
// the request. A fix in a subthread shares the review's checkout, which only a
// review with a checkout of its own can offer.
func TestReviewFixStartsFromTheReviewedBranch(t *testing.T) {
	f, id := newReviewFixture(t)

	// Reviewing the project's own branch: no checkout of its own to share.
	if _, err := f.call("review.fix", map[string]any{"threadId": id, "task": "fix it", "subthread": true}); err == nil || !strings.Contains(err.Error(), "new thread") {
		t.Fatalf("subthread without a worktree: err = %v", err)
	}

	f.mustCall("review.open", map[string]any{"threadId": id, "url": prLink})
	if _, err := f.call("review.fix", map[string]any{"threadId": id, "task": "  "}); err == nil {
		t.Fatal("a fix needs a task")
	}

	// No orchestrator is wired in this fixture, so the new thread is created and
	// then its first turn is refused; what matters here is where it was cut.
	_, err := f.call("review.fix", map[string]any{"threadId": id, "task": "Guard the nil case in pr.txt", "title": "Guard nil"})
	if err == nil || !strings.Contains(err.Error(), "was created") {
		t.Fatalf("err = %v", err)
	}
	var child *contracts.WorktreeRef
	ids, _ := f.eng.Threads(f.ctx)
	for _, other := range ids {
		if st := f.state(other); st.Title == "Guard nil" {
			child = st.Worktree
		}
	}
	if child == nil || !f.exists(filepath.Join(child.Path, "pr.txt")) || child.Base != "main" {
		t.Fatalf("fix worktree = %+v, want a branch cut from the request head", child)
	}
}

// A group of findings handed to one fix is recorded on the review, and the
// fix thread's summary names the review and the findings it was given.
func TestReviewFixLinksFindingsBothWays(t *testing.T) {
	f, id := newReviewFixture(t)
	f.withTurns()
	f.mustCall("review.open", map[string]any{"threadId": id, "url": prLink})

	group := []map[string]any{
		{"key": "pr.txt:1:nil guard", "title": "Nil guard"},
		{"key": "pr.txt:2:missing test", "title": "Missing test"},
	}
	out := f.mustCall("review.fix", map[string]any{
		"threadId": id, "task": "Fix both", "title": "Fix 2 findings", "kind": "thread", "findings": group,
	})
	fix := out.(map[string]any)["threadId"].(contracts.ThreadID)
	out = f.mustCall("review.fix", map[string]any{
		"threadId": id, "task": "Rename the file", "kind": "subthread",
	})
	sub := out.(map[string]any)["threadId"].(contracts.ThreadID)

	links := f.state(id).ReviewFixes
	if len(links) != 2 || links[0].ThreadID != fix || links[0].Kind != contracts.ReviewFixThread || len(links[0].Findings) != 2 {
		t.Fatalf("review fixes = %+v", links)
	}
	if links[1].ThreadID != sub || links[1].Kind != contracts.ReviewFixSubthread ||
		len(links[1].Findings) != 1 || !strings.HasPrefix(links[1].Findings[0].Key, "custom:") || links[1].Findings[0].Title != "Rename the file" {
		t.Fatalf("custom fix link = %+v", links[1])
	}

	rows := f.mustCall("thread.list", map[string]any{}).([]ThreadSummary)
	for _, r := range rows {
		switch r.ID {
		case fix:
			if len(r.FixOf) != 1 || r.FixOf[0].ReviewID != id || len(r.FixOf[0].Findings) != 2 || r.FixOf[0].Findings[1].Title != "Missing test" {
				t.Fatalf("fix thread origin = %+v", r.FixOf)
			}
		case id:
			if r.FixOf != nil {
				t.Fatalf("the review itself fixes nothing: %+v", r.FixOf)
			}
		}
	}

	if _, err := f.call("review.fix", map[string]any{"threadId": id, "task": "x", "kind": "elsewhere"}); err == nil {
		t.Fatal("an unknown kind must be refused")
	}
}
