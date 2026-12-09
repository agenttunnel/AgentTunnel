package transport

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
)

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

// A batch opens one review thread per request. The thread the call names keeps
// the first request; every thread names the batch, which is the first id.
func TestReviewOpenManyOpensOneThreadPerRequest(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	f.mustCall("thread.setInterview", map[string]any{"threadId": id, "enabled": true, "agents": 3})

	out := f.mustCall("review.openMany", map[string]any{
		"threadId": id, "urls": []string{prLink, "https://github.com/o/r/pull/8"},
	}).(map[string]any)
	ids := out["threadIds"].([]contracts.ThreadID)
	if len(ids) != 2 || ids[0] != id {
		t.Fatalf("threadIds = %v, want the named thread first", ids)
	}

	first := f.state(id)
	if first.ReviewURL != prLink || first.ReviewBatch != string(id) || first.ReviewAgents != 3 {
		t.Fatalf("first review = %q batch %q agents %d", first.ReviewURL, first.ReviewBatch, first.ReviewAgents)
	}
	second := f.state(ids[1])
	if second.ReviewURL != "https://github.com/o/r/pull/8" || second.ReviewBatch != string(id) || second.ReviewAgents != 3 {
		t.Fatalf("sibling review = %q batch %q agents %d", second.ReviewURL, second.ReviewBatch, second.ReviewAgents)
	}
	if second.Title != "Review #8" || !second.Interview || second.SoloRuntime == nil {
		t.Fatalf("sibling = title %q interview %v solo %v", second.Title, second.Interview, second.SoloRuntime)
	}
	if second.Worktree == nil || !f.exists(filepath.Join(second.Worktree.Path, "pr-8.txt")) {
		t.Fatalf("sibling worktree = %+v, want a checkout of request 8", second.Worktree)
	}
	if f.exists(filepath.Join(f.repo, "pr.txt")) || f.exists(filepath.Join(f.repo, "pr-8.txt")) {
		t.Fatal("the project's own checkout was switched")
	}

	// Summaries carry the link and the batch for the list.
	list := f.mustCall("thread.list", map[string]any{}).([]ThreadSummary)
	for _, row := range list {
		if row.ID == ids[1] && (row.ReviewURL == "" || row.ReviewBatch != string(id)) {
			t.Fatalf("list row = %+v, want the sibling's link and batch", row)
		}
	}
}

// Every head is fetched before anything is created: one bad link fails the
// whole call and leaves no thread behind.
func TestReviewOpenManyFailsWholeOnOneBadLink(t *testing.T) {
	f, id := newReviewFixture(t)
	before, _ := f.eng.Threads(f.ctx)

	if _, err := f.call("review.openMany", map[string]any{
		"threadId": id, "urls": []string{prLink, "https://github.com/o/r/pull/99"},
	}); err == nil || !strings.Contains(err.Error(), "#99") {
		t.Fatalf("a request origin does not have: err = %v", err)
	}
	after, _ := f.eng.Threads(f.ctx)
	if len(after) != len(before) || f.state(id).Worktree != nil {
		t.Fatalf("a refused batch left threads %d -> %d, worktree %+v", len(before), len(after), f.state(id).Worktree)
	}
}

// A batch takes 1 to MaxReviewBatch requests, each named once. One request is
// an ordinary review: its thread is listed, and no batch is recorded.
func TestReviewOpenManyChecksItsLinks(t *testing.T) {
	f, id := newReviewFixture(t)

	for name, urls := range map[string][]string{
		"empty":    {},
		"repeated": {prLink, prLink},
		"too many": tooManyLinks(),
		"blank":    {prLink, "  "},
	} {
		if _, err := f.call("review.openMany", map[string]any{"threadId": id, "urls": urls}); err == nil {
			t.Fatalf("%s batch was accepted", name)
		}
	}

	out := f.mustCall("review.openMany", map[string]any{"threadId": id, "urls": []string{prLink}}).(map[string]any)
	if ids := out["threadIds"].([]contracts.ThreadID); len(ids) != 1 || ids[0] != id {
		t.Fatalf("threadIds = %v, want only the named thread", ids)
	}
	if st := f.state(id); st.ReviewURL != prLink || st.ReviewBatch != "" {
		t.Fatalf("single request review = %q batch %q", st.ReviewURL, st.ReviewBatch)
	}
}

// The reviewer count is set on the thread: omitting it keeps the count, and an
// out-of-range count is refused.
func TestSetInterviewReviewerCount(t *testing.T) {
	f, id := newReviewFixture(t)
	f.mustCall("review.open", map[string]any{"threadId": id, "url": prLink})

	f.mustCall("thread.setInterview", map[string]any{"threadId": id, "enabled": true, "agents": 4})
	f.mustCall("thread.setInterview", map[string]any{"threadId": id, "enabled": true})
	if st := f.state(id); st.ReviewAgents != 4 || st.ReviewURL != prLink {
		t.Fatalf("agents = %d url = %q after an omitted count", st.ReviewAgents, st.ReviewURL)
	}
	if _, err := f.call("thread.setInterview", map[string]any{"threadId": id, "enabled": true, "agents": contracts.MaxReviewAgents + 1}); err == nil {
		t.Fatal("a count above the maximum was accepted")
	}
}

// tooManyLinks is one more distinct request than a batch takes.
func tooManyLinks() []string {
	out := make([]string, contracts.MaxReviewBatch+1)
	for i := range out {
		out[i] = fmt.Sprintf("https://github.com/o/r/pull/%d", i+1)
	}
	return out
}

// Links are trimmed, named once, and batched 1 to MaxReviewBatch; a title is
// "Review #N" with the request's title when it has one. Both are pure.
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
	// Distinct requests in one repository are two review threads, so the
	// identity check must not collapse a batch down to its repository.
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
