package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

func TestParsePullRequestURL(t *testing.T) {
	cases := []struct {
		in     string
		number int
		url    string
	}{
		{"https://github.com/o/r/pull/12", 12, "https://github.com/o/r/pull/12"},
		{"https://gitlab.com/g/p/-/merge_requests/4/", 4, "https://gitlab.com/g/p/-/merge_requests/4/"},
		{" https://github.com/o/r/pull/3?tab=files#diff ", 3, "https://github.com/o/r/pull/3"},
	}
	for _, tc := range cases {
		ref, err := parsePullRequestURL(tc.in)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if ref.Number != tc.number || ref.URL != tc.url {
			t.Fatalf("%q parsed to %+v, want number %d url %s", tc.in, ref, tc.number, tc.url)
		}
	}
	for _, bad := range []string{"", "o/r/pull/1", "ftp://github.com/o/r/pull/1", "https://github.com/o/r/issues/1", "https://github.com/o/r/pull/x", "https://github.com/o/r/pull/0"} {
		if _, err := parsePullRequestURL(bad); err == nil {
			t.Fatalf("%q accepted, want rejection", bad)
		}
	}
}

// An agent attaches each request it opens with `tool pr-attach`. Attaching
// keeps every request once, and a link that is not a request is refused in place.
func TestPRAttachToolCallKeepsEveryRequest(t *testing.T) {
	eng, disp := newCommandFixture(t)
	srv := httptest.NewServer(NewServer(disp, eng, disp.runner, "", toolbox.New(), nil).Handler())
	t.Cleanup(srv.Close)
	ctx := context.Background()

	attach := func(url string) int {
		t.Helper()
		status, _ := postReviewCall(t, srv.URL, map[string]any{
			"threadId": "t1", "agentId": "agent-exec", "kind": "pr-attach", "url": url,
		})
		return status
	}
	if status := attach("https://github.com/o/r/pull/1"); status != http.StatusOK {
		t.Fatalf("first attach status = %d", status)
	}
	if status := attach("https://github.com/o/r/pull/2"); status != http.StatusOK {
		t.Fatalf("second attach status = %d", status)
	}
	if status := attach("https://github.com/o/r/pull/1"); status != http.StatusOK {
		t.Fatalf("re-attach status = %d", status)
	}
	if status := attach("https://github.com/o/r/issues/9"); status != http.StatusBadRequest {
		t.Fatalf("non-request link status = %d, want 400", status)
	}

	state, _ := eng.State(ctx, "t1")
	want := []contracts.PullRequestRef{
		{Number: 1, URL: "https://github.com/o/r/pull/1"},
		{Number: 2, URL: "https://github.com/o/r/pull/2"},
	}
	if len(state.PullRequests) != len(want) || state.PullRequests[0] != want[0] || state.PullRequests[1] != want[1] {
		t.Fatalf("tracked = %+v, want %+v", state.PullRequests, want)
	}
}

// The panel's attach goes through pr.attach and reports the ref it recorded.
func TestPRAttachRPCRecordsRequest(t *testing.T) {
	eng, disp := newCommandFixture(t)
	ctx := context.Background()
	params, _ := json.Marshal(map[string]any{"threadId": "t1", "url": "https://gitlab.com/g/p/-/merge_requests/7"})
	raw, err := disp.Handle(ctx, Request{Method: "pr.attach", Params: params})
	if err != nil {
		t.Fatalf("pr.attach: %v", err)
	}
	ref, ok := raw.(contracts.PullRequestRef)
	if !ok || ref.Number != 7 {
		t.Fatalf("reply = %#v, want the attached ref", raw)
	}
	state, _ := eng.State(ctx, "t1")
	if len(state.PullRequests) != 1 || state.PullRequests[0].Number != 7 {
		t.Fatalf("tracked = %+v", state.PullRequests)
	}

	bad, _ := json.Marshal(map[string]any{"threadId": "t1", "url": "https://gitlab.com/g/p/-/issues/7"})
	if _, err := disp.Handle(ctx, Request{Method: "pr.attach", Params: bad}); err == nil {
		t.Fatal("pr.attach accepted an issue link")
	}
}
