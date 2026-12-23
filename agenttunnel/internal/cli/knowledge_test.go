package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The knowledge graph, deliverables list and notes turn, as the view and the
// leaves see them.

// mustJSONString marshals v for a fake caller's replies.
func mustJSONString(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func knowledgeGraphScript() map[string]any {
	return map[string]any{
		"kinds": []string{"requirement", "finding", "notes"},
		"nodes": []map[string]any{
			{"id": "kn_req1", "kind": "requirement", "title": "Terminal parity", "projectId": "prj_1", "summary": "the TUI speaks every method"},
			{"id": "kn_find1", "kind": "finding", "title": "rpc.go has every handler", "threadId": "th_1"},
		},
		"edges": []map[string]any{},
	}
}

func deliverablesScript() []map[string]any {
	return []map[string]any{
		{"projectId": "prj_1", "threadId": "th_111111111", "path": ".deliverables/th_111111111/report.md", "name": "report.md", "size": 2048, "modifiedAt": time.Unix(1000, 0)},
		{"projectId": "prj_2", "threadId": "th_222222222", "path": ".deliverables/th_222222222/notes.md", "name": "notes.md", "size": 300, "modifiedAt": time.Unix(2000, 0)},
	}
}

// The Knowledge tab groups nodes by kind and turns a knowledge-off daemon's
// refusal into a faint line, not an error.
func TestTUIKnowledgeGraphAndOff(t *testing.T) {
	view, ok := tuiViewByID(tuiViewKnowledge)
	if !ok {
		t.Fatal("the knowledge view is not registered")
	}
	tuiTestRegistry(t, view)
	m := tuiViewModel()
	c := &tuiFakeCaller{replies: map[string]string{
		"knowledge.graph": mustJSONString(t, knowledgeGraphScript()),
	}}
	m.view = tuiViewKnowledge
	v := tuiViewOf(t, tuiViewKnowledge)
	v.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)

	st := tuiKnowledgeOf(m)
	var rows strings.Builder
	for _, row := range st.rows {
		if row != nil {
			rows.WriteString(row.plain() + "\n")
		}
	}
	for _, want := range []string{"requirement", "Terminal parity", "finding", "rpc.go has every handler", "project prj_1", "thread th_1"} {
		if !strings.Contains(rows.String(), want) {
			t.Fatalf("knowledge rows missing %q:\n%s", want, rows.String())
		}
	}

	// long lines wrap to several rows; the parallel arrays must grow together
	var graph tuiKnowledgeGraphWire
	if err := json.Unmarshal([]byte(mustJSONString(t, knowledgeGraphScript())), &graph); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 450)
	detail := map[string]*tuiNodeDetail{"kn_req1": {node: knowledgeNodeWire{
		ID: "kn_req1", Kind: "requirement", Title: "Terminal parity", Body: long + "\nline two",
	}}}
	nodeRows, nodeAt := tuiKnowledgeRows(graph, detail)
	if len(nodeRows) != len(nodeAt) {
		t.Fatalf("rows=%d nodeAt=%d: a wrapped body desynced the parallel arrays", len(nodeRows), len(nodeAt))
	}

	// A knowledge-off daemon: the answer is a faint line, not an error.
	c2 := &tuiFakeCaller{
		replies: map[string]string{},
		errs:    map[string]error{"knowledge.graph": errRPC(tuiKnowledgeOffError)},
	}
	m2 := tuiViewModel()
	m2.view = tuiViewKnowledge
	v.Load(context.Background(), c2, m2)
	tuiDrainJobs(t, m2, c2)
	st2 := tuiKnowledgeOf(m2)
	if !st2.off {
		t.Fatal("the off answer did not mark the graph off")
	}
	var rendered strings.Builder
	for _, row := range st2.render(80, 10) {
		if row != nil {
			rendered.WriteString(row.plain() + "\n")
		}
	}
	if !strings.Contains(rendered.String(), "not enabled") {
		t.Fatalf("the off line did not render: %s", rendered.String())
	}
	if st2.err != "" {
		t.Fatalf("the off daemon left an error: %q", st2.err)
	}
}

// errRPC wraps the daemon's error text for the fake caller.
func errRPC(message string) error { return &RPCError{Message: message} }

// Enter expands a node in place: the body renders under it, then the links.
func TestTUIKnowledgeExpandsNodes(t *testing.T) {
	view, ok := tuiViewByID(tuiViewKnowledge)
	if !ok {
		t.Fatal("the knowledge view is not registered")
	}
	tuiTestRegistry(t, view)
	s := tuiServer("th_1", "idle")
	s.results["knowledge.graph"] = knowledgeGraphScript()
	s.results["knowledge.node"] = map[string]any{
		"node":  map[string]any{"id": "kn_req1", "kind": "requirement", "title": "Terminal parity", "body": "Every surface speaks every method."},
		"edges": []map[string]any{{"from": "kn_req1", "to": "kn_find1", "rel": "derived_from"}},
	}
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	// One Tab reaches the Knowledge tab, the only registered view.
	run.keys <- tuiKey{Kind: keyTab}
	run.term.waitNextDraw(t, containsLine("Terminal parity"))
	// The cursor walks onto the first node row, under its kind heading.
	run.keys <- tuiKey{Kind: keyRune, Rune: 'j'}
	run.keys <- tuiKey{Kind: keyEnter}
	frame := run.term.waitNextDraw(t, containsLine("Every surface speaks every method"))
	if !strings.Contains(frame, "→ derived_from kn_find1") {
		t.Fatalf("the node's links did not render:\n%s", frame)
	}
	// Enter again collapses.
	run.keys <- tuiKey{Kind: keyEnter}
	run.term.waitNextDraw(t, func(frame string) bool {
		return strings.Contains(frame, "Terminal parity") && !strings.Contains(frame, "Every surface speaks every method")
	})
}

// The Deliverables tab groups by project, sizes and dates each row, and Enter
// reads the document through markdown.read.
func TestTUIDeliverables(t *testing.T) {
	view, ok := tuiViewByID(tuiViewDeliverables)
	if !ok {
		t.Fatal("the deliverables view is not registered")
	}
	tuiTestRegistry(t, view)
	s := tuiServer("th_1", "idle")
	s.results["deliverable.list"] = map[string]any{"deliverables": deliverablesScript()}
	s.results["markdown.read"] = map[string]any{
		"path": ".deliverables/th_111111111/report.md", "size": 18, "text": "# Report\n\nthe work is done",
	}
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	run.keys <- tuiKey{Kind: keyTab}
	frame := run.term.waitNextDraw(t, containsLine("report.md"))
	for _, want := range []string{"prj_1", "prj_2", "2.0kB", "notes.md"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("deliverables frame missing %q:\n%s", want, frame)
		}
	}
	run.keys <- tuiKey{Kind: keyRune, Rune: 'j'} // onto the report row
	run.keys <- tuiKey{Kind: keyEnter}
	var read struct {
		ThreadID string `json:"threadId"`
		Path     string `json:"path"`
	}
	if err := json.Unmarshal(s.waitCall(t, "markdown.read").params, &read); err != nil {
		t.Fatal(err)
	}
	if read.ThreadID != "th_111111111" || !strings.HasSuffix(read.Path, "report.md") {
		t.Fatalf("markdown.read params = %+v", read)
	}
	run.term.waitNextDraw(t, containsLine("the work is done"))
	// Esc returns to the list.
	run.keys <- tuiKey{Kind: keyEsc}
	run.term.waitNextDraw(t, containsLine("notes.md"))
}

// o opens the thread that wrote a deliverable, from its list row and from
// the reader, and the hints say so.
func TestTUIDeliverableOpensItsThread(t *testing.T) {
	view, ok := tuiViewByID(tuiViewDeliverables)
	if !ok {
		t.Fatal("the deliverables view is not registered")
	}
	tuiTestRegistry(t, view)
	hinted := false
	for _, h := range view.Hints {
		hinted = hinted || (h.key == "o" && h.label == "open thread")
	}
	if !hinted {
		t.Fatalf("the hints do not name o: %+v", view.Hints)
	}
	m := tuiViewModel()
	c := &tuiFakeCaller{replies: map[string]string{
		"deliverable.list": mustJSONString(t, map[string]any{"deliverables": deliverablesScript()}),
		"markdown.read":    mustJSONString(t, map[string]any{"path": "report.md", "text": "# Report"}),
	}}
	m.view = tuiViewDeliverables
	view.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)
	st := tuiDeliverablesOf(m)

	// On a heading, o does nothing.
	st.key(m, tuiKey{Kind: keyRune, Rune: 'o'})
	if m.openID != "" {
		t.Fatalf("o on a heading opened %q", m.openID)
	}
	// On the report row, o opens its thread.
	st.key(m, tuiKey{Kind: keyRune, Rune: 'j'})
	st.key(m, tuiKey{Kind: keyRune, Rune: 'o'})
	if m.openID != "th_111111111" {
		t.Fatalf("o on a row opened %q, want th_111111111", m.openID)
	}
	m.openID = ""

	// In the reader, o opens the document's thread.
	st.key(m, tuiKey{Kind: keyEnter})
	tuiDrainJobs(t, m, c)
	if st.reading != "report.md" {
		t.Fatalf("reading = %q, want report.md", st.reading)
	}
	st.key(m, tuiKey{Kind: keyRune, Rune: 'o'})
	if m.openID != "th_111111111" {
		t.Fatalf("o in the reader opened %q, want th_111111111", m.openID)
	}
}

// n starts a notes thread: the title is prompted, the minutes typed in
// $EDITOR, and the thread it opens lands on screen.
func TestTUINotes(t *testing.T) {
	view, ok := tuiViewByID(tuiViewKnowledge)
	if !ok {
		t.Fatal("the knowledge view is not registered")
	}
	tuiTestRegistry(t, view)
	s := tuiServer("th_1", "idle")
	s.results["knowledge.graph"] = knowledgeGraphScript()
	s.results["notes.start"] = map[string]any{"threadId": "th_notes999", "nodeId": "kn_notes9"}
	term := newTuiLoudTerm(100, 30)
	run := startTuiSession(t, s, "th_1", term, nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	run.keys <- tuiKey{Kind: keyTab}
	run.term.waitNextDraw(t, containsLine("Terminal parity"))
	run.keys <- tuiKey{Kind: keyRune, Rune: 'n'}
	run.term.waitNextDraw(t, containsLine("notes title"))
	typeLine(run.keys, "Sprint planning")
	var params struct {
		ProjectID string `json:"projectId"`
		Title     string `json:"title"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(s.waitCall(t, "notes.start").params, &params); err != nil {
		t.Fatal(err)
	}
	if params.ProjectID != "" || params.Title != "Sprint planning" || !strings.Contains(params.Text, "added in the editor") {
		t.Fatalf("notes.start = %+v", params)
	}
	// The thread the notes opened lands on screen.
	run.term.waitNextDraw(t, containsLine("notes thread th_notes999 started"))
}

// The knowledge, deliverables and notes leaves.
func TestKnowledgeCLI(t *testing.T) {
	s := knobServer()
	s.results["knowledge.graph"] = knowledgeGraphScript()
	s.results["knowledge.node"] = map[string]any{
		"node":  map[string]any{"id": "kn_req1", "kind": "requirement", "title": "Terminal parity", "body": "Every surface speaks every method."},
		"edges": []map[string]any{{"from": "kn_req1", "to": "kn_find1", "rel": "derived_from"}},
	}
	env, out := newUsageTestEnv()
	c := dialScripted(t, s)

	if err := renderKnowledgeList(context.Background(), env, c, ""); err != nil {
		t.Fatalf("renderKnowledgeList: %v", err)
	}
	for _, want := range []string{"requirement", "Terminal parity", "finding"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("list output missing %q:\n%s", want, out.String())
		}
	}

	env, out = newUsageTestEnv()
	if err := renderKnowledgeList(context.Background(), env, c, "terminal"); err != nil {
		t.Fatalf("renderKnowledgeList(query): %v", err)
	}
	if !strings.Contains(out.String(), "Terminal parity") || strings.Contains(out.String(), "rpc.go has") {
		t.Fatalf("filtered list = %q", out.String())
	}

	env, out = newUsageTestEnv()
	if err := renderKnowledgeNode(context.Background(), env, c, "kn_req1"); err != nil {
		t.Fatalf("renderKnowledgeNode: %v", err)
	}
	for _, want := range []string{"kn_req1 [requirement] Terminal parity", "Every surface speaks every method.", "-> derived_from kn_find1"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("node output missing %q:\n%s", want, out.String())
		}
	}
}

func TestDeliverablesCLI(t *testing.T) {
	s := knobServer()
	s.results["deliverable.list"] = map[string]any{"deliverables": deliverablesScript()}
	env, out := newUsageTestEnv()
	c := dialScripted(t, s)

	if err := renderDeliverables(context.Background(), env, c, ""); err != nil {
		t.Fatalf("renderDeliverables: %v", err)
	}
	for _, want := range []string{"prj_1", "prj_2", "report.md", "2.0kB", "notes.md"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("deliverables output missing %q:\n%s", want, out.String())
		}
	}

	env, out = newUsageTestEnv()
	if err := renderDeliverables(context.Background(), env, c, "prj_1"); err != nil {
		t.Fatalf("renderDeliverables(project): %v", err)
	}
	if strings.Contains(out.String(), "notes.md") || !strings.Contains(out.String(), "report.md") {
		t.Fatalf("project filter = %q", out.String())
	}
}

// The notes leaf asserts the exact notes.start params; empty minutes are
// refused before any daemon is reached.
func TestNotesCLI(t *testing.T) {
	s := knobServer()
	s.results["notes.start"] = map[string]any{"threadId": "th_notes999", "nodeId": "kn_notes9"}
	env, out := newUsageTestEnv()
	c := dialScripted(t, s)

	if err := renderNotes(context.Background(), env, c, "prj_1", "Sprint planning", "we agreed"); err != nil {
		t.Fatalf("renderNotes: %v", err)
	}
	var params struct {
		ProjectID string `json:"projectId"`
		Title     string `json:"title"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(s.waitCall(t, "notes.start").params, &params); err != nil {
		t.Fatal(err)
	}
	if params.ProjectID != "prj_1" || params.Title != "Sprint planning" || params.Text != "we agreed" {
		t.Fatalf("notes.start = %+v", params)
	}
	if !strings.Contains(out.String(), "th_notes999") || !strings.Contains(out.String(), "kn_notes9") {
		t.Fatalf("notes output = %q", out.String())
	}

	if err := renderNotes(context.Background(), env, c, "", "", "  \n"); err == nil {
		t.Fatal("empty minutes were not refused")
	}
}
