package orchestrator

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/knowledge"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// A finished design turn files its design as a card attributed to the thread,
// with card text summarized from the design.
func TestDesignTurnFilesItsDesignAsACard(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		return "# Queue\n\nOne worker drains the queue in order.", true
	})
	r.knowledge = knowledge.Open(filepath.Join(t.TempDir(), "g.jsonl"), nil)
	setDesignRuntime(t, eng, ctx, opencode("m"))
	beginTurn(t, eng, ctx, "turn", "a queue with one worker")

	if err := New(r).RunTurn(ctx, "t1", "a queue with one worker"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	nodes, _ := r.knowledge.Snapshot("")
	if len(nodes) != 1 {
		t.Fatalf("want one card, got %+v", nodes)
	}
	n := nodes[0]
	if n.Kind != knowledge.KindDesign || n.ThreadID != "t1" || n.Author != "orchestrator" ||
		n.Title == "" || n.Summary != "One worker drains the queue in order." {
		t.Fatalf("card = %+v", n)
	}
}

// An implement turn's closing report is its deliverable; a short chat reply is
// not filed.
func TestTurnCardFilesDeliverablesButNotChat(t *testing.T) {
	r, eng, ctx := planHarness(t, func(providers.SessionSpec) (string, bool) { return "", true })
	r.knowledge = knowledge.Open(filepath.Join(t.TempDir(), "g.jsonl"), nil)
	beginTurn(t, eng, ctx, "turn", "fix the flake")

	r.fileTurnCard(ctx, "t1", "fix the flake", "done")
	report := "Fixed the flake: " + strings.Repeat("the port is now picked by the kernel. ", 10)
	r.fileTurnCard(ctx, "t1", "fix the flake", report)

	nodes, _ := r.knowledge.Snapshot("")
	if len(nodes) != 1 || nodes[0].Kind != knowledge.KindDeliverable {
		t.Fatalf("cards = %+v", nodes)
	}
	n, _, _ := r.knowledge.Get(nodes[0].ID)
	if n.Body != strings.TrimSpace(report) {
		t.Fatalf("body = %q", n.Body)
	}
}

// The solo agent orchestrates its own thread, so its prompt carries the
// knowledge graph tools the team lead has.
func TestSoloPromptCarriesKnowledgeTools(t *testing.T) {
	p := BuildSoloPrompt("", "", "x", nil, false, "")
	for _, want := range []string{"tool kg-add", "tool kg-search", "tool kg-link", "--kind decision"} {
		if !strings.Contains(p, want) {
			t.Fatalf("solo prompt lacks %q", want)
		}
	}
}
