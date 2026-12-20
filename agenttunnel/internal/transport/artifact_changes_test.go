package transport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// A build's artifact records what its checkout holds beyond the base: the branch,
// the commits, and each changed file, but not the .deliverables folder. Its
// readable copies land in the checkout. This needs a git repository.
func TestBuildArtifactRecordsItsChanges(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(`case "$0" in
*ROLE:BUILD*) echo built > built.txt && printf '%s\n' '{"type":"text","text":"built the cache"}' ;;
*) printf '%s\n' '{"type":"text","text":"ok"}' ;;
esac
`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	arts := openArtifactStore(t)
	f.disp.artifacts = arts
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	def := workflow.Workflow{
		Name: "build",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "b", Key: "build", Kind: workflow.KindImplement, Label: "Build",
				Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}, Instructions: "ROLE:BUILD"},
		},
		Edges: []workflow.Edge{{From: "p", To: "b"}},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	a, err := arts.Get(run.ID, done.Nodes["b"].Artifact)
	if err != nil {
		t.Fatal(err)
	}
	build := f.state(contracts.ThreadID(done.Nodes["b"].ThreadID))
	if a.Changes == nil || build.Worktree == nil {
		t.Fatalf("build artifact changes = %+v, worktree = %+v; want both", a.Changes, build.Worktree)
	}
	if a.Changes.Branch != build.Worktree.Branch || a.Changes.Head == "" || a.Changes.Base == "" {
		t.Fatalf("changes branch/head/base = %q/%q/%q", a.Changes.Branch, a.Changes.Head, a.Changes.Base)
	}
	var sawBuilt bool
	for _, c := range a.Changes.Files {
		if strings.HasPrefix(c.Path, ".deliverables") {
			t.Fatalf("the deliverables folder counted as the build's change: %s", c.Path)
		}
		if c.Path == "built.txt" && c.Added == 1 {
			sawBuilt = true
		}
	}
	if !sawBuilt {
		t.Fatalf("built.txt missing from the build's changes: %+v", a.Changes.Files)
	}
	if _, err := os.Stat(filepath.Join(build.Worktree.Path, ".deliverables", string(build.ID), "artifact-build-r1-"+a.ID+".md")); err != nil {
		t.Fatalf("the build's copy is not in its checkout: %v", err)
	}
}
