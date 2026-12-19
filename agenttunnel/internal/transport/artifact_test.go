package transport

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// openArtifactStore returns an artifact store in a temporary folder.
func openArtifactStore(t *testing.T) *artifact.Store {
	t.Helper()
	s, err := artifact.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// copyPath is where a thread's readable copy of a lands: in its own worktree
// when it has one, else in the project folder.
func (f *wtFixture) copyPath(thread string, a artifact.Artifact, ext string) string {
	root := f.repo
	if st := f.state(contracts.ThreadID(thread)); st.Worktree != nil && st.Worktree.Path != "" {
		root = st.Worktree.Path
	}
	return filepath.Join(root, ".deliverables", thread, artifactFileBase(a)+"."+ext)
}

// userTexts is the text of each turn sent to a thread, in order.
func userTexts(st *domain.ThreadState) []string {
	var out []string
	for _, m := range st.Messages {
		if m.Author == "user" {
			out = append(out, m.Text)
		}
	}
	return out
}

// deliveryBefore is the latest delivery to thread recorded before the artifact
// at seq: the one whose turn produced that artifact.
func deliveryBefore(led artifact.Ledger, thread string, seq int) (artifact.Delivery, bool) {
	var out artifact.Delivery
	var ok bool
	for _, dl := range led.Deliveries {
		if dl.ThreadID == thread && dl.Seq < seq {
			out, ok = dl, true
		}
	}
	return out, ok
}

// artifactsByNode groups a ledger's artifacts by the node key that made them, in
// chain order.
func artifactsByNode(led artifact.Ledger) map[string][]artifact.Artifact {
	out := map[string][]artifact.Artifact{}
	for _, a := range led.Artifacts {
		out[a.Node] = append(out[a.Node], a)
	}
	return out
}

// design -> review (one REVISE) -> human gate -> two builds. Every completed stage
// leaves an artifact; both design revisions are kept; each consumer's Inputs are
// exactly what was delivered to it; the ledger verifies; and the readable copies
// exist in the threads' folders.
func TestWorkflowStagesLeaveArtifactsAndPassThemDown(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(workflowScript(t.TempDir()))
	store := openWorkflowStore(t)
	f.disp.workflows = store
	arts := openArtifactStore(t)
	f.disp.artifacts = arts
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: authWorkflow(), ProjectID: f.projectID, Task: "login with passkeys"})
	if err != nil {
		t.Fatalf("WorkflowBegin: %v", err)
	}
	gated := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool {
		return r.Nodes["h"].Status == workflow.StatusWaiting
	})
	if _, err := f.disp.WorkflowDecide(ctx, run.ID, "h", workflow.Decision{Action: workflow.DecideApprove}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	if gated.Nodes["h"].Decision != "" {
		t.Fatalf("the gate has a decision before it was decided: %q", gated.Nodes["h"].Decision)
	}

	// Every completed stage has its artifact on its node, and the record matches.
	// A human gate's record is its decision, not an output.
	led, err := arts.List(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"p", "d", "r", "h", "ia", "ib"} {
		nr := done.Nodes[id]
		aid, ahash := nr.Artifact, nr.ArtifactHash
		if id == "h" {
			aid, ahash = nr.Decision, nr.DecisionHash
		}
		if aid == "" {
			t.Fatalf("node %s completed without an artifact", id)
		}
		got, err := arts.Get(run.ID, aid)
		if err != nil || got.Hash != ahash {
			t.Fatalf("node %s artifact %s: %v (hash %q, want %q)", id, aid, err, got.Hash, ahash)
		}
		if got.ProjectID != f.projectID {
			t.Fatalf("node %s artifact project = %q, want %q", id, got.ProjectID, f.projectID)
		}
	}

	by := artifactsByNode(led)
	task := by["p"][0]
	designs, reviews := by["design"], by["review"]
	if len(designs) != 2 || designs[0].Revision != 1 || designs[1].Revision != 2 {
		t.Fatalf("design artifacts = %d (revisions %v), want both revisions kept", len(designs), revisionsOf(designs))
	}
	if len(reviews) != 2 || reviews[0].Verdict != "REVISE" || reviews[1].Verdict != "APPROVE" {
		t.Fatalf("review artifacts = %+v, want a REVISE then an APPROVE", reviews)
	}
	decision := by["gate"]
	if len(decision) != 1 || decision[0].Kind != artifact.KindDecision || done.Nodes["h"].Decision != decision[0].ID {
		t.Fatalf("gate artifacts = %+v, want its one decision on the gate node", decision)
	}
	if !slices.Equal(decision[0].Inputs, []string{designs[1].ID, reviews[1].ID}) {
		t.Fatalf("the decision's inputs = %v, want what the person looked at: the approved design and review", decision[0].Inputs)
	}

	// Each consumer's Inputs name exactly what was delivered to its thread for the
	// turn that produced it.
	consumers := []struct {
		key  string
		a    artifact.Artifact
		want []string
	}{
		{"design rev 1", designs[0], []string{task.ID}},
		{"review rev 1", reviews[0], []string{designs[0].ID}},
		{"design rev 2", designs[1], []string{reviews[0].ID, task.ID}},
		{"review rev 2", reviews[1], []string{designs[1].ID}},
	}
	for _, c := range consumers {
		dl, ok := deliveryBefore(led, c.a.ThreadID, c.a.Seq)
		if !ok {
			t.Fatalf("%s: no delivery recorded to its thread", c.key)
		}
		if !slices.Equal(c.a.Inputs, dl.Artifacts) || !sameIDs(c.a.Inputs, c.want) {
			t.Fatalf("%s: inputs %v, delivered %v, want %v", c.key, c.a.Inputs, dl.Artifacts, c.want)
		}
	}
	for _, id := range []string{"ia", "ib"} {
		a, err := arts.Get(run.ID, done.Nodes[id].Artifact)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{designs[1].ID, reviews[1].ID, decision[0].ID}
		if !sameIDs(a.Inputs, want) {
			t.Fatalf("build %s inputs = %v, want %v", id, a.Inputs, want)
		}
		if dl, _ := deliveryBefore(led, a.ThreadID, a.Seq); !slices.Equal(a.Inputs, dl.Artifacts) {
			t.Fatalf("build %s inputs %v differ from its delivery %v", id, a.Inputs, dl.Artifacts)
		}
	}

	// The turns name what they carry: a revision cites the review that sent it
	// back, and a build names the decision and the design it was given.
	designThread := contracts.ThreadID(done.Nodes["d"].ThreadID)
	turns := userTexts(f.state(designThread))
	if len(turns) != 2 || !strings.Contains(turns[1], "From artifact "+reviews[0].ID) {
		t.Fatalf("the design's revision does not cite the review that sent it back: %q", turns)
	}
	build := userTexts(f.state(contracts.ThreadID(done.Nodes["ia"].ThreadID)))
	for _, id := range []string{designs[1].ID, reviews[1].ID, decision[0].ID} {
		if len(build) == 0 || !strings.Contains(build[0], id) {
			t.Fatalf("the build's first turn does not name %s", id)
		}
	}

	// The ledger verifies against every anchor the run holds.
	if rep := arts.Verify(run.ID, runHeads(done)); !rep.OK {
		t.Fatalf("Verify = %+v", rep)
	}

	// Readable copies: each produced artifact in its thread's folder; the task
	// sits on the first stage's thread and the gate's decision on the stage
	// before it.
	for _, a := range led.Artifacts {
		if a.ThreadID == "" {
			continue
		}
		for _, ext := range []string{"md", "html"} {
			if _, err := os.Stat(f.copyPath(a.ThreadID, a, ext)); err != nil {
				t.Fatalf("copy of %s %s missing: %v", a.Node, ext, err)
			}
		}
	}
	if _, err := os.Stat(f.copyPath(string(designThread), task, "md")); err != nil {
		t.Fatalf("the task's copy is not in the design's folder, its first receiver: %v", err)
	}
	if decision[0].ThreadID != done.Nodes["r"].ThreadID {
		t.Fatalf("the gate's decision is recorded on thread %s, want the stage before it %s", decision[0].ThreadID, done.Nodes["r"].ThreadID)
	}
	if _, err := os.Stat(f.copyPath(decision[0].ThreadID, decision[0], "md")); err != nil {
		t.Fatalf("the decision's copy is not in the review stage's folder: %v", err)
	}
}

// sameIDs reports whether a and b hold the same ids, in any order.
func sameIDs(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func revisionsOf(arts []artifact.Artifact) []int {
	var out []int
	for _, a := range arts {
		out = append(out, a.Revision)
	}
	return out
}

// A stage that finishes with an empty reply and no file changes fails its node,
// records no artifact, and passes nothing downstream.
func TestWorkflowEmptyStageOutputFailsTheNode(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	f.withWorkflowScript(`printf '%s\n' '{"type":"text","text":"   "}'`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	arts := openArtifactStore(t)
	f.disp.artifacts = arts
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	def := workflow.Workflow{
		Name: "empty",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "b", Key: "build", Kind: workflow.KindImplement, Label: "Build", Runtimes: opencode},
			{ID: "n", Key: "next", Kind: workflow.KindImplement, Label: "Next", Runtimes: opencode},
		},
		Edges: []workflow.Edge{{From: "p", To: "b"}, {From: "b", To: "n"}},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	failed := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool {
		return r.Nodes["b"].Status == workflow.StatusFailed
	})
	if note := failed.Nodes["b"].Note; !strings.Contains(note, "without any output") {
		t.Fatalf("note = %q, want it to say the harness produced no output", note)
	}
	// The failed stage keeps a record of the failure, marked as one, and nothing
	// it made is passed on.
	if id := failed.Nodes["b"].Artifact; id != "" {
		if a, err := arts.Get(run.ID, id); err != nil || !a.Failed || a.Body != "" {
			t.Fatalf("failed stage artifact = %+v (%v), want an empty failed record", a, err)
		}
	}
	if failed.Nodes["n"].ThreadID != "" {
		t.Fatalf("the next stage started on an empty output: thread %s", failed.Nodes["n"].ThreadID)
	}
	led, err := arts.List(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(led.Artifacts) == 0 || led.Artifacts[0].Kind != artifact.KindTask {
		t.Fatalf("ledger = %+v, want the task first", led.Artifacts)
	}
	for _, a := range led.Artifacts[1:] {
		if !a.Failed {
			t.Fatalf("an empty stage left a passing artifact: %+v", a)
		}
	}
}

// A stage whose turn was recorded and whose node restarts before the state was
// saved must not record its artifact twice. The restarted runner reads the same
// turn and the ledger already holds it.
func TestWorkflowRestartDoesNotDuplicateArtifacts(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	f.withWorkflowScript(`printf '%s\n' '{"type":"text","text":"The design: a cache."}'`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	arts := openArtifactStore(t)
	f.disp.artifacts = arts
	ctx := context.Background()

	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	def := workflow.Workflow{
		Name: "design",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design", Runtimes: opencode},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}},
	}
	// No runner yet: the design's turn runs, and nothing reads its outcome.
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	f.received(contracts.ThreadID(run.Nodes["d"].ThreadID), "The design")
	beforeSettle, err := store.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}

	stop := f.disp.StartWorkflows(ctx)
	f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	stop()
	first, err := arts.List(run.ID)
	if err != nil {
		t.Fatal(err)
	}

	// A crash after the artifact reached the ledger but before the run was saved:
	// the saved run still has the design running.
	if err := store.SaveRun(beforeSettle); err != nil {
		t.Fatal(err)
	}
	restarted := NewDispatcher(DispatcherDeps{
		Engine: f.eng, Runner: f.disp.runner, Orchestrator: f.disp.orch, Settings: f.disp.settings,
		Logs: f.disp.logs, Workflows: store, Artifacts: arts, BaseCtx: ctx,
	})
	stop = restarted.StartWorkflows(ctx)
	defer stop()
	done := f.waitRun(store, restarted, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	after, err := arts.List(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Artifacts) != len(first.Artifacts) || len(after.Deliveries) != len(first.Deliveries) {
		t.Fatalf("restart changed the ledger: %d artifacts and %d deliveries, was %d and %d",
			len(after.Artifacts), len(after.Deliveries), len(first.Artifacts), len(first.Deliveries))
	}
	if done.Nodes["d"].Artifact != first.Artifacts[1].ID {
		t.Fatalf("the restarted design's artifact = %s, want the one already recorded %s", done.Nodes["d"].Artifact, first.Artifacts[1].ID)
	}
	if rep := arts.Verify(run.ID, runHeads(done)); !rep.OK {
		t.Fatalf("Verify after restart = %+v", rep)
	}
}

// A stage whose reply is larger than a turn carries hands on its full text as a
// file in the receiving thread's folder, and the turn names that file.
func TestWorkflowClippedArtifactNamesItsFullText(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(`case "$0" in
*ROLE:REVIEW*) printf '%s\n' '{"type":"text","text":"Fine. <verdict>APPROVE</verdict>"}' ;;
*ROLE:DESIGN*)
  big=$(head -c 20000 /dev/zero | tr '\0' x)
  printf '{"type":"text","text":"%s"}\n' "$big" ;;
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

	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	def := workflow.Workflow{
		Name: "clip",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design", Runtimes: opencode, Instructions: "ROLE:DESIGN"},
			{ID: "r", Key: "review", Kind: workflow.KindReview, Label: "Review", Runtimes: opencode, Instructions: "ROLE:REVIEW"},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}, {From: "d", To: "r"}},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	design, err := arts.Get(run.ID, done.Nodes["d"].Artifact)
	if err != nil {
		t.Fatal(err)
	}
	review := f.state(contracts.ThreadID(done.Nodes["r"].ThreadID))
	turn := userTexts(review)[0]
	full := f.copyPath(string(review.ID), design, "md")
	if !strings.Contains(turn, "Full text: "+full) {
		t.Fatalf("the review's turn does not name the full text %s:\n%.300s", full, turn)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("the full text was not written: %v", err)
	}
	if strings.Count(string(data), "x") < 20000 {
		t.Fatalf("the full text holds %d bytes of the reply, want all 20000", strings.Count(string(data), "x"))
	}
}

// The path helper and the copy names are stable, so a revision never overwrites
// another's copy.
func TestArtifactFileBaseNamesEachRevision(t *testing.T) {
	a := artifact.Artifact{Node: "design", Revision: 2, ID: "art-abc123"}
	if got := artifactFileBase(a); got != "artifact-design-r2-art-abc123" {
		t.Fatalf("file base = %q", got)
	}
	b := a
	b.Revision = 1
	if artifactFileBase(a) == artifactFileBase(b) {
		t.Fatal("two revisions share a file name")
	}
}

// A symlink the agent left in the checkout is never followed: the deliverables
// folder is refused rather than created outside the checkout.
func TestDeliverablesDirRefusesALinkOutOfTheCheckout(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".deliverables")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.MkdirAll(filepath.Join(".deliverables", "t1"), 0o755); err == nil {
		t.Fatal("the deliverables folder followed a symlink out of the checkout")
	}
	if _, err := os.Stat(filepath.Join(outside, "t1")); err == nil {
		t.Fatal("a folder was created outside the checkout")
	}
}

// writeFileIn replaces a symlink of the same name rather than writing through it.
func TestWriteFileInDoesNotWriteThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "copy.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := writeFileIn(root, ".", "copy.md", []byte("new")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(outside); string(got) != "keep" {
		t.Fatalf("the file outside the checkout was written: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "copy.md")); string(got) != "new" {
		t.Fatalf("the copy = %q, want the new text", got)
	}
}

// wfInputs hands a consumer the stages behind a gate, then the gate's decision; a
// compare that passed a lone candidate through hands on that candidate's output.
func TestWfInputsPassesThroughGatesAndLoneCandidates(t *testing.T) {
	def := workflow.Workflow{
		Name: "inputs",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design"},
			{ID: "r", Key: "review", Kind: workflow.KindReview, Label: "Review"},
			{ID: "h", Key: "gate", Kind: workflow.KindHuman, Label: "Gate"},
			{ID: "ia", Key: "a", Kind: workflow.KindImplement, Label: "A"},
			{ID: "ib", Key: "b", Kind: workflow.KindImplement, Label: "B"},
			{ID: "c", Key: "pick", Kind: workflow.KindCompare, Label: "Pick", Mode: workflow.ModePick},
			{ID: "x", Key: "check", Kind: workflow.KindReview, Label: "Check"},
		},
		Edges: []workflow.Edge{
			{From: "p", To: "d"}, {From: "d", To: "r"}, {From: "r", To: "h"},
			{From: "h", To: "ia"}, {From: "h", To: "ib"}, {From: "ia", To: "c"}, {From: "ib", To: "c"}, {From: "c", To: "x"},
		},
	}
	r, err := workflow.NewRun(def, "run-1", "p1", false, "task", nil, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	set := func(id, artifactID string) {
		r.Nodes[id].Status = workflow.StatusDone
		r.Nodes[id].Artifact = artifactID
	}
	set("p", "art-task")
	set("d", "art-design")
	set("r", "art-review")
	r.Nodes["r"].Verdict = "APPROVE"
	set("h", "art-decision")
	if got := wfInputs(r, "ia"); !slices.Equal(got, []string{"d", "r", "h"}) {
		t.Fatalf("a build behind a gate is given %v, want the design, the review, then the decision", got)
	}

	// A lone candidate: B was never taken, so the compare made no artifact and
	// hands on A's output.
	r.Nodes["ia"].Status = workflow.StatusDone
	r.Nodes["ia"].Artifact = "art-a"
	r.Nodes["ib"].Status = workflow.StatusSkipped
	r.Nodes["c"].Status = workflow.StatusDone
	r.Nodes["c"].Winner = "a"
	if got := wfInputs(r, "x"); !slices.Equal(got, []string{"ia"}) {
		t.Fatalf("a check after a lone candidate is given %v, want the candidate's own output", got)
	}
}

// An artifact linked to a project is fed to the orchestrator at the start of a
// new thread in that project, and not on its later turns.
func TestProjectArtifactBriefsANewThreadOnce(t *testing.T) {
	f := newWorktreeFixture(t)
	f.disp.artifacts = openArtifactStore(t)
	rec, err := f.disp.artifacts.Append("run-old", artifact.Artifact{
		Kind: artifact.KindDesign, Node: "design", Title: "Cache design", ThreadID: "th-old", Turn: 1,
		Author: "agent", Body: "PRIOR-DESIGN-MARKER", ProjectID: f.projectID,
	})
	if err != nil {
		t.Fatal(err)
	}
	type seenPrompt struct {
		thread contracts.ThreadID
		text   string
	}
	var mu sync.Mutex
	var seen []seenPrompt
	f.withTurnsObserved(`printf '{"type":"text","text":"ok"}\n'`, func(spec providers.SessionSpec) {
		mu.Lock()
		seen = append(seen, seenPrompt{thread: spec.ThreadID, text: spec.Prompt})
		mu.Unlock()
	})

	id := f.createThread("Fresh look", false)
	turnPrompts := func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, s := range seen {
			if s.thread == id {
				out = append(out, s.text)
			}
		}
		return out
	}
	f.mustCall("thread.turn.start", map[string]any{"threadId": id, "text": "look around"})
	first := turnPrompts()
	if len(first) == 0 {
		t.Fatal("no prompt captured for the first turn")
	}
	for _, want := range []string{"## Project artifacts", "(design, revision 1)", rec.ID, "Cache design", "PRIOR-DESIGN-MARKER"} {
		if !strings.Contains(first[0], want) {
			t.Fatalf("first-turn prompt lacks %q:\n%s", want, first[0])
		}
	}

	f.mustCall("thread.turn.start", map[string]any{"threadId": id, "text": "again"})
	later := turnPrompts()[len(first):]
	if len(later) == 0 {
		t.Fatal("no prompt captured for the second turn")
	}
	for _, p := range later {
		if strings.Contains(p, "## Project artifacts") || strings.Contains(p, "PRIOR-DESIGN-MARKER") {
			t.Fatalf("the later turn repeated the project artifacts:\n%s", p)
		}
	}
}

// A stage whose reply is blank and that changed no files fails with a note and
// records nothing. The same stage with a reply records its output, and the
// record names the turn's own inputs.
func TestWfOutcomeFailsABlankStageAndRecordsAFinishedOne(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	arts := openArtifactStore(t)
	f.disp.artifacts = arts
	ctx := context.Background()
	r := &workflow.Run{ID: "run-blank"}
	n := &workflow.Node{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design"}
	st := &domain.ThreadState{ID: "th-blank", Turn: 1, Messages: []domain.Message{
		{Author: "user", Text: "go"}, {Author: "agent", Text: "  "},
	}}

	blank := f.disp.wfOutcome(ctx, r, n, st)
	if !blank.Failed || !strings.Contains(blank.Note, "no output") || blank.Artifact != "" {
		t.Fatalf("blank stage = %+v, want a failure with a note and no artifact", blank)
	}
	if led, _ := arts.List(r.ID); len(led.Artifacts) != 0 {
		t.Fatalf("a blank stage recorded %d artifacts", len(led.Artifacts))
	}

	st.Messages[1].Text = "a cache"
	done := f.disp.wfOutcome(ctx, r, n, st)
	if done.Failed || done.Artifact == "" {
		t.Fatalf("finished stage = %+v, want an artifact and no failure", done)
	}
	a, err := arts.Get(r.ID, done.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	if a.Body != "a cache" || a.Kind != artifact.KindDesign || a.Node != "design" || a.Turn != 1 || a.Hash != done.ArtifactHash {
		t.Fatalf("recorded artifact = %+v", a)
	}
}
