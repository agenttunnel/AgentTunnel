package knowledge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGraphReplaysNodesAndLinksAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "graph.jsonl")
	g := Open(path, func(err error) { t.Fatalf("persist: %v", err) })
	notes, err := g.Add(Node{Kind: "Notes", Title: "  Sync\n2026-12-05 ", Body: "we need SSO", ProjectID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := g.Add(Node{Kind: KindRequirement, Title: "Support SSO login", ProjectID: "p1"}, Edge{To: notes.ID, Rel: "Derived From"})
	if err != nil {
		t.Fatal(err)
	}
	if notes.Kind != KindNotes || notes.Title != "Sync 2026-12-05" {
		t.Fatalf("node not normalized: %+v", notes)
	}

	g2 := Open(path, func(err error) { t.Fatalf("reopen: %v", err) })
	n, edges, ok := g2.Get(req.ID)
	if !ok || n.Title != "Support SSO login" {
		t.Fatalf("requirement not replayed: %+v %v", n, ok)
	}
	if len(edges) != 1 || edges[0].From != req.ID || edges[0].To != notes.ID || edges[0].Rel != "derived_from" {
		t.Fatalf("link not replayed: %+v", edges)
	}
}

func TestGraphRefusesUnknownKindAndDanglingLink(t *testing.T) {
	g := Open(filepath.Join(t.TempDir(), "g.jsonl"), nil)
	if _, err := g.Add(Node{Kind: "idea", Title: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown kind accepted: %v", err)
	}
	if _, err := g.Add(Node{Kind: KindFinding, Title: "x"}, Edge{To: "kn_missing"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("dangling link accepted: %v", err)
	}
	if nodes, _ := g.Snapshot(""); len(nodes) != 0 {
		t.Fatalf("refused add left a node: %+v", nodes)
	}
}

func TestGraphLinkIsIdempotent(t *testing.T) {
	g := Open(filepath.Join(t.TempDir(), "g.jsonl"), nil)
	a, _ := g.Add(Node{Kind: KindFinding, Title: "a"})
	b, _ := g.Add(Node{Kind: KindRequirement, Title: "b"})
	for range 2 {
		if _, err := g.Link(a.ID, b.ID, "supports"); err != nil {
			t.Fatal(err)
		}
	}
	if _, edges := g.Snapshot(""); len(edges) != 1 {
		t.Fatalf("duplicate link stored: %+v", edges)
	}
	if _, err := g.Link(a.ID, a.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("self link accepted: %v", err)
	}
}

func TestGraphSnapshotFiltersByProjectAndDropsBodies(t *testing.T) {
	g := Open(filepath.Join(t.TempDir(), "g.jsonl"), nil)
	shared, _ := g.Add(Node{Kind: KindNotes, Title: "minutes", Body: "long text"})
	p1, _ := g.Add(Node{Kind: KindRequirement, Title: "p1 req", ProjectID: "p1"}, Edge{To: shared.ID})
	p2, _ := g.Add(Node{Kind: KindRequirement, Title: "p2 req", ProjectID: "p2"}, Edge{To: shared.ID})

	nodes, edges := g.Snapshot("p1")
	if len(nodes) != 2 || nodes[0].ID != shared.ID || nodes[1].ID != p1.ID {
		t.Fatalf("project filter: %+v", nodes)
	}
	if nodes[0].Body != "" {
		t.Fatal("snapshot carried a body")
	}
	for _, e := range edges {
		if e.From == p2.ID {
			t.Fatalf("link from another project kept: %+v", e)
		}
	}
	if len(edges) != 1 {
		t.Fatalf("edges: %+v", edges)
	}
}

func TestGraphSearchRanksBestMatchFirst(t *testing.T) {
	g := Open(filepath.Join(t.TempDir(), "g.jsonl"), nil)
	g.Add(Node{Kind: KindFinding, Title: "Auth uses JWT", Body: "tokens expire hourly"})
	g.Add(Node{Kind: KindDecision, Title: "Subagent context handoff", Body: "shown from the shared entry"})
	g.Add(Node{Kind: KindFinding, Title: "Billing", Body: "auth tokens are cached"})
	g.Add(Node{Kind: KindFinding, Title: "Unrelated"})

	titles := func(query string, limit int) string {
		var out []string
		for _, n := range g.Search(query, limit) {
			out = append(out, n.Title)
		}
		return strings.Join(out, ", ")
	}
	for _, tc := range []struct {
		query string
		limit int
		want  string
	}{
		{"AUTH tokens", 10, "Auth uses JWT, Billing"}, // a title match outranks a newer body match
		{"tokens", 10, "Billing, Auth uses JWT"},      // equal matches, newest first
		{"context management", 10, "Subagent context handoff"},
		{"context management of memory", 10, ""}, // one word in four is no match
		{"auth", 1, "Auth uses JWT"},
	} {
		if got := titles(tc.query, tc.limit); got != tc.want {
			t.Errorf("search %q = %q, want %q", tc.query, got, tc.want)
		}
	}
}

func TestGraphSkipsTornTailAndKeepsWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "g.jsonl")
	g := Open(path, nil)
	a, _ := g.Add(Node{Kind: KindFinding, Title: "a"})
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString(`{"node":{"id":"kn_x","ki`)
	f.Close()

	g2 := Open(path, nil)
	b, err := g2.Add(Node{Kind: KindFinding, Title: "b"}, Edge{To: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	g3 := Open(path, nil)
	nodes, edges := g3.Snapshot("")
	if len(nodes) != 2 || nodes[1].ID != b.ID || len(edges) != 1 {
		t.Fatalf("after torn tail: %+v %+v", nodes, edges)
	}
}

func TestGraphRefusesOversizedBody(t *testing.T) {
	g := Open(filepath.Join(t.TempDir(), "g.jsonl"), nil)
	if _, err := g.Add(Node{Kind: KindNotes, Title: "big", Body: strings.Repeat("x", MaxBody+1)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized body accepted: %v", err)
	}
}

func TestGraphSummarizesBodyIntoCardText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "g.jsonl")
	g := Open(path, nil)
	body := "# Plan\n\n```go\ncode()\n```\n\n- **Add** the `summary` field\n- Draw cards\n\n" + strings.Repeat("word ", 100)
	n, err := g.Add(Node{Kind: KindPlan, Title: "plan", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(n.Summary, "Add the summary field Draw cards word") || !strings.HasSuffix(n.Summary, "…") {
		t.Fatalf("summary: %q", n.Summary)
	}
	if len(n.Summary) > MaxSummary+len("…") {
		t.Fatalf("summary over bound: %d", len(n.Summary))
	}
	nodes, _ := Open(path, nil).Snapshot("")
	if len(nodes) != 1 || nodes[0].Summary != n.Summary || nodes[0].Body != "" {
		t.Fatalf("snapshot lost the summary or kept the body: %+v", nodes)
	}
}
