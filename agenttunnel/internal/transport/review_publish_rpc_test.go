package transport

import (
	"context"
	"errors"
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
func newPublishFixture(t *testing.T, reply func() ([]byte, string, error)) (f *wtFixture, id contracts.ThreadID, posts *atomic.Int32) {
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
			return reply()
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

func publishParams(id contracts.ThreadID, key string) map[string]any {
	// No file, so the post is a single call.
	return map[string]any{"threadId": id, "finding": map[string]any{
		"key": key, "severity": "high", "file": "", "line": 0, "title": "Nil guard", "detail": "",
	}}
}

func TestReviewPublishPostsAFindingOnce(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	f, id, posts := newPublishFixture(t, func() ([]byte, string, error) {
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
	f, id, posts := newPublishFixture(t, func() ([]byte, string, error) {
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
