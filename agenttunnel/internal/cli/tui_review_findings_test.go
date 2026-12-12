package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The findings port keeps the desktop's contract: closed ```findings fences
// only, a missing title or invalid JSON skipped, a repeated finding replaced,
// and the list worst first.

const findingA = "intro\n\n```findings\n[\n" +
	"{\"severity\":\"medium\",\"file\":\"a.go\",\"line\":10,\"title\":\"Second\",\"detail\":\"first pass\"},\n" +
	"{\"file\":\"a.go\",\"title\":\"No severity set\"}\n" +
	"]\n```\n\noutro"

const findingB = "```findings\n{not valid json\n```" // a broken fence is skipped whole

const findingC = "```findings\n[\n" +
	"{\"severity\":\"high\",\"file\":\"a.go\",\"line\":10,\"title\":\"Second\",\"detail\":\"revised detail\"},\n" +
	"{\"severity\":\"nit\",\"file\":\"a.go\",\"line\":0,\"title\":\"Whole file nit\"}\n" +
	"]\n```"

const findingOpen = "still streaming ```findings\n[{\"severity\":\"high\",\"file\":\"z.go\",\"line\":1,\"title\":\"Streaming\"}]"

func TestTuiParseFindings(t *testing.T) {
	got := tuiParseFindings([]string{findingA, findingB, findingC, findingOpen})
	if len(got) != 3 {
		t.Fatalf("findings = %d, want 3 (broken JSON skipped, open fence skipped):\n%+v", len(got), got)
	}
	// Worst first: the revised Second (high), then the unnamed-severity one
	// (low), then the whole-file nit. A later pass replaces the same key.
	if got[0].Title != "Second" || got[0].Severity != "high" || got[0].Detail != "revised detail" {
		t.Fatalf("first finding = %+v, want the revised high Second", got[0])
	}
	if got[1].Title != "No severity set" || got[1].Severity != "low" || got[1].Line != 0 {
		t.Fatalf("second finding = %+v, want a low finding about the whole file", got[1])
	}
	if got[2].Title != "Whole file nit" || got[2].Severity != "nit" {
		t.Fatalf("third finding = %+v", got[2])
	}
	if got[1].Key != "a.go:0:no severity set" {
		t.Fatalf("key = %q, want file:line:lowercase-title", got[1].Key)
	}
}

// tuiStripFindings takes the fences out so the prose can read as prose.
func TestTuiStripFindings(t *testing.T) {
	got := tuiStripFindings(findingA + "\n\n\n\ntail")
	if strings.Contains(got, "findings") || strings.Contains(got, "Second") {
		t.Fatalf("the fence survived: %q", got)
	}
	for _, want := range []string{"intro", "outro", "tail"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q missing from %q", want, got)
		}
	}
	if strings.Contains(got, "\n\n\n") {
		t.Fatalf("blank runs not squeezed: %q", got)
	}
}

// The fix brief names the review it came from and stays self-contained: one
// finding reads as one issue, several as a numbered list.
func TestTuiFixTaskAndTitle(t *testing.T) {
	one := tuiParseFindings([]string{findingC})[0]
	task := tuiFixTask([]tuiFinding{one}, tuiFixReview{URL: "https://x/1", Branch: "feat", Base: "main", Title: "Review #7"})
	for _, want := range []string{
		"Resolve this issue found while reviewing https://x/1 (branch feat, compared with main).",
		`the review thread "Review #7"`,
		"[high] Second",
		"Where: a.go:10",
	} {
		if !strings.Contains(task, want) {
			t.Fatalf("fix task missing %q:\n%s", want, task)
		}
	}
	if title := tuiFixTitle([]tuiFinding{one}); title != "Fix: Second" {
		t.Fatalf("fix title = %q", title)
	}
	all := tuiParseFindings([]string{findingC})
	if task = tuiFixTask(all, tuiFixReview{Branch: "feat", Base: "main"}); !strings.Contains(task, "Resolve these 2 issues") {
		t.Fatalf("group brief missing its count:\n%s", task)
	}
	for _, want := range []string{"1. [high] Second", "2. [nit] Whole file nit", "Where: a.go:10"} {
		if !strings.Contains(task, want) {
			t.Fatalf("group brief missing %q:\n%s", want, task)
		}
	}
}

// The branch header is the heavy read — its reply carries the whole base
// diff — so it is gated like the graph view's snapshot: the view's plain TTL
// renewal re-reads the comments but not the branch, and a review.changed
// push (or r) reads it again.
func TestTUIReviewBranchReadingIsEventDriven(t *testing.T) {
	view, ok := tuiViewByID(tuiViewReview)
	if !ok {
		t.Fatal("the review view is not registered")
	}
	tuiTestRegistry(t, view)
	m := tuiViewModel()
	c := &tuiFakeCaller{replies: map[string]string{
		"thread.get":    `{"exists":true,"interview":true,"messages":[{"author":"solo","text":"no fence"}],"reviewThreads":[]}`,
		"review.watch":  `{}`,
		"review.branch": `{"branch":"feat","base":"main","url":"https://x/1"}`,
		"review.diff":   `{"files":[],"empty":true}`,
	}}
	m.view = tuiViewReview
	v := tuiViewOf(t, tuiViewReview)
	v.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)
	counts := func() map[string]int {
		c.mu.Lock()
		defer c.mu.Unlock()
		out := map[string]int{}
		for _, call := range c.calls {
			out[call.method]++
		}
		return out
	}
	if got := counts()["review.branch"]; got != 1 {
		t.Fatalf("review.branch read %d times on the first load, want 1", got)
	}

	// A plain TTL renewal (the gate forced without a change) re-reads the
	// comments and the diff, never the branch. branchForced stays clear.
	st := tuiReviewOf(m)
	st.mu.Lock()
	st.gate.force = true
	st.mu.Unlock()
	v.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)
	after := counts()
	if after["review.branch"] != 1 {
		t.Fatalf("review.branch read %d times on a TTL renewal, want it gated", after["review.branch"])
	}
	if after["thread.get"] != 2 || after["review.diff"] != 2 {
		t.Fatalf("the cheap reads did not renew: %v", after)
	}

	// A review.changed push forces the branch back in, the way the session
	// loop's noteEvent sets it.
	m.noteEvent(Event{Method: "review.changed", Params: json.RawMessage(`{"threadId":"t1"}`)})
	v.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)
	if got := counts()["review.branch"]; got != 2 {
		t.Fatalf("review.branch read %d times after a change push, want the forced re-read", got)
	}
}

// review.watch is beaten on its own stamp — the desktop's interval, four
// times slower than the view's fetch — so a reload that only moved the diff
// does not beat it again.
func TestTUIReviewWatch(t *testing.T) {
	view, ok := tuiViewByID(tuiViewReview)
	if !ok {
		t.Fatal("the review view is not registered")
	}
	tuiTestRegistry(t, view)
	m := tuiViewModel()
	c := &tuiFakeCaller{replies: map[string]string{
		"thread.get":    `{"exists":true,"interview":true,"messages":[{"author":"solo","text":"no fence here"}],"reviewThreads":[]}`,
		"review.watch":  `{}`,
		"review.branch": `{"branch":"feat","base":"main","url":"https://x/1"}`,
		"review.diff":   `{"files":[],"empty":true}`,
	}}
	m.view = tuiViewReview
	v := tuiViewOf(t, tuiViewReview)
	v.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)

	// A reload inside the beat interval reads the branch again but leaves the
	// watch alone.
	tuiKeys(t, m, tuiViewReview, tuiKey{Kind: keyRune, Rune: 'r'})
	tuiDrainJobs(t, m, c)
	counts := map[string]int{}
	c.mu.Lock()
	for _, call := range c.calls {
		counts[call.method]++
	}
	c.mu.Unlock()
	if counts["review.watch"] != 1 {
		t.Fatalf("review.watch beaten %d times inside one interval, want 1", counts["review.watch"])
	}
	if counts["review.branch"] != 2 {
		t.Fatalf("review.branch read %d times across two fetches, want 2", counts["review.branch"])
	}

	// Once the interval has passed, a fetch beats it again.
	st := tuiReviewOf(m)
	st.mu.Lock()
	st.watchAt = time.Now().Add(-tuiReviewBeat - time.Second)
	st.mu.Unlock()
	tuiKeys(t, m, tuiViewReview, tuiKey{Kind: keyRune, Rune: 'r'})
	tuiDrainJobs(t, m, c)
	c.mu.Lock()
	watch, branch := 0, 0
	for _, call := range c.calls {
		switch call.method {
		case "review.watch":
			watch++
		case "review.branch":
			branch++
		}
	}
	c.mu.Unlock()
	if watch != 2 || branch != 3 {
		t.Fatalf("watch=%d branch=%d, want 2 beats over 3 reads", watch, branch)
	}
}
