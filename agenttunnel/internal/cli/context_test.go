package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The Context tab reads the thread's shared context and the environment's
// inherited one; edits, deletes and the undo write back through the exact
// entry RPCs.

const contextFence = "intro\n\n```mermaid\nflowchart LR\nA-->B\n```"

// contextThreadReplyJSON is the reply as a JSON string, for the fake caller.
func contextThreadReplyJSON(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(contextThreadReplyScript())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// contextThreadReplyScript is the thread.context.get reply the tests share,
// as a map so the fixture reads plainly.
func contextThreadReplyScript() map[string]any {
	return map[string]any{
		"keys": []map[string]any{
			{
				"key":  "design",
				"card": true,
				"entries": []map[string]any{
					{"index": 0, "author": "agent-design-1", "at": "2026-12-01T10:00:00Z", "value": contextFence},
				},
			},
			{
				"key":  "notes",
				"card": false,
				"entries": []map[string]any{
					{"index": 0, "author": "user", "at": "2026-12-01T11:00:00Z", "value": "first note"},
					{"index": 1, "author": "agent-1", "at": "2026-12-01T12:00:00Z", "value": "second note"},
				},
			},
		},
	}
}

// Rendering: a shared card marks its key, entries list one line each, and the
// inherited block sits dimmed below.
func TestTUIContextRendersKeysAndInherited(t *testing.T) {
	view, ok := tuiViewByID(tuiViewContext)
	if !ok {
		t.Fatal("the context view is not registered")
	}
	tuiTestRegistry(t, view)
	m := tuiViewModel()
	c := &tuiFakeCaller{replies: map[string]string{
		"thread.get":            contextThreadReplyJSON(t),
		"thread.context.get":    contextThreadReplyJSON(t),
		"context.inherited.get": `{"dir":"/at/inherited","guide":"be terse","log":"day 1","improvements":"","rules":[{"name":"style","body":"follow it"}]}`,
	}}
	m.view = tuiViewContext
	v := tuiViewOf(t, tuiViewContext)
	v.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)

	st := tuiContextOf(m)
	var got []string
	for _, row := range st.rows {
		if len(got) > 14 {
			break
		}
		got = append(got, row.plain())
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{"◆ design", "● notes", "intro", "second note", "Inherited context", "guide", "be terse", "rule", "style"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("context rows missing %q:\n%s", want, joined)
		}
	}

	// A missing inherited context keeps the keys and says so.
	c2 := &tuiFakeCaller{replies: map[string]string{
		"thread.get":         contextThreadReplyJSON(t),
		"thread.context.get": contextThreadReplyJSON(t),
	}}
	m2 := tuiViewModel()
	m2.view = tuiViewContext
	v.Load(context.Background(), c2, m2)
	tuiDrainJobs(t, m2, c2)
	st2 := tuiContextOf(m2)
	if len(st2.keys) != 2 {
		t.Fatalf("a missing inherited context lost the keys: %+v", st2.keys)
	}
	var joined2 strings.Builder
	for _, row := range st2.rows {
		if row != nil {
			joined2.WriteString(row.plain())
			joined2.WriteString("\n")
		}
	}
	if !strings.Contains(joined2.String(), "the inherited context is unavailable here") {
		t.Fatalf("a missing inherited context said nothing:\n%s", joined2.String())
	}
}

// Edits, deletes and the undo write the exact entry params: enter edits in
// $EDITOR, d deletes behind a confirm, and u puts the stashed entry back at
// its old index.
func TestTUIContextEntryWriteParams(t *testing.T) {
	view, ok := tuiViewByID(tuiViewContext)
	if !ok {
		t.Fatal("the context view is not registered")
	}
	tuiTestRegistry(t, view)
	s := tuiServer("th_1", "idle")
	s.results["thread.get"] = contextThreadReplyScript()
	s.results["thread.context.get"] = contextThreadReplyScript()
	s.results["thread.context.entry.save"] = map[string]any{"ok": true}
	s.results["thread.context.entry.delete"] = map[string]any{"ok": true}
	s.results["thread.context.entry.insert"] = map[string]any{"ok": true}
	term := newTuiLoudTerm(100, 30)
	run := startTuiSession(t, s, "th_1", term, nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	run.keys <- tuiKey{Kind: keyTab} // Threads -> Context
	frame := run.term.waitNextDraw(t, containsLine("◆ design"))
	if !strings.Contains(frame, "Context · the tui job") {
		t.Fatalf("context frame missing its title:\n%s", frame)
	}

	// The cursor walks onto the notes entry: design, its entry, a blank,
	// then the notes key and its first entry.
	for range 4 {
		run.keys <- tuiKey{Kind: keyRune, Rune: 'j'}
	}
	run.keys <- tuiKey{Kind: keyEnter}
	var saved struct {
		ThreadID string `json:"threadId"`
		Key      string `json:"key"`
		Index    int    `json:"index"`
		Value    string `json:"value"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.context.entry.save").params, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ThreadID != "th_1" || saved.Key != "notes" || saved.Index != 0 || !strings.Contains(saved.Value, "added in the editor") || !strings.Contains(saved.Value, "first note") {
		t.Fatalf("entry.save = %+v", saved)
	}
	// The next command queues only once the save run has landed.
	run.term.waitNextDraw(t, containsLine("entry saved"))

	// d twice deletes the entry the cursor holds.
	run.keys <- tuiKey{Kind: keyRune, Rune: 'd'}
	run.term.waitNextDraw(t, containsLine("press d again"))
	run.keys <- tuiKey{Kind: keyRune, Rune: 'd'}
	var removed struct {
		ThreadID string `json:"threadId"`
		Key      string `json:"key"`
		Index    int    `json:"index"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.context.entry.delete").params, &removed); err != nil {
		t.Fatal(err)
	}
	if removed.Key != "notes" || removed.Index != 0 || removed.ThreadID != "th_1" {
		t.Fatalf("entry.delete = %+v", removed)
	}
	run.term.waitNextDraw(t, containsLine("entry deleted"))

	// u puts the stashed entry back, with its author and card flag.
	run.keys <- tuiKey{Kind: keyRune, Rune: 'u'}
	var restored struct {
		ThreadID string `json:"threadId"`
		Key      string `json:"key"`
		Index    int    `json:"index"`
		Value    string `json:"value"`
		Author   string `json:"author"`
		Card     bool   `json:"card"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.context.entry.insert").params, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Key != "notes" || restored.Index != 0 || restored.Value != "first note" || restored.Author != "user" || restored.Card {
		t.Fatalf("entry.insert = %+v", restored)
	}
}

// g edits the inherited guide in $EDITOR and saves what comes back.
func TestTUIContextInheritedEdit(t *testing.T) {
	view, ok := tuiViewByID(tuiViewContext)
	if !ok {
		t.Fatal("the context view is not registered")
	}
	tuiTestRegistry(t, view)
	s := tuiServer("th_1", "idle")
	s.results["thread.get"] = contextThreadReplyScript()
	s.results["thread.context.get"] = contextThreadReplyScript()
	s.results["context.inherited.get"] = map[string]any{
		"dir": "/at/inherited", "guide": "be terse", "log": "", "improvements": "", "rules": []any{},
	}
	s.results["context.inherited.save"] = map[string]any{"ok": true}
	term := newTuiLoudTerm(100, 30)
	run := startTuiSession(t, s, "th_1", term, nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	run.keys <- tuiKey{Kind: keyTab}
	run.term.waitNextDraw(t, containsLine("be terse"))
	run.keys <- tuiKey{Kind: keyRune, Rune: 'g'}
	s.waitCall(t, "context.inherited.save")
	var saved map[string]string
	if err := json.Unmarshal(s.waitCall(t, "context.inherited.save").params, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["guide"] != "be terse\nadded in the editor" {
		t.Fatalf("inherited.save = %v", saved)
	}
}

// The context leaves: the list, one key, set, rm, and the inherited print.
func TestContextCLI(t *testing.T) {
	s := knobServer()
	s.results["thread.get"] = contextThreadReplyScript()
	s.results["thread.context.get"] = contextThreadReplyScript()
	s.results["thread.context.entry.insert"] = map[string]any{"ok": true}
	s.results["thread.context.entry.delete"] = map[string]any{"ok": true}
	c := dialScripted(t, s)

	env, out := newUsageTestEnv()
	if err := renderContextList(context.Background(), env, c, "th_abc", ""); err != nil {
		t.Fatalf("renderContextList: %v", err)
	}
	for _, want := range []string{"design", "notes", "first note", "second note", "user", "agent-1"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("list output missing %q:\n%s", want, out.String())
		}
	}

	env, _ = newUsageTestEnv()
	if err := renderContextList(context.Background(), env, c, "th_abc", "design"); err != nil {
		t.Fatalf("renderContextList(one key): %v", err)
	}

	env, _ = newUsageTestEnv()
	if err := renderContextSet(context.Background(), env, c, "th_abc", "notes", "third note"); err != nil {
		t.Fatalf("renderContextSet: %v", err)
	}
	var inserted struct {
		ThreadID string `json:"threadId"`
		Key      string `json:"key"`
		Index    int    `json:"index"`
		Value    string `json:"value"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.context.entry.insert").params, &inserted); err != nil {
		t.Fatal(err)
	}
	if inserted.ThreadID != "th_abc123" || inserted.Key != "notes" || inserted.Index != 2 || inserted.Value != "third note" {
		t.Fatalf("set params = %+v, want an append at the key's end", inserted)
	}

	env, _ = newUsageTestEnv()
	if err := renderContextRemove(context.Background(), env, c, "th_abc", "notes", 1); err != nil {
		t.Fatalf("renderContextRemove: %v", err)
	}
	var removed struct {
		ThreadID string `json:"threadId"`
		Key      string `json:"key"`
		Index    int    `json:"index"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.context.entry.delete").params, &removed); err != nil {
		t.Fatal(err)
	}
	if removed.ThreadID != "th_abc123" || removed.Key != "notes" || removed.Index != 1 {
		t.Fatalf("rm params = %+v", removed)
	}

	s.results["context.inherited.get"] = map[string]any{
		"dir": "/at/inherited", "guide": "be terse", "log": "day 1", "improvements": "", "rules": []map[string]any{{"name": "style", "body": "follow it"}},
	}
	env, out = newUsageTestEnv()
	if err := renderContextInherited(context.Background(), env, c); err != nil {
		t.Fatalf("renderContextInherited: %v", err)
	}
	for _, want := range []string{"/at/inherited", "be terse", "day 1", "style: follow it"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("inherited output missing %q:\n%s", want, out.String())
		}
	}
}
