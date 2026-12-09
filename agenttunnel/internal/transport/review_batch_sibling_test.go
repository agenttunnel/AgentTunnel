package transport

import (
	"context"
	"strings"
	"testing"
)

// A sibling that cannot be checked out fails the call, naming its link. The
// siblings created before it are kept, and no thread is made after it.
func TestReviewOpenManyKeepsTheSiblingsItCreated(t *testing.T) {
	f, id := newReviewFixture(t)
	addPullRequest(t, f, 8)
	addPullRequest(t, f, 9)

	// Pull request 8 fetches, but its head reads back as a commit that does not
	// exist, so its checkout fails after pull request 9 was created.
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

	_, err := f.call("review.openMany", map[string]any{
		"threadId": id, "urls": []string{prLink, "https://github.com/o/r/pull/9", "https://github.com/o/r/pull/8"},
	})
	if err == nil || !strings.Contains(err.Error(), "pull/8") {
		t.Fatalf("err = %v, want the failed link named", err)
	}

	rows := f.mustCall("thread.list", map[string]any{}).([]ThreadSummary)
	var created, failed int
	for _, row := range rows {
		switch {
		case row.ReviewURL == "https://github.com/o/r/pull/9" && row.ReviewBatch == string(id):
			created++
		case strings.HasSuffix(row.ReviewURL, "/pull/8"):
			failed++
		}
	}
	if created != 1 {
		t.Fatalf("created sibling threads = %d, want the one that was made before the failure", created)
	}
	if failed != 0 {
		t.Fatal("the failed sibling left a thread behind")
	}
	if first := f.state(id); first.ReviewBatch != string(id) {
		t.Fatalf("first review batch = %q, want %q", first.ReviewBatch, id)
	}
}
