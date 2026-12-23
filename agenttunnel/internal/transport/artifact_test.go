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
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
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

// anchorsOf maps every node's recorded artifact and decision to its hash, the
// anchors a verification checks the ledger against.
func anchorsOf(r *workflow.Run) map[string]string {
	out := map[string]string{}
	for _, nr := range r.Nodes {
		if nr.Artifact != "" {
			out[nr.Artifact] = nr.ArtifactHash
		}
		if nr.Decision != "" {
			out[nr.Decision] = nr.DecisionHash
		}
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
	if rep := arts.Verify(run.ID, anchorsOf(done)); !rep.OK {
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
	if rep := arts.Verify(run.ID, anchorsOf(done)); !rep.OK {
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
	unsafe := artifact.Artifact{Node: "../escape", Revision: 1, ID: "art-x"}
	if got := artifactFileBase(unsafe); got != "artifact-stage-r1-art-x" {
		t.Fatalf("unsafe node file base = %q", got)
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

// A human approving a review hands both the review's findings and the decision
// to the next stage; approving does not replace the review's artifact.
func TestHumanApprovalDeliversReviewAndDecision(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	f.withWorkflowScript(`case "$0" in
*ROLE:REVIEW*) printf '%s\n' '{"type":"text","text":"Found a cache bug. <verdict>REVISE</verdict>"}' ;;
*ROLE:BUILD*) printf '%s\n' '{"type":"text","text":"fixed the cache"}' ;;
*) printf '%s\n' '{"type":"text","text":"The design: add a cache."}' ;;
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
		Name: "approval",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design", Runtimes: opencode},
			{ID: "r", Key: "review", Kind: workflow.KindReview, Label: "Review", MaxLoops: 1, Runtimes: opencode, Instructions: "ROLE:REVIEW"},
			{ID: "b", Key: "build", Kind: workflow.KindImplement, Label: "Build", Runtimes: opencode, Instructions: "ROLE:BUILD"},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}, {From: "d", To: "r"}, {From: "r", To: "b"}},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	paused := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool {
		return r.Nodes["r"].Status == workflow.StatusWaiting
	})
	reviewArtID := paused.Nodes["r"].Artifact
	if reviewArtID == "" {
		t.Fatal("the paused review left no artifact")
	}
	if _, err := f.disp.WorkflowDecide(ctx, run.ID, "r", workflow.Decision{Action: workflow.DecideApprove}); err != nil {
		t.Fatalf("approve review: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	revArt, err := arts.Get(run.ID, reviewArtID)
	if err != nil {
		t.Fatal(err)
	}
	if done.Nodes["r"].Artifact != reviewArtID {
		t.Fatalf("review artifact after approval = %q, want the review's own %q", done.Nodes["r"].Artifact, reviewArtID)
	}
	decID := done.Nodes["r"].Decision
	if decID == "" || decID == reviewArtID {
		t.Fatalf("review decision after approval = %q, want the decision", decID)
	}
	decArt, err := arts.Get(run.ID, decID)
	if err != nil {
		t.Fatal(err)
	}
	turn := userTexts(f.state(contracts.ThreadID(done.Nodes["b"].ThreadID)))[0]
	for _, want := range []string{revArt.ID, revArt.Hash, "Found a cache bug.", decArt.ID, decArt.Hash, "approve"} {
		if !strings.Contains(turn, want) {
			t.Fatalf("the build's turn does not carry %q:\n%s", want, turn)
		}
	}
}

// A first stage receives the prompt once, not a second copy through the task
// artifact that is also carried and delivered.
func TestWorkflowFirstStageDoesNotRepeatThePrompt(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	f.withWorkflowScript(`printf '%s\n' '{"type":"text","text":"The design."}'`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	def := workflow.Workflow{
		Name: "prompt-once",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Solve: {{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design", Runtimes: opencode},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	turns := userTexts(f.state(contracts.ThreadID(done.Nodes["d"].ThreadID)))
	if len(turns) != 1 {
		t.Fatalf("design turns = %d, want 1", len(turns))
	}
	if got := strings.Count(turns[0], "Solve: cache"); got != 1 {
		t.Fatalf("the prompt appears %d times in the design's turn, want once:\n%s", got, turns[0])
	}
}

// An active run saved before artifacts existed still hands its completed
// stages' output downstream when a waiting gate is approved.
func TestWorkflowResumedWithoutArtifactsBackfillsUpstreamContext(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	store := openWorkflowStore(t)
	arts := openArtifactStore(t)
	f.disp.workflows = store
	f.disp.artifacts = arts
	ctx := context.Background()

	def := workflow.Workflow{
		Name: "resumed",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design"},
			{ID: "h", Key: "gate", Kind: workflow.KindHuman, Label: "Gate"},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}, {From: "d", To: "h"}},
	}
	old, err := workflow.NewRun(def, "run-old", f.projectID, false, "cache", nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	old.Nodes["p"].Status = workflow.StatusDone
	old.Nodes["d"].Status = workflow.StatusDone
	old.Nodes["d"].ThreadID = "th_old_design"
	old.Nodes["d"].Turn = 1
	old.Nodes["d"].Report = "The old design: cache the index."
	old.Nodes["h"].Status = workflow.StatusWaiting
	if err := store.SaveRun(old); err != nil {
		t.Fatal(err)
	}

	done, err := f.disp.WorkflowDecide(ctx, old.ID, "h", workflow.Decision{Action: workflow.DecideApprove})
	if err != nil {
		t.Fatalf("approve an older run: %v", err)
	}
	if done.Status != workflow.RunDone {
		t.Fatalf("the resumed run = %s, want done", done.Status)
	}
	for _, id := range []string{"p", "d"} {
		if done.Nodes[id].Artifact == "" {
			t.Fatalf("node %s has no artifact after backfill", id)
		}
	}
	if done.Nodes["h"].Decision == "" {
		t.Fatal("node h has no decision artifact after backfill")
	}
	prompt, err := arts.Get(old.ID, done.Nodes["p"].Artifact)
	if err != nil || prompt.Kind != artifact.KindTask || prompt.Body != "Task: cache" {
		t.Fatalf("backfilled prompt artifact = %+v, %v", prompt, err)
	}
	design, err := arts.Get(old.ID, done.Nodes["d"].Artifact)
	if err != nil || design.Kind != artifact.KindDesign || design.Body != "The old design: cache the index." {
		t.Fatalf("backfilled design artifact = %+v, %v", design, err)
	}
	decision, err := arts.Get(old.ID, done.Nodes["h"].Decision)
	if err != nil || decision.Kind != artifact.KindDecision {
		t.Fatalf("backfilled decision artifact = %+v, %v", decision, err)
	}
	if !slices.Contains(decision.Inputs, design.ID) {
		t.Fatalf("the gate decision's inputs = %v, want the backfilled design %s", decision.Inputs, design.ID)
	}
	if rep := arts.Verify(old.ID, anchorsOf(done)); !rep.OK {
		t.Fatalf("Verify after backfill = %+v", rep)
	}
}

// After a human pick, the compare's rationale and its decision render once each:
// the rationale as the compare's output, and the pick as the one decision block.
func TestWorkflowPickedCompareRendersOneDecisionBlock(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	arts := openArtifactStore(t)
	f.disp.artifacts = arts
	ctx := context.Background()
	def := workflow.Workflow{
		Name: "pick-prompt",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task"},
			{ID: "a", Key: "a", Kind: workflow.KindImplement, Label: "Build A"},
			{ID: "b", Key: "b", Kind: workflow.KindImplement, Label: "Build B"},
			{ID: "c", Key: "pick", Kind: workflow.KindCompare, Label: "Pick", Mode: workflow.ModePick},
			{ID: "x", Key: "check", Kind: workflow.KindReview, Label: "Check"},
		},
		Edges: []workflow.Edge{
			{From: "p", To: "a"}, {From: "p", To: "b"}, {From: "a", To: "c"}, {From: "b", To: "c"}, {From: "c", To: "x"},
		},
	}
	doneNodes := func(r *workflow.Run) {
		for _, id := range []string{"a", "b", "c"} {
			r.Nodes[id].Status = workflow.StatusDone
		}
	}

	r, err := workflow.NewRun(def, "run-pick-prompt", "p1", false, "task", nil, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	doneNodes(r)
	r.Nodes["c"].Winner = "b"
	cmp, err := arts.Append(r.ID, artifact.Artifact{
		Kind: artifact.KindCompare, Node: "pick", Author: "agent", ThreadID: "th_c", Body: "B is smaller. <winner>b</winner>",
	})
	if err != nil {
		t.Fatal(err)
	}
	dec, err := arts.Append(r.ID, artifact.Artifact{Kind: artifact.KindDecision, Node: "pick", Author: "user", Body: "pick\n\nb"})
	if err != nil {
		t.Fatal(err)
	}
	r.Nodes["c"].Artifact, r.Nodes["c"].ArtifactHash = cmp.ID, cmp.Hash
	r.Nodes["c"].Decision, r.Nodes["c"].DecisionHash = dec.ID, dec.Hash
	text, carried, err := f.disp.wfUpstreamText(ctx, r, "x")
	if err != nil {
		t.Fatalf("wfUpstreamText: %v", err)
	}
	if len(carried) != 2 || !strings.Contains(text, "## Output of Pick (compare)") || !strings.Contains(text, "B is smaller.") {
		t.Fatalf("the compare's rationale is not rendered as its output:\n%s", text)
	}
	if n := strings.Count(text, "## Decision from Pick"); n != 1 {
		t.Fatalf("decision blocks = %d, want 1:\n%s", n, text)
	}
	if n := strings.Count(text, "Winner: b"); n != 1 {
		t.Fatalf("winner lines = %d, want 1:\n%s", n, text)
	}

	// A compare with no human pick names the winner under its output header and
	// has no decision block.
	auto, err := workflow.NewRun(def, "run-auto-prompt", "p1", false, "task", nil, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	doneNodes(auto)
	auto.Nodes["c"].Winner = "a"
	cmp2, err := arts.Append(auto.ID, artifact.Artifact{
		Kind: artifact.KindCompare, Node: "pick", Author: "agent", ThreadID: "th_c2", Body: "A is smaller. <winner>a</winner>",
	})
	if err != nil {
		t.Fatal(err)
	}
	auto.Nodes["c"].Artifact, auto.Nodes["c"].ArtifactHash = cmp2.ID, cmp2.Hash
	text, _, err = f.disp.wfUpstreamText(ctx, auto, "x")
	if err != nil {
		t.Fatalf("wfUpstreamText auto: %v", err)
	}
	if strings.Contains(text, "## Decision from") || !strings.Contains(text, "## Output of Pick (compare)") || !strings.Contains(text, "Winner: a") {
		t.Fatalf("automatic compare prompt = \n%s", text)
	}
}

// Artifacts record the runtime actually used: a workflow stage takes the role
// settings' runtime through its thread state, and pipeline stages read their
// thread's mode or the orchestrator role's runtime.
func TestArtifactsRecordTheRuntimeActuallyUsed(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	f.disp.settings.SetRoleConfig(contracts.RoleDesigner, settings.RoleConfig{Harness: contracts.HarnessCodex, Model: "gpt-x"})
	f.withWorkflowScript(`printf '%s\n' '{"type":"text","text":"The design."}'`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	arts := openArtifactStore(t)
	f.disp.artifacts = arts
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	def := workflow.Workflow{
		Name: "role-runtime",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Add login. Task: {{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design"},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "login"})
	if err != nil {
		t.Fatalf("WorkflowBegin: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	design, err := arts.Get(run.ID, done.Nodes["d"].Artifact)
	if err != nil {
		t.Fatal(err)
	}
	if len(design.Runtimes) != 1 || design.Runtimes[0].Harness != contracts.HarnessCodex || design.Runtimes[0].Model != "gpt-x" {
		t.Fatalf("design runtimes = %+v, want the designer role's codex runtime", design.Runtimes)
	}

	pf, plan := artifactPipelineFixture(t)
	pf.disp.settings.SetRoleConfig(contracts.RoleOrchestrator, settings.RoleConfig{Harness: contracts.HarnessOpenCode, Model: "orch-model"})
	out := pf.mustCall("pipeline.advance", map[string]any{"threadId": plan}).(map[string]any)
	planArt := pf.artifactOfKind(pf.ledgerArtifacts(string(plan)), artifact.KindPlan)
	if len(planArt.Runtimes) != 1 || planArt.Runtimes[0].Harness != contracts.HarnessOpenCode {
		t.Fatalf("plan runtimes = %+v, want the plan panel's opencode runtime", planArt.Runtimes)
	}
	build := out["threadId"].(contracts.ThreadID)
	pf.received(build, planArt.ID)
	pf.agentSays(build, "Added the cache in cache.go.")
	out = pf.mustCall("pipeline.advance", map[string]any{"threadId": build, "harness": "opencode"}).(map[string]any)
	buildArt := pf.artifactOfKind(pf.ledgerArtifacts(string(plan)), artifact.KindImplement)
	if len(buildArt.Runtimes) != 1 || buildArt.Runtimes[0].Harness != contracts.HarnessOpenCode || buildArt.Runtimes[0].Model != "orch-model" {
		t.Fatalf("build runtimes = %+v, want the orchestrator role's runtime", buildArt.Runtimes)
	}
	review := out["threadId"].(contracts.ThreadID)
	pf.received(review, buildArt.ID)
	pf.agentSays(review, "Reviewed the cache.")
	pf.mustCall("pipeline.return", map[string]any{"threadId": review, "text": "fix the cache"})
	reviewArt := pf.artifactOfKind(pf.ledgerArtifacts(string(plan)), artifact.KindReview)
	if len(reviewArt.Runtimes) != 1 || reviewArt.Runtimes[0].Harness != contracts.HarnessOpenCode {
		t.Fatalf("review runtimes = %+v, want the review thread's solo runtime", reviewArt.Runtimes)
	}
}

// A two-lead team expands sparse per-lead overrides over the lead count with
// the orchestrator role's runtime, and a thread-scoped role override wins over
// the daemon settings for every lead that inherits it.
func TestThreadRuntimesExpandsLeadsAndThreadRoleOverride(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	f.disp.settings.SetRoleConfig(contracts.RoleOrchestrator, settings.RoleConfig{
		Harness: contracts.HarnessOpenCode, Model: "global-model",
	})
	id := f.createThread("Team", false)
	f.mustCall("thread.setLeads", map[string]any{"threadId": id, "count": 2})
	f.mustCall("thread.setLeadRuntime", map[string]any{
		"threadId": id, "index": 1, "harness": "claude", "model": "opus", "variant": "high",
	})

	got := f.disp.threadRuntimes(f.state(id))
	want := []contracts.LeadRuntime{
		{Harness: contracts.HarnessOpenCode, Model: "global-model"},
		{Harness: contracts.HarnessClaude, Model: "opus", Variant: "high"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("runtimes = %+v, want %+v", got, want)
	}

	// A harness-only thread role override drops the settings model it replaces.
	f.mustCall("thread.setRoleRuntime", map[string]any{
		"threadId": id, "role": string(contracts.RoleOrchestrator), "harness": "codex",
	})
	got = f.disp.threadRuntimes(f.state(id))
	want = []contracts.LeadRuntime{
		{Harness: contracts.HarnessCodex},
		{Harness: contracts.HarnessClaude, Model: "opus", Variant: "high"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("runtimes after harness-only role override = %+v, want %+v", got, want)
	}

	// A same-harness override keeps the setting's harness and replaces its model.
	f.mustCall("thread.setRoleRuntime", map[string]any{
		"threadId": id, "role": string(contracts.RoleOrchestrator),
		"harness": string(contracts.HarnessOpenCode), "model": "thread-model",
	})
	got = f.disp.threadRuntimes(f.state(id))
	if got[0].Harness != contracts.HarnessOpenCode || got[0].Model != "thread-model" {
		t.Fatalf("same-harness role override = %+v, want opencode/thread-model", got[0])
	}
}

// A refused decision neither backfills a finished legacy run nor appends its
// gates' decisions, and backfilling an active legacy run twice reuses the
// decision record already in the ledger.
func TestWorkflowDecideValidatesBeforeBackfillAndReusesGateDecisions(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	store := openWorkflowStore(t)
	arts := openArtifactStore(t)
	f.disp.workflows = store
	f.disp.artifacts = arts
	ctx := context.Background()

	def := workflow.Workflow{
		Name: "legacy-gate",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "h", Key: "gate", Kind: workflow.KindHuman, Label: "Gate"},
		},
		Edges: []workflow.Edge{{From: "p", To: "h"}},
	}
	doneRun, err := workflow.NewRun(def, "run-legacy-done", f.projectID, false, "cache", nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	doneRun.Status = workflow.RunDone
	doneRun.Nodes["p"].Status = workflow.StatusDone
	doneRun.Nodes["h"].Status = workflow.StatusDone
	doneRun.Nodes["h"].Note = "approved by a human"
	if err := store.SaveRun(doneRun); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := f.disp.WorkflowDecide(ctx, doneRun.ID, "h", workflow.Decision{Action: workflow.DecideApprove}); err == nil || !strings.Contains(err.Error(), "done") {
			t.Fatalf("decide on a finished legacy run = %v, want the run status error", err)
		}
	}
	if led, err := arts.List(doneRun.ID); err != nil || len(led.Artifacts) != 0 || len(led.Deliveries) != 0 {
		t.Fatalf("refused decisions backfilled a finished run's ledger: %+v, %v", led, err)
	}

	active, err := workflow.NewRun(def, "run-active-legacy", f.projectID, false, "cache", nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	active.Nodes["p"].Status = workflow.StatusDone
	active.Nodes["h"].Status = workflow.StatusDone
	active.Nodes["h"].Note = "approved by a human"
	if err := store.SaveRun(active); err != nil {
		t.Fatal(err)
	}
	first, err := store.GetRun(active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.disp.wfBackfill(ctx, first); err != nil {
		t.Fatalf("first backfill: %v", err)
	}
	led, err := arts.List(active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(led.Artifacts) != 2 {
		t.Fatalf("first backfill artifacts = %d, want the task and the gate decision", len(led.Artifacts))
	}
	// Crash before the run was saved: the next start loads the same run without
	// its artifacts and backfills again.
	second, err := store.GetRun(active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.disp.wfBackfill(ctx, second); err != nil {
		t.Fatalf("second backfill: %v", err)
	}
	if led, err = arts.List(active.ID); err != nil || len(led.Artifacts) != 2 {
		t.Fatalf("second backfill changed the ledger: %d artifacts, %v", len(led.Artifacts), err)
	}
	if second.Nodes["h"].Decision == "" || second.Nodes["h"].Decision != first.Nodes["h"].Decision {
		t.Fatalf("second backfill gate decision = %q, want the existing %q", second.Nodes["h"].Decision, first.Nodes["h"].Decision)
	}
	if rep := arts.Verify(active.ID, anchorsOf(second)); !rep.OK {
		t.Fatalf("Verify after repeated backfill = %+v", rep)
	}
}

// Without an artifact store the runner refuses to start and decisions fail with
// a clear error instead of dereferencing nil.
func TestWorkflowWithoutArtifactsDoesNotPanic(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	store := openWorkflowStore(t)
	def := workflow.Workflow{
		Name:  "guarded",
		Nodes: []workflow.Node{{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task"}, {ID: "h", Key: "gate", Kind: workflow.KindHuman, Label: "Gate"}},
		Edges: []workflow.Edge{{From: "p", To: "h"}},
	}
	run, err := workflow.NewRun(def, "run-guard", f.projectID, false, "task", nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	run.Nodes["h"].Status = workflow.StatusWaiting
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	f.disp.workflows = store
	f.disp.artifacts = nil

	stop := f.disp.StartWorkflows(context.Background())
	stop()
	if _, err := f.disp.WorkflowDecide(context.Background(), run.ID, "h", workflow.Decision{Action: workflow.DecideApprove}); err == nil || !strings.Contains(err.Error(), "artifacts are unavailable") {
		t.Fatalf("WorkflowDecide without artifacts: err = %v", err)
	}
	if out := f.disp.wfOutcome(context.Background(), run, &run.Def.Nodes[1], &domain.ThreadState{}); !out.Failed || out.Note != "artifacts are unavailable" {
		t.Fatalf("wfOutcome without artifacts = %+v", out)
	}
	if _, err := f.disp.wfRecordDecision(context.Background(), run, "h", workflow.Decision{Action: workflow.DecideApprove}); err == nil || !strings.Contains(err.Error(), "artifacts are unavailable") {
		t.Fatalf("wfRecordDecision without artifacts: err = %v", err)
	}
	if _, err := f.disp.recordDelivery(context.Background(), run.ID, "th-x", "text", nil); err == nil || !strings.Contains(err.Error(), "artifacts are unavailable") {
		t.Fatalf("recordDelivery without artifacts: err = %v", err)
	}
}
