package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// A finished turn whose agents wrote no deliverable files its closing report
// as one, however short.
func TestTurnFilesItsReportAsADeliverable(t *testing.T) {
	r, eng, ctx := planHarness(t, func(providers.SessionSpec) (string, bool) {
		return "# Queue\n\nOne worker.", true
	})
	setDesignRuntime(t, eng, ctx, opencode("m"))
	beginTurn(t, eng, ctx, "turn", "a queue")

	if err := New(r).RunTurn(ctx, "t1", "a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	got, err := files.ListDeliverables(r.settings.Workdir(), "t1")
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0].Name, "turn-") {
		t.Fatalf("deliverables = %+v, %v", got, err)
	}
	body, _ := os.ReadFile(filepath.Join(r.settings.Workdir(), filepath.FromSlash(got[0].Path)))
	if !strings.Contains(string(body), "One worker.") {
		t.Fatalf("body = %q", body)
	}
}

// A deliverable the agent filed during the turn is the turn's artifact; one
// from an earlier turn is not.
func TestTurnDeliverableDefersToTheAgents(t *testing.T) {
	r, _, ctx := planHarness(t, func(providers.SessionSpec) (string, bool) { return "", true })
	root := r.settings.Workdir()
	dir := filepath.Join(root, files.DeliverablesDir, "t1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "earlier.md")
	if err := os.WriteFile(old, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Unix(1_800_000_000, 0)
	before := start.Add(-time.Minute)
	if err := os.Chtimes(old, before, before); err != nil {
		t.Fatal(err)
	}
	r.fileTurnDeliverable(ctx, "t1", start, "report")
	if got, _ := files.ListDeliverables(root, "t1"); len(got) != 2 {
		t.Fatalf("an earlier turn's file kept this turn from filing: %+v", got)
	}

	start = start.Add(time.Hour)
	mine := filepath.Join(dir, "mine.md")
	if err := os.WriteFile(mine, []byte("agent"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(mine, start, start); err != nil {
		t.Fatal(err)
	}
	r.fileTurnDeliverable(ctx, "t1", start, "report")
	if got, _ := files.ListDeliverables(root, "t1"); len(got) != 3 {
		t.Fatalf("want the agent's file and no duplicate: %+v", got)
	}
}

// An agent that files its own deliverable (every workflow stage does) still
// gets the folder kept out of git, though no turn-*.md is written.
func TestAgentDeliverableStillIgnoresTheFolder(t *testing.T) {
	r, _, ctx := planHarness(t, func(providers.SessionSpec) (string, bool) { return "", true })
	root := r.settings.Workdir()
	dir := filepath.Join(root, files.DeliverablesDir, "t1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := os.WriteFile(filepath.Join(dir, "stage.md"), []byte("agent"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.fileTurnDeliverable(ctx, "t1", start, "report")
	got, _ := files.ListDeliverables(root, "t1")
	if len(got) != 1 || got[0].Name != "stage.md" {
		t.Fatalf("want only the agent's file: %+v", got)
	}
	body, err := os.ReadFile(filepath.Join(root, files.DeliverablesDir, ".gitignore"))
	if err != nil || string(body) != "*\n" {
		t.Fatalf(".gitignore = %q, %v", body, err)
	}
}

// A General thread runs in the user's home folder and files nothing there.
func TestGeneralThreadFilesNoDeliverable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	r, _, ctx := newGeneralRunner(t)
	r.fileTurnDeliverable(ctx, "g1", time.Now(), "report")
	if root := r.workdirFor(ctx, "g1"); root != "" {
		if _, err := os.Stat(filepath.Join(root, files.DeliverablesDir)); !os.IsNotExist(err) {
			t.Fatalf("General thread wrote deliverables: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), files.DeliverablesDir)); !os.IsNotExist(err) {
		t.Fatalf("home has deliverables: %v", err)
	}

	// A project thread on the same runner does file one.
	r.fileTurnDeliverable(ctx, contracts.ThreadID("p2"), time.Now(), "report")
	if got, _ := files.ListDeliverables(r.workdirFor(ctx, "p2"), "p2"); len(got) != 1 {
		t.Fatalf("project thread deliverables = %+v", got)
	}
}

// A turn that ends with no closing text files nothing: an empty or
// whitespace-only report is not an artifact.
func TestEmptyReportFilesNoDeliverable(t *testing.T) {
	r, _, ctx := planHarness(t, func(providers.SessionSpec) (string, bool) { return "", true })
	for _, out := range []string{"", "  \n\t "} {
		r.fileTurnDeliverable(ctx, "t1", time.Now(), out)
	}
	if _, err := os.Stat(filepath.Join(r.settings.Workdir(), files.DeliverablesDir)); !os.IsNotExist(err) {
		t.Fatalf("an empty report left a deliverables folder: %v", err)
	}
}

// An html deliverable the agent filed this turn counts as the turn's artifact.
func TestAgentHTMLDeliverableCountsForTheTurn(t *testing.T) {
	r, _, ctx := planHarness(t, func(providers.SessionSpec) (string, bool) { return "", true })
	root := r.settings.Workdir()
	dir := filepath.Join(root, files.DeliverablesDir, "t1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte("<p>x</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.fileTurnDeliverable(ctx, "t1", start, "report")
	if got, _ := files.ListDeliverables(root, "t1"); len(got) != 1 || got[0].Name != "page.html" {
		t.Fatalf("want only the agent's html file: %+v", got)
	}
}
