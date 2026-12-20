package orchestrator

import (
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// The orchestrator prompt renders the project-artifacts section after the shared
// context and before the roster, and omits it when there is nothing to show.
func TestOrchestratorPromptRendersProjectArtifacts(t *testing.T) {
	role := contracts.Role{SystemPrompt: "lead"}
	p := BuildOrchestratorPrompt(OrchestratorPrompt{
		Role:             role,
		UserMessage:      "go",
		Shared:           "## Shared context\n### k\n- [a] v\n",
		ProjectArtifacts: "### Design (design, revision 1)\nArtifact art-1 · design · revision 1 · sha256 h",
		Roster:           "- explore (planner): x [succeeded]\n",
	})
	for _, want := range []string{"## Project artifacts", "### Design (design, revision 1)", "Artifact art-1"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, p)
		}
	}
	sharedAt := strings.Index(p, "## Shared context")
	artsAt := strings.Index(p, "## Project artifacts")
	rosterAt := strings.Index(p, "## Agents already dispatched")
	if sharedAt < 0 || artsAt < sharedAt || rosterAt < artsAt {
		t.Fatalf("project artifacts must follow the shared context and precede the roster:\n%s", p)
	}
	bare := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "go"})
	if strings.Contains(bare, "## Project artifacts") {
		t.Fatalf("empty project artifacts should render no section:\n%s", bare)
	}
}

// renderProjectArtifacts names each artifact and clips a long body, oldest first.
func TestRenderProjectArtifactsNamesAndClips(t *testing.T) {
	long := strings.Repeat("x", projectArtifactBytes+50)
	got := renderProjectArtifacts([]artifact.Artifact{
		{ID: "art-1", Kind: artifact.KindDesign, Node: "design", Title: "Design A", Revision: 2, Hash: "h1", ThreadID: "th-1", AgentID: "agent-1", Role: "designer", Body: "short"},
		{ID: "art-2", Kind: artifact.KindReview, Title: "Review B", Revision: 1, Hash: "h2", ThreadID: "th-2", Failed: true, Body: long},
	})
	for _, want := range []string{
		"### Design A (design, revision 2)",
		"Artifact art-1 · design · revision 2 · sha256 h1 · thread th-1 · agent agent-1 (designer)",
		"short",
		"### Review B (review, revision 1)",
		"Artifact art-2 · review · revision 1 · sha256 h2 · thread th-2 · failed",
		"…",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rendered artifacts lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, long) {
		t.Fatal("a long body was not clipped")
	}
	if strings.Index(got, "art-1") > strings.Index(got, "art-2") {
		t.Fatalf("artifacts must render oldest first:\n%s", got)
	}
	if renderProjectArtifacts(nil) != "" {
		t.Fatal("no artifacts should render nothing")
	}
}

// projectArtifactsContext only applies to a thread's first turn in a project;
// General threads and later turns get nothing.
func TestProjectArtifactsContextScope(t *testing.T) {
	arts, err := artifact.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := arts.Append("run-1", artifact.Artifact{
		Kind: artifact.KindDesign, Node: "design", Title: "Design", ThreadID: "th-a", Turn: 1,
		Author: "agent", Body: "PROJECT-MARKER", ProjectID: "p1",
	}); err != nil {
		t.Fatal(err)
	}
	r := &Runner{artifacts: arts}
	if got := r.projectArtifactsContext(&domain.ThreadState{ProjectID: "p1", Turn: 1}); !strings.Contains(got, "PROJECT-MARKER") {
		t.Fatalf("first turn in p1 = %q, want the project artifact", got)
	}
	if got := r.projectArtifactsContext(&domain.ThreadState{ProjectID: "p1", Turn: 1, General: true}); got != "" {
		t.Fatalf("General thread got %q, want nothing", got)
	}
	if got := r.projectArtifactsContext(&domain.ThreadState{ProjectID: "p1", Turn: 2}); got != "" {
		t.Fatalf("later turn got %q, want nothing", got)
	}
	if got := r.projectArtifactsContext(&domain.ThreadState{Turn: 1}); got != "" {
		t.Fatalf("thread without a project got %q, want nothing", got)
	}
	if got := (&Runner{}).projectArtifactsContext(&domain.ThreadState{ProjectID: "p1", Turn: 1}); got != "" {
		t.Fatalf("runner without an artifact store got %q, want nothing", got)
	}
}

// A thread in a project gets the project's artifacts in its orchestrator prompt
// at the start of the thread only: oldest first, without another project's.
func TestThreadStartPromptCarriesProjectArtifactsOnlyAtStart(t *testing.T) {
	arts, err := artifact.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	appendArt := func(ledger string, a artifact.Artifact) artifact.Artifact {
		t.Helper()
		rec, err := arts.Append(ledger, a)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	design := appendArt("run-1", artifact.Artifact{
		Kind: artifact.KindDesign, Node: "design", Title: "Design the cache", ThreadID: "th-a", Turn: 1,
		Author: "agent", Body: "PROJECT-DESIGN-MARKER", ProjectID: "p1",
	})
	appendArt("run-1", artifact.Artifact{
		Kind: artifact.KindReview, Node: "review", Title: "Review the cache", ThreadID: "th-a", Turn: 2,
		Author: "agent", Body: "PROJECT-REVIEW-MARKER", ProjectID: "p1",
	})
	appendArt("run-2", artifact.Artifact{
		Kind: artifact.KindPlan, Node: "plan", Title: "Elsewhere", ThreadID: "th-b", Turn: 1,
		Author: "agent", Body: "OTHER-PROJECT-MARKER", ProjectID: "p2",
	})
	appendArt("run-1", artifact.Artifact{
		Kind: artifact.KindTask, Node: "p", Title: "Unlinked", ThreadID: "th-c", Turn: 1,
		Author: "user", Body: "UNLINKED-MARKER",
	})

	var mu sync.Mutex
	var prompts []string
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		mu.Lock()
		if spec.ThreadID == "t2" {
			prompts = append(prompts, spec.Prompt)
		}
		mu.Unlock()
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"ok"}\n'`}, PromptVia: "stdin"}, nil
	})
	r.artifacts = arts
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "c2", Type: contracts.CmdThreadCreate, ThreadID: "t2", Title: "Fresh look", ProjectID: "p1",
		Owner: contracts.ThreadOwnerUser,
	}); err != nil {
		t.Fatal(err)
	}
	startTurn := func(id, text string) {
		t.Helper()
		if err := eng.Dispatch(ctx, contracts.Command{ID: id, Type: contracts.CmdTurnStart, ThreadID: "t2", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	orch := New(r)
	startTurn("c3", "start")
	if err := orch.RunTurn(ctx, "t2", "start"); err != nil {
		t.Fatalf("first turn: %v", err)
	}

	mu.Lock()
	first := append([]string(nil), prompts...)
	mu.Unlock()
	if len(first) == 0 {
		t.Fatal("no prompt captured for the first turn")
	}
	p := first[0]
	for _, want := range []string{"## Project artifacts", "### Design the cache (design, revision 1)", design.ID, "PROJECT-DESIGN-MARKER", "PROJECT-REVIEW-MARKER"} {
		if !strings.Contains(p, want) {
			t.Fatalf("first-turn prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Index(p, "PROJECT-DESIGN-MARKER") > strings.Index(p, "PROJECT-REVIEW-MARKER") {
		t.Fatalf("project artifacts must be oldest first:\n%s", p)
	}
	for _, unwanted := range []string{"OTHER-PROJECT-MARKER", "UNLINKED-MARKER"} {
		if strings.Contains(p, unwanted) {
			t.Fatalf("first-turn prompt contains %q from outside the project:\n%s", unwanted, p)
		}
	}

	// The next turn no longer carries the start-of-thread context.
	startTurn("c4", "again")
	if err := orch.RunTurn(ctx, "t2", "again"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	mu.Lock()
	later := append([]string(nil), prompts[len(first):]...)
	mu.Unlock()
	if len(later) == 0 {
		t.Fatal("no prompt captured for the second turn")
	}
	for _, p := range later {
		if strings.Contains(p, "## Project artifacts") || strings.Contains(p, "PROJECT-DESIGN-MARKER") {
			t.Fatalf("a later turn repeated the project artifacts:\n%s", p)
		}
	}
}
