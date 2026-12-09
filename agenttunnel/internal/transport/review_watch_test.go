package transport

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A review's checkout moving outside the agent is reported once per change: a
// look right after the client's beat reports nothing, an edit reports the
// review, and a review nobody has beaten for is no longer looked at.
func TestReviewWatchReportsCheckoutChanges(t *testing.T) {
	f, id := newReviewFixture(t)
	ctx := context.Background()
	f.mustCall("review.open", map[string]any{"threadId": id, "url": prLink})
	f.mustCall("review.watch", map[string]any{"threadId": id})

	now := time.Now()
	if got := f.disp.changedReviews(ctx, now); len(got) != 0 {
		t.Fatalf("a fresh watch reported %v before anything changed", got)
	}

	workdir := f.disp.threadWorkdir(ctx, id)
	if err := os.WriteFile(filepath.Join(workdir, "pr.txt"), []byte("edited outside the agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := f.disp.changedReviews(ctx, now); len(got) != 1 || got[0] != id {
		t.Fatalf("an edit reported %v, want the review once", got)
	}
	if got := f.disp.changedReviews(ctx, now); len(got) != 0 {
		t.Fatalf("the same change was reported twice: %v", got)
	}

	if got := f.disp.changedReviews(ctx, now.Add(reviewWatchTTL+time.Second)); len(got) != 0 {
		t.Fatalf("an unbeaten review is still watched: %v", got)
	}
	if got := f.disp.watch.live(now); len(got) != 0 {
		t.Fatalf("an expired review stayed in the watch set: %v", got)
	}
}
