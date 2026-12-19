package transport

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/autopilot"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// newPlainWorkflowFixture is a dispatcher over a plain (non-git) project
// folder: stages run in the folder itself, so the test needs no git.
func newPlainWorkflowFixture(t *testing.T) *wtFixture {
	t.Helper()
	ctx := context.Background()
	store := domain.NewMemoryStore()
	eng := domain.NewEngine(store, nil)
	eng.Start(ctx)
	t.Cleanup(eng.Close)
	dir := t.TempDir()
	st := settings.New(t.TempDir())
	st.AddProject(settings.Project{ID: "p1", Name: "plain", Path: dir})
	disp := NewDispatcher(DispatcherDeps{Engine: eng, Logs: logstore.New(t.TempDir()), Settings: st, Artifacts: openArtifactStore(t)})
	return &wtFixture{t: t, ctx: ctx, eng: eng, store: store, disp: disp, projectID: "p1", repo: dir}
}

// loopScript numbers each implement pass in its reply and keeps the prompt it
// was given, so a test can read what the second pass was told.
func loopScript(dir string) string {
	counter := filepath.Join(dir, "implement-count")
	return fmt.Sprintf(`case "$0" in
*ROLE:IMPLEMENT*)
  n=$(cat %[1]q 2>/dev/null || echo 0)
  n=$((n+1))
  printf '%%s' "$n" > %[1]q
  printf '%%s' "$0" > %[2]q/prompt-"$n"
  printf '{"type":"text","text":"attempt %%s"}\n' "$n"
  ;;
*) printf '%%s\n' '{"type":"text","text":"shipped"}' ;;
esac
`, counter, dir)
}

// loopWorkflow is build → decide (again/done), looping back to build on again
// and going on to ship on done.
func loopWorkflow(maxLoops int) workflow.Workflow {
	oc := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	return workflow.Workflow{
		Name: "loop",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "{{task}}"},
			{ID: "i", Key: "build", Kind: workflow.KindImplement, Label: "Build", Runtimes: oc, Instructions: "ROLE:IMPLEMENT"},
			{ID: "g", Key: "decide", Kind: workflow.KindAutopilot, Label: "Decide", Criteria: "Is the build finished?",
				Options: []workflow.Option{{Name: "again"}, {Name: "done"}}},
			{ID: "s", Key: "ship", Kind: workflow.KindDesign, Label: "Ship", Runtimes: oc},
		},
		Edges: []workflow.Edge{
			{From: "p", To: "i"}, {From: "i", To: "g"},
			{From: "g", To: "i", Loop: true, MaxLoops: maxLoops, When: `decide.verdict == "again"`},
			{From: "g", To: "s", When: `decide.verdict == "done"`},
		},
	}
}

// answers makes a decision model that gives the choices in order, repeating the
// last one.
func answers(choices ...string) func(context.Context, string, map[string]autopilot.Question) (map[string]autopilot.Answer, error) {
	var mu sync.Mutex
	n := 0
	return func(context.Context, string, map[string]autopilot.Question) (map[string]autopilot.Answer, error) {
		mu.Lock()
		defer mu.Unlock()
		c := choices[min(n, len(choices)-1)]
		n++
		return map[string]autopilot.Answer{"decision": {Choice: c, Confidence: 0.9}}, nil
	}
}

// Autopilot says again, then done: the build runs twice, the second time with
// the first attempt as feedback, and the run ships and finishes.
func TestWorkflowLoopUntilAutopilotSaysDone(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	dir := t.TempDir()
	f.withWorkflowScript(loopScript(dir))
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.wf.ask = answers("again", "done")
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: loopWorkflow(0), ProjectID: f.projectID, Task: "make search fast"})
	if err != nil {
		t.Fatalf("WorkflowBegin: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	if g := done.Nodes["g"]; g.Verdict != "done" || g.Loops != 1 {
		t.Fatalf("decide = %+v", g)
	}
	if b := done.Nodes["i"]; b.Report != "attempt 2" {
		t.Fatalf("build = %+v, want the second attempt", b)
	}
	if s := done.Nodes["s"]; s.Status != workflow.StatusDone {
		t.Fatalf("ship = %+v", s)
	}
	second, err := os.ReadFile(filepath.Join(dir, "prompt-2"))
	if err != nil {
		t.Fatalf("the build did not run twice: %v", err)
	}
	if !strings.Contains(string(second), "## Feedback to address\nattempt 1") {
		t.Fatalf("the second build was not given the first attempt:\n%s", second)
	}
	if _, err := os.Stat(filepath.Join(dir, "prompt-3")); err == nil {
		t.Fatal("the build ran a third time")
	}
}

// A loop that reaches its cap waits for a human. Approve does not apply to an
// autopilot there; picking "done" leaves the loop and ships.
func TestWorkflowLoopCapPausesForAHuman(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	dir := t.TempDir()
	f.withWorkflowScript(loopScript(dir))
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.wf.ask = answers("again")
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: loopWorkflow(1), ProjectID: f.projectID, Task: "make search fast"})
	if err != nil {
		t.Fatalf("WorkflowBegin: %v", err)
	}
	waiting := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Nodes["g"].Status == workflow.StatusWaiting })
	if g := waiting.Nodes["g"]; g.Note != "loop cap of 1 reached" || g.Loops != 1 || g.Verdict != "again" || !g.LoopCap {
		t.Fatalf("decide at cap = %+v", g)
	}
	if b := waiting.Nodes["i"]; b.Report != "attempt 2" {
		t.Fatalf("build = %+v, want two attempts", b)
	}
	if _, err := f.disp.WorkflowDecide(ctx, run.ID, "g", workflow.Decision{Action: workflow.DecideApprove}); err == nil {
		t.Fatal("approve at an autopilot's loop cap was accepted")
	}
	if _, err := f.disp.WorkflowDecide(ctx, run.ID, "g", workflow.Decision{Action: workflow.DecidePick, Text: "done"}); err != nil {
		t.Fatalf("pick done: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	if s := done.Nodes["s"]; s.Status != workflow.StatusDone || s.Report != "shipped" {
		t.Fatalf("ship = %+v, want it run", s)
	}
	if g := done.Nodes["g"]; g.Verdict != "done" || g.LoopCap {
		t.Fatalf("decide = %+v", g)
	}
	if _, err := os.Stat(filepath.Join(dir, "prompt-3")); err == nil {
		t.Fatal("the build ran a third time")
	}
}
