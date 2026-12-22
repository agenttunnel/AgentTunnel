package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

// newPublishFixture is a project and a review thread on it, with every command
// the daemon would run answered by reply: no repository and no real forge.
// posts counts the calls to the forge.
func newPublishFixture(t *testing.T, reply func(args []string) ([]byte, string, error)) (f *wtFixture, id contracts.ThreadID, posts *atomic.Int32) {
	t.Helper()
	ctx := context.Background()
	eng := domain.NewEngine(domain.NewMemoryStore(), nil)
	eng.Start(ctx)
	t.Cleanup(eng.Close)
	st := settings.New(t.TempDir())
	st.AddProject(settings.Project{ID: "p1", Name: "proj", Path: t.TempDir()})
	disp := NewDispatcher(DispatcherDeps{Engine: eng, Logs: logstore.New(t.TempDir()), Settings: st})
	posts = &atomic.Int32{}
	disp.forge = scm.Client{
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Run: func(_ context.Context, _, name string, args ...string) ([]byte, string, error) {
			if name != "gh" || args[0] != "api" {
				return nil, "unscripted: " + name, errors.New("exit 1")
			}
			posts.Add(1)
			return reply(args)
		},
	}
	f = &wtFixture{t: t, ctx: ctx, eng: eng, disp: disp, projectID: "p1"}
	id = f.createThread("review", false)
	f.mustCall("thread.setSolo", map[string]any{"threadId": id, "harness": "claude"})
	f.mustCall("thread.setInterview", map[string]any{"threadId": id, "enabled": true})
	return f, id, posts
}

// openRequest records the request the review was opened on, without a checkout.
func openRequest(f *wtFixture, id contracts.ThreadID) {
	f.t.Helper()
	on := true
	if err := f.eng.Dispatch(f.ctx, contracts.Command{Type: contracts.CmdInterviewSet, ThreadID: id, Interview: &on, ReviewURL: prLink}); err != nil {
		f.t.Fatal(err)
	}
}

func findingParam(key, title string) map[string]any {
	// No file, so the post is a single call.
	return map[string]any{"key": key, "severity": "high", "file": "", "line": 0, "title": title, "detail": ""}
}

func publishParams(id contracts.ThreadID, key string) map[string]any {
	return map[string]any{"threadId": id, "finding": findingParam(key, "Nil guard")}
}

func TestReviewPublishPostsAFindingOnce(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	f, id, posts := newPublishFixture(t, func(_ []string) ([]byte, string, error) {
		entered <- struct{}{}
		<-release
		return []byte(`{"html_url":"` + prLink + `#issuecomment-1"}`), "", nil
	})
	if _, err := f.call("review.publish", publishParams(id, "k")); err == nil || !strings.Contains(err.Error(), "not opened on") {
		t.Fatalf("a review with no request: err = %v", err)
	}
	plain := f.createThread("plain", false)
	if _, err := f.call("review.publish", publishParams(plain, "k")); err == nil || !strings.Contains(err.Error(), "not in review mode") {
		t.Fatalf("not a review: err = %v", err)
	}
	openRequest(f, id)

	first := make(chan error, 1)
	go func() {
		_, err := f.call("review.publish", publishParams(id, "k"))
		first <- err
	}()
	<-entered
	if _, err := f.call("review.publish", publishParams(id, "k")); err == nil || !strings.Contains(err.Error(), "being published") {
		t.Fatalf("a concurrent publish: err = %v", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if _, err := f.call("review.publish", publishParams(id, "k")); err == nil || !strings.Contains(err.Error(), "already published") {
		t.Fatalf("a repeat publish: err = %v", err)
	}

	got := f.state(id).ReviewPublished
	want := contracts.ReviewFindingPublished{Key: "k", URL: prLink + "#issuecomment-1"}
	if posts.Load() != 1 || len(got) != 1 || got[0] != want {
		t.Fatalf("posts = %d, published = %+v", posts.Load(), got)
	}
}

func TestReviewPublishRecordsNothingWhenThePostFails(t *testing.T) {
	f, id, posts := newPublishFixture(t, func(_ []string) ([]byte, string, error) {
		return nil, "gh: Server Error (HTTP 500)", errors.New("exit 1")
	})
	openRequest(f, id)

	// The key is free again after a failure, so the second try reaches gh.
	for range 2 {
		if _, err := f.call("review.publish", publishParams(id, "k")); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("err = %v", err)
		}
	}
	if posts.Load() != 2 || len(f.state(id).ReviewPublished) != 0 {
		t.Fatalf("posts = %d, published = %+v", posts.Load(), f.state(id).ReviewPublished)
	}
}

func TestReviewPublishManyPostsEveryFindingOnce(t *testing.T) {
	var seq atomic.Int32
	f, id, posts := newPublishFixture(t, func(_ []string) ([]byte, string, error) {
		return []byte(fmt.Sprintf(`{"html_url":"%s#issuecomment-%d"}`, prLink, seq.Add(1))), "", nil
	})
	openRequest(f, id)
	out := f.mustCall("review.publishMany", map[string]any{
		"threadId": id,
		"findings": []any{findingParam("k1", "Nil guard"), findingParam("k2", "Missing test")},
	})
	results, ok := out.(map[string]any)["results"].([]reviewPublishResult)
	if !ok || len(results) != 2 {
		t.Fatalf("results = %#v", out)
	}
	if posts.Load() != 2 {
		t.Fatalf("posts = %d, want 2", posts.Load())
	}
	got := f.state(id).ReviewPublished
	if len(got) != 2 {
		t.Fatalf("published = %+v", got)
	}
	recorded := map[string]string{}
	for _, p := range got {
		recorded[p.Key] = p.URL
	}
	for i, wantKey := range []string{"k1", "k2"} {
		r := results[i]
		if r.Key != wantKey || r.Error != "" || r.URL == "" || recorded[r.Key] != r.URL {
			t.Fatalf("result %d = %+v, recorded = %+v", i, r, recorded)
		}
	}
	if recorded["k1"] == recorded["k2"] {
		t.Fatalf("both findings recorded the same URL: %+v", recorded)
	}
}

func TestReviewPublishManyRefusesBeforePosting(t *testing.T) {
	var seq atomic.Int32
	f, id, posts := newPublishFixture(t, func(_ []string) ([]byte, string, error) {
		return []byte(fmt.Sprintf(`{"html_url":"%s#issuecomment-%d"}`, prLink, seq.Add(1))), "", nil
	})
	openRequest(f, id)

	if _, err := f.call("review.publishMany", map[string]any{
		"threadId": id,
		"findings": []any{findingParam("k", "One"), findingParam("k", "Two")},
	}); err == nil || !strings.Contains(err.Error(), "listed twice") {
		t.Fatalf("duplicate key: err = %v", err)
	}
	if _, err := f.call("review.publishMany", map[string]any{"threadId": id, "findings": []any{}}); err == nil || !strings.Contains(err.Error(), "at least one finding") {
		t.Fatalf("empty batch: err = %v", err)
	}
	if _, err := f.call("review.publishMany", map[string]any{
		"threadId": id,
		"findings": []any{findingParam("k3", " ")},
	}); err == nil || !strings.Contains(err.Error(), "needs a key and a title") {
		t.Fatalf("untitled finding: err = %v", err)
	}
	if posts.Load() != 0 {
		t.Fatalf("posts before a valid batch = %d", posts.Load())
	}

	if _, err := f.call("review.publish", publishParams(id, "k1")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.call("review.publishMany", map[string]any{
		"threadId": id,
		"findings": []any{findingParam("k2", "Fresh"), findingParam("k1", "Repeated")},
	}); err == nil || !strings.Contains(err.Error(), "already published") {
		t.Fatalf("batch repeating a published key: err = %v", err)
	}
	if posts.Load() != 1 || len(f.state(id).ReviewPublished) != 1 {
		t.Fatalf("a refused batch posted: posts = %d, published = %+v", posts.Load(), f.state(id).ReviewPublished)
	}
}

func TestReviewPublishManyRefusesAnInFlightKey(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	f, id, posts := newPublishFixture(t, func(_ []string) ([]byte, string, error) {
		entered <- struct{}{}
		<-release
		return []byte(`{"html_url":"` + prLink + `#issuecomment-1"}`), "", nil
	})
	openRequest(f, id)
	first := make(chan error, 1)
	go func() {
		_, err := f.call("review.publish", publishParams(id, "k1"))
		first <- err
	}()
	<-entered
	if _, err := f.call("review.publishMany", map[string]any{
		"threadId": id,
		"findings": []any{findingParam("k2", "Fresh"), findingParam("k1", "In flight")},
	}); err == nil || !strings.Contains(err.Error(), "being published") {
		t.Fatalf("batch naming an in-flight key: err = %v", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 1 || len(f.state(id).ReviewPublished) != 1 {
		t.Fatalf("posts = %d, published = %+v", posts.Load(), f.state(id).ReviewPublished)
	}
}

func TestReviewPublishManyTargetsEachFindingsRequest(t *testing.T) {
	var seq atomic.Int32
	f, id, posts := newPublishFixture(t, func(args []string) ([]byte, string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "Nine finding") && !strings.Contains(joined, "issues/9/") {
			return nil, "posted to the wrong request", errors.New("exit 1")
		}
		if strings.Contains(joined, "Seven finding") && !strings.Contains(joined, "issues/7/") {
			return nil, "posted to the wrong request", errors.New("exit 1")
		}
		return []byte(fmt.Sprintf(`{"html_url":"%s#issuecomment-%d"}`, prLink, seq.Add(1))), "", nil
	})
	on, nine := true, 9
	if err := f.eng.Dispatch(f.ctx, contracts.Command{
		ID: f.disp.nextID(), Type: contracts.CmdInterviewSet, ThreadID: id, Interview: &on, ReviewURL: prLink,
		Checkouts: []contracts.Checkout{{
			URL:      "https://github.com/o/r/pull/9",
			Worktree: contracts.WorktreeRef{Path: t.TempDir(), Branch: "pr-9", Base: "main"},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	nineFinding := findingParam("k9", "Nine finding")
	nineFinding["pr"] = nine
	out := f.mustCall("review.publishMany", map[string]any{
		"threadId": id,
		"findings": []any{nineFinding, findingParam("k7", "Seven finding")},
	})
	results, ok := out.(map[string]any)["results"].([]reviewPublishResult)
	if !ok || len(results) != 2 {
		t.Fatalf("results = %#v", out)
	}
	for i, r := range results {
		if r.Error != "" || r.URL == "" {
			t.Fatalf("result %d = %+v", i, r)
		}
	}
	if posts.Load() != 2 || len(f.state(id).ReviewPublished) != 2 {
		t.Fatalf("posts = %d, published = %+v", posts.Load(), f.state(id).ReviewPublished)
	}
}

func TestReviewPublishManyReportsFailuresAndKeepsTheRest(t *testing.T) {
	var seq atomic.Int32
	f, id, posts := newPublishFixture(t, func(args []string) ([]byte, string, error) {
		if strings.Contains(strings.Join(args, " "), "Bad finding") {
			return nil, "gh: Server Error (HTTP 500)", errors.New("exit 1")
		}
		return []byte(fmt.Sprintf(`{"html_url":"%s#issuecomment-%d"}`, prLink, seq.Add(1))), "", nil
	})
	openRequest(f, id)
	out := f.mustCall("review.publishMany", map[string]any{
		"threadId": id,
		"findings": []any{findingParam("good", "Good finding"), findingParam("bad", "Bad finding")},
	})
	results, ok := out.(map[string]any)["results"].([]reviewPublishResult)
	if !ok || len(results) != 2 {
		t.Fatalf("results = %#v", out)
	}
	if r := results[0]; r.Key != "good" || r.URL == "" || r.Error != "" {
		t.Fatalf("good finding = %+v", r)
	}
	if r := results[1]; r.Key != "bad" || r.URL != "" || !strings.Contains(r.Error, "HTTP 500") {
		t.Fatalf("bad finding = %+v", r)
	}
	got := f.state(id).ReviewPublished
	if len(got) != 1 || got[0].Key != "good" || posts.Load() != 2 {
		t.Fatalf("posts = %d, published = %+v", posts.Load(), got)
	}
}
