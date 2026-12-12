package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// reviewCallOrder returns the methods the server saw, in order, so tests can
// assert the load-bearing call sequence of a review open.
func reviewCallOrder(s *scriptedServer) []string {
	s.callsMu.Lock()
	defer s.callsMu.Unlock()
	out := make([]string, len(s.calls))
	for i, c := range s.calls {
		out[i] = c.method
	}
	return out
}

// orderBefore reports whether a comes before b in the recorded calls, both
// present.
func orderBefore(order []string, a, b string) bool {
	ai, bi := -1, -1
	for i, m := range order {
		if m == a && ai < 0 {
			ai = i
		}
		if m == b && bi < 0 {
			bi = i
		}
	}
	return ai >= 0 && bi >= 0 && ai < bi
}

// tuiReviewViewSwaps registers only the review view, so Tab from a thread
// lands on it directly.
func tuiReviewViewOnly(t *testing.T) {
	t.Helper()
	view, ok := tuiViewByID(tuiViewReview)
	if !ok {
		t.Fatal("the review view is not registered")
	}
	tuiTestRegistry(t, view)
}

const openFenceReply = "```findings\n[{\"severity\":\"high\",\"file\":\"a.go\",\"line\":3,\"title\":\"Drop the nil guard\"}]\n```"

// The o flow on one link: prompt the link, pick the reviewer count (one, so
// agents is omitted), and send the opener — setInterview before the open,
// the open before the named thread's own first turn, because reviewPrecheck
// refuses an open on a thread with a message.
func TestTUIReviewOpenPR(t *testing.T) {
	tuiReviewViewOnly(t)
	s := tuiServer("th_1", "idle")
	s.results["thread.get"] = map[string]any{
		"exists": true, "soloRuntime": map[string]any{"harness": "claude"},
	}
	s.results["thread.setInterview"] = map[string]any{"ok": true}
	s.results["review.open"] = map[string]any{"worktree": map[string]any{"path": "/wt"}}
	s.results["thread.turn.start"] = map[string]any{"ok": true}
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	run.keys <- tuiKey{Kind: keyTab}
	run.term.waitNextDraw(t, containsLine("Review · the tui job"))
	run.keys <- tuiKey{Kind: keyRune, Rune: 'o'}
	run.term.waitNextDraw(t, containsLine("pull or merge request links"))
	typeLine(run.keys, "https://github.com/o/r/pull/7")
	run.term.waitNextDraw(t, containsLine("reviewers reading in parallel"))
	run.keys <- tuiKey{Kind: keyEnter} // one reviewer: agents omitted
	run.term.waitNextDraw(t, containsLine("opener"))
	run.keys <- tuiKey{Kind: keyEnter} // the pre-filled default opener

	var interview map[string]any
	if err := json.Unmarshal(s.waitCall(t, "thread.setInterview").params, &interview); err != nil {
		t.Fatal(err)
	}
	if interview["enabled"] != true {
		t.Fatalf("thread.setInterview = %v", interview)
	}
	if _, has := interview["agents"]; has {
		t.Fatalf("one reviewer must omit agents: %v", interview)
	}
	var opened struct {
		ThreadID string `json:"threadId"`
		URL      string `json:"url"`
	}
	if err := json.Unmarshal(s.waitCall(t, "review.open").params, &opened); err != nil {
		t.Fatal(err)
	}
	if opened.ThreadID != "th_1" || opened.URL != "https://github.com/o/r/pull/7" {
		t.Fatalf("review.open params = %+v", opened)
	}
	var turn struct {
		ThreadID string `json:"threadId"`
		Text     string `json:"text"`
		Detach   bool   `json:"detach"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.turn.start").params, &turn); err != nil {
		t.Fatal(err)
	}
	if turn.Text != tuiInterviewOpener || !turn.Detach || turn.ThreadID != "th_1" {
		t.Fatalf("the opener turn = %+v", turn)
	}
	order := reviewCallOrder(s)
	if !orderBefore(order, "thread.setInterview", "review.open") || !orderBefore(order, "review.open", "thread.turn.start") {
		t.Fatalf("call order = %v, want setInterview before the open before the opener turn", order)
	}
	// The notice lands on the open thread's transcript, under the tab.
	run.keys <- tuiKey{Kind: keyEsc}
	run.term.waitNextDraw(t, containsLine("review opened on th_1"))
}

// The o flow on several links is one batch: one review.openMany call — not
// one review.open per link — with the reviewer count named and the opener as
// the siblings' prompt, then the named thread's own first turn.
func TestTUIReviewOpenBatch(t *testing.T) {
	tuiReviewViewOnly(t)
	s := tuiServer("th_1", "idle")
	s.results["thread.get"] = map[string]any{
		"exists": true, "soloRuntime": map[string]any{"harness": "claude"},
	}
	s.results["thread.setInterview"] = map[string]any{"ok": true}
	s.results["review.openMany"] = map[string]any{"threadIds": []string{"th_1", "th_2", "th_3"}}
	s.results["thread.turn.start"] = map[string]any{"ok": true}
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	run.keys <- tuiKey{Kind: keyTab}
	run.term.waitNextDraw(t, containsLine("Review · the tui job"))
	run.keys <- tuiKey{Kind: keyRune, Rune: 'o'}
	run.term.waitNextDraw(t, containsLine("pull or merge request links"))
	typeLine(run.keys, "https://github.com/o/r/pull/7, https://gitlab.com/o/r/-/merge_requests/8")
	run.term.waitNextDraw(t, containsLine("reviewers reading in parallel"))
	run.keys <- tuiKey{Kind: keyDown}
	run.keys <- tuiKey{Kind: keyEnter} // two reviewers
	run.term.waitNextDraw(t, containsLine("opener"))
	run.keys <- tuiKey{Kind: keyEnter} // the default opener

	var interview map[string]any
	if err := json.Unmarshal(s.waitCall(t, "thread.setInterview").params, &interview); err != nil {
		t.Fatal(err)
	}
	if interview["enabled"] != true || interview["agents"] != float64(2) {
		t.Fatalf("thread.setInterview = %v, want agents 2", interview)
	}
	var batch struct {
		ThreadID string   `json:"threadId"`
		URLs     []string `json:"urls"`
		Prompt   string   `json:"prompt"`
	}
	if err := json.Unmarshal(s.waitCall(t, "review.openMany").params, &batch); err != nil {
		t.Fatal(err)
	}
	if batch.ThreadID != "th_1" || len(batch.URLs) != 2 || batch.URLs[0] != "https://github.com/o/r/pull/7" || batch.Prompt != tuiInterviewOpener {
		t.Fatalf("review.openMany params = %+v", batch)
	}
	for _, method := range []string{"review.open", "review.setSolo", "settings.get"} {
		if tuiCallCount(s, method) != 0 {
			t.Fatalf("%s was called on a batch open; the split calls belong to the single-link path", method)
		}
	}
	var turn struct {
		ThreadID string `json:"threadId"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.turn.start").params, &turn); err != nil {
		t.Fatal(err)
	}
	if turn.Text != tuiInterviewOpener || turn.ThreadID != "th_1" {
		t.Fatalf("the opener turn = %+v", turn)
	}
	order := reviewCallOrder(s)
	if !orderBefore(order, "thread.setInterview", "review.openMany") || !orderBefore(order, "review.openMany", "thread.turn.start") {
		t.Fatalf("call order = %v", order)
	}
	run.keys <- tuiKey{Kind: keyEsc}
	run.term.waitNextDraw(t, containsLine("opened 3 reviews"))
}

// f on a cursor finding hands it to a fix: the task editor opens pre-filled
// with the desktop's brief, the kind is asked, and review.fix carries both.
func TestTUIReviewFix(t *testing.T) {
	tuiReviewViewOnly(t)
	s := tuiServer("th_1", "idle")
	s.results["thread.get"] = map[string]any{
		"exists": true, "interview": true, "soloRuntime": map[string]any{"harness": "claude"},
		"messages": []map[string]any{
			{"author": "solo", "text": openFenceReply},
		},
		"reviewThreads": []any{},
	}
	s.results["review.watch"] = map[string]any{"ok": true}
	s.results["review.branch"] = map[string]any{"branch": "feat", "base": "main"}
	s.results["review.diff"] = map[string]any{"files": []any{}, "empty": true}
	s.results["thread.turn.start"] = map[string]any{"ok": true}
	s.results["review.fix"] = map[string]any{"threadId": "th_fix1234"}
	term := newTuiLoudTerm(100, 30)
	run := startTuiSession(t, s, "th_1", term, nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	run.keys <- tuiKey{Kind: keyTab}
	frame := run.term.waitNextDraw(t, containsLine("Drop the nil guard"))
	if !strings.Contains(frame, "branch feat vs main") {
		t.Fatalf("the branch header is missing:\n%s", frame)
	}

	// The cursor walks onto the finding row: header, blank, heading, finding.
	for range 3 {
		run.keys <- tuiKey{Kind: keyRune, Rune: 'j'}
	}
	run.keys <- tuiKey{Kind: keyRune, Rune: 'f'}
	run.term.waitNextDraw(t, containsLine("fix kind"))
	// The loud term's editor appended its own line to the pre-filled brief;
	// pick the subthread kind.
	run.keys <- tuiKey{Kind: keyEnter}
	var fix struct {
		ThreadID string                 `json:"threadId"`
		Task     string                 `json:"task"`
		Title    string                 `json:"title"`
		Kind     string                 `json:"kind"`
		Findings []tuiReviewFindingWire `json:"findings"`
	}
	if err := json.Unmarshal(s.waitCall(t, "review.fix").params, &fix); err != nil {
		t.Fatal(err)
	}
	if fix.ThreadID != "th_1" || fix.Kind != "subthread" || fix.Title != "Fix: Drop the nil guard" {
		t.Fatalf("review.fix = %+v", fix)
	}
	for _, want := range []string{"added in the editor", "Resolve this issue found while reviewing branch feat", "[high] Drop the nil guard", "Where: a.go:3"} {
		if !strings.Contains(fix.Task, want) {
			t.Fatalf("fix task missing %q:\n%s", want, fix.Task)
		}
	}
	if len(fix.Findings) != 1 || fix.Findings[0].Key != "a.go:3:drop the nil guard" {
		t.Fatalf("findings = %+v", fix.Findings)
	}
	run.keys <- tuiKey{Kind: keyEsc}
	run.term.waitNextDraw(t, containsLine("fix th_fix1234 started"))
}

// The review leaves drive the same flows with flags instead of prompts.
func TestReviewCLI(t *testing.T) {
	s := knobServer()
	s.results["thread.get"] = map[string]any{
		"exists": true, "soloRuntime": map[string]any{"harness": "claude"},
	}
	s.results["thread.setInterview"] = map[string]any{"ok": true}
	s.results["review.open"] = map[string]any{"worktree": map[string]any{"path": "/wt"}}
	s.results["review.openMany"] = map[string]any{"threadIds": []string{"th_abc123", "th_two234"}}
	s.results["thread.turn.start"] = map[string]any{"ok": true}
	s.results["review.branch"] = map[string]any{"branch": "feat", "base": "main", "url": "https://x/1"}
	s.results["review.fix"] = map[string]any{"threadId": "th_fix1234"}
	c := dialScripted(t, s)

	// One link: setInterview then the open then the opener turn.
	env, out := newUsageTestEnv()
	if err := renderReviewOpen(context.Background(), env, c, "th_abc", []string{"https://x/1"}, tuiInterviewOpener, 1, true); err != nil {
		t.Fatalf("renderReviewOpen: %v", err)
	}
	order := reviewCallOrder(s)
	if !orderBefore(order, "thread.setInterview", "review.open") || !orderBefore(order, "review.open", "thread.turn.start") {
		t.Fatalf("call order = %v", order)
	}
	if !strings.Contains(out.String(), "opened 1 review on th_abc123") {
		t.Fatalf("open output = %q", out.String())
	}

	// A batch: one review.openMany, not one open per link, and a named
	// prompt both becomes the siblings' prompt and the named thread's turn.
	env, _ = newUsageTestEnv()
	if err := renderReviewOpen(context.Background(), env, c, "th_abc", []string{"https://x/1", "https://x/2"}, "read these two", 2, true); err != nil {
		t.Fatalf("renderReviewOpen(batch): %v", err)
	}
	var batch struct {
		ThreadID string   `json:"threadId"`
		URLs     []string `json:"urls"`
		Prompt   string   `json:"prompt"`
	}
	if err := json.Unmarshal(s.waitCall(t, "review.openMany").params, &batch); err != nil {
		t.Fatal(err)
	}
	if batch.ThreadID != "th_abc123" || len(batch.URLs) != 2 || batch.Prompt != "read these two" {
		t.Fatalf("review.openMany = %+v", batch)
	}
	var interview map[string]any
	if err := json.Unmarshal(s.waitCall(t, "thread.setInterview").params, &interview); err != nil {
		t.Fatal(err)
	}
	if interview["agents"] != float64(2) {
		t.Fatalf("batch interview = %v, want agents 2", interview)
	}

	// --no-start leaves the named thread without its first turn.
	base := tuiCallCount(s, "thread.turn.start")
	env, _ = newUsageTestEnv()
	if err := renderReviewOpen(context.Background(), env, c, "th_abc", []string{"https://x/1"}, tuiInterviewOpener, 3, false); err != nil {
		t.Fatalf("renderReviewOpen(--no-start): %v", err)
	}
	s.waitCall(t, "review.open")
	if got := tuiCallCount(s, "thread.turn.start"); got != base {
		t.Fatalf("--no-start still started the named thread (%d turns started)", got-base)
	}

	// branch prints the branch lines, and the JSON form carries the diff.
	env, out = newUsageTestEnv()
	if err := renderReviewBranch(context.Background(), env, c, "th_abc"); err != nil {
		t.Fatalf("renderReviewBranch: %v", err)
	}
	for _, want := range []string{"th_abc123", "feat", "main", "https://x/1"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("branch output = %q, missing %q", out.String(), want)
		}
	}

	// fix carries the task, title, kind and findings exactly.
	env, out = newUsageTestEnv()
	findings := []tuiReviewFindingWire{{Key: "a.go:3:drop the nil guard", Title: "Drop the nil guard"}}
	if err := renderReviewFix(context.Background(), env, c, "th_abc", "the task", "the title", "subthread", findings); err != nil {
		t.Fatalf("renderReviewFix: %v", err)
	}
	var fix struct {
		ThreadID string                 `json:"threadId"`
		Task     string                 `json:"task"`
		Title    string                 `json:"title"`
		Kind     string                 `json:"kind"`
		Findings []tuiReviewFindingWire `json:"findings"`
	}
	if err := json.Unmarshal(s.waitCall(t, "review.fix").params, &fix); err != nil {
		t.Fatal(err)
	}
	if fix.ThreadID != "th_abc123" || fix.Task != "the task" || fix.Title != "the title" || fix.Kind != "subthread" || len(fix.Findings) != 1 {
		t.Fatalf("review.fix = %+v", fix)
	}
	if !strings.Contains(out.String(), "th_fix1234") {
		t.Fatalf("fix output = %q", out.String())
	}
}

// A thread that is not solo yet gets the interview's solo runtime first,
// from the same default the desktop wizard picks.
func TestReviewOpenSetsSoloFirst(t *testing.T) {
	s := knobServer()
	s.results["thread.get"] = map[string]any{"exists": true} // no soloRuntime yet
	s.results["settings.get"] = map[string]any{
		"lead":  map[string]any{"harness": "", "model": ""},
		"roles": []map[string]any{{"id": "orchestrator", "harness": "codex", "model": "gpt-5"}},
	}
	s.results["thread.setSolo"] = map[string]any{"ok": true}
	s.results["thread.setInterview"] = map[string]any{"ok": true}
	s.results["review.open"] = map[string]any{"worktree": map[string]any{"path": "/wt"}}
	s.results["thread.turn.start"] = map[string]any{"ok": true}
	env, _ := newUsageTestEnv()
	if err := renderReviewOpen(context.Background(), env, dialScripted(t, s), "th_abc", []string{"https://x/1"}, tuiInterviewOpener, 1, true); err != nil {
		t.Fatalf("renderReviewOpen: %v", err)
	}
	var solo struct {
		ThreadID string `json:"threadId"`
		Harness  string `json:"harness"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.setSolo").params, &solo); err != nil {
		t.Fatal(err)
	}
	if solo.ThreadID != "th_abc123" || solo.Harness != "codex" {
		t.Fatalf("thread.setSolo = %+v, want the orchestrator role's harness", solo)
	}
	order := reviewCallOrder(s)
	if !orderBefore(order, "thread.setSolo", "thread.setInterview") {
		t.Fatalf("call order = %v, want solo before the interview", order)
	}
}

// Usage errors name the flag that was wrong, before any daemon is reached.
func TestReviewCLIUsageErrors(t *testing.T) {
	env, _ := newUsageTestEnv()
	for name, tc := range map[string]struct {
		run  func(context.Context, *Env, []string) error
		args []string
		want string
	}{
		"no link":         {runReviewOpen, []string{"th_1"}, "usage"},
		"bad reviewers":   {runReviewOpen, []string{"th_1", "https://x/1", "--reviewers", "9"}, "1 to 4"},
		"unknown flag":    {runReviewOpen, []string{"th_1", "https://x/1", "--batch"}, "unknown flag"},
		"fix no task":     {runReviewFix, []string{"th_1", "--title", "t"}, "--task is required"},
		"fix no title":    {runReviewFix, []string{"th_1", "--task", "t"}, "--title is required"},
		"fix bad kind":    {runReviewFix, []string{"th_1", "--task", "t", "--title", "t", "--kind", "spool"}, "unknown fix kind"},
		"fix bad finding": {runReviewFix, []string{"th_1", "--task", "t", "--title", "t", "--finding", "nokey"}, "--finding takes"},
	} {
		if err := tc.run(context.Background(), env, tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want it to mention %q", name, err, tc.want)
		}
	}
}
