package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/sources"
	"github.com/agenttunnel/agenttunnel-go/internal/steering"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
	"github.com/agenttunnel/agenttunnel-go/internal/usage"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// titleAwareWorkflowScript answers off-turn title sessions without running the
// stage script, so stages with side effects only react to real turns.
func titleAwareWorkflowScript(prompt, script string) string {
	if !strings.Contains(prompt, "Name this coding session") {
		return script
	}
	title := "Auto title"
	for _, line := range strings.Split(prompt, "\n") {
		if rest, ok := strings.CutPrefix(line, "Current title: "); ok {
			title = strings.TrimSpace(rest)
			break
		}
	}
	frame, err := json.Marshal(map[string]string{"type": "text", "text": title})
	if err != nil {
		return script
	}
	return "printf '%s\\n' '" + strings.ReplaceAll(string(frame), "'", `'\''`) + "'"
}

// withWorkflowScript wires the opencode and codex harnesses to one shell
// script, so a run can put its stages on different harnesses. The script
// answers by the role marker in each stage's instructions.
func (f *wtFixture) withWorkflowScript(script string) {
	driverFor := func(h contracts.Harness) providers.Driver {
		return providers.NewGenericDriver(h, "sh", func(spec providers.SessionSpec) (providers.CommandSpec, error) {
			return providers.CommandSpec{Binary: "sh", Args: []string{"-c", titleAwareWorkflowScript(spec.Prompt, script), spec.Prompt}, PromptVia: "arg"}, nil
		}, providers.JSONLineTranslator{})
	}
	runner := orchestrator.NewRunner(orchestrator.Deps{
		Engine: f.eng, Registry: providers.NewRegistry(driverFor(contracts.HarnessOpenCode), driverFor(contracts.HarnessCodex)),
		Roles: contracts.NewRoleRegistry(contracts.BuiltinRoles()...),
		Logs:  logstore.New(f.t.TempDir()), Ledger: usage.NewLedger(), Mailbox: contextstore.NewMailbox(),
		Inherited: contextstore.NewInheritedContext(f.t.TempDir()), Settings: f.disp.settings,
		Tools: toolbox.New(), Steering: steering.New(), Artifacts: f.disp.artifacts,
		Cfg: orchestrator.Config{MaxPasses: 1, MaxConcurrency: 2},
	})
	f.disp.runner, f.disp.orch, f.disp.steering = runner, orchestrator.New(runner), steering.New()
}

// workflowScript replies with a REVISE on the review's first pass and APPROVE
// after, so one run loops once through the design.
func workflowScript(dir string) string {
	counter := filepath.Join(dir, "review-count")
	return fmt.Sprintf(`case "$0" in
*ROLE:REVIEW*)
  n=$(cat %[1]q 2>/dev/null || echo 0)
  n=$((n+1))
  printf '%%s' "$n" > %[1]q
  if [ "$n" -eq 1 ]; then
    printf '%%s\n' '{"type":"text","text":"Needs work. <verdict>REVISE</verdict>"}'
  else
    printf '%%s\n' '{"type":"text","text":"Looks right. <verdict>APPROVE</verdict>"}'
  fi
  ;;
*ROLE:IMPLEMENT*) printf '%%s\n' '{"type":"text","text":"built it"}' ;;
*) printf '%%s\n' '{"type":"text","text":"The design: a cache."}' ;;
esac
`, counter)
}

// authWorkflow is the plan's example: design ↔ review, a human gate, two builds.
func authWorkflow() workflow.Workflow {
	return workflow.Workflow{
		Name: "auth",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Add login. Task: {{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design",
				Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}},
			{ID: "r", Key: "review", Kind: workflow.KindReview, Label: "Review", MaxLoops: 3,
				Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}, Instructions: "ROLE:REVIEW"},
			{ID: "h", Key: "gate", Kind: workflow.KindHuman, Label: "Gate"},
			{ID: "ia", Key: "a", Kind: workflow.KindImplement, Label: "Build A",
				Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}, Instructions: "ROLE:IMPLEMENT"},
			{ID: "ib", Key: "b", Kind: workflow.KindImplement, Label: "Build B",
				Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessCodex}}, Instructions: "ROLE:IMPLEMENT"},
		},
		Edges: []workflow.Edge{
			{From: "p", To: "d"}, {From: "d", To: "r"}, {From: "r", To: "d", Revise: true},
			{From: "r", To: "h"}, {From: "h", To: "ia"}, {From: "h", To: "ib"},
		},
	}
}

func openWorkflowStore(t *testing.T) *workflow.Store {
	t.Helper()
	s, err := workflow.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// waitRun re-reads the run from the store each time the runner reports a change
// to it, until cond holds. The timeout only fails a test that never settles.
func (f *wtFixture) waitRun(store *workflow.Store, d *Dispatcher, runID string, cond func(*workflow.Run) bool) *workflow.Run {
	f.t.Helper()
	changed := make(chan struct{}, 1)
	d.SetWorkflowNotifier(func(id string) {
		if id != runID {
			return
		}
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	deadline := time.After(15 * time.Second)
	for {
		r, err := store.GetRun(runID)
		if err != nil {
			f.t.Fatal(err)
		}
		if cond(r) {
			return r
		}
		select {
		case <-changed:
		case <-deadline:
			for id, nr := range r.Nodes {
				f.t.Logf("node %s: %s thread=%s turn=%d note=%q", id, nr.Status, nr.ThreadID, nr.Turn, nr.Note)
				if nr.ThreadID != "" {
					st := f.state(contracts.ThreadID(nr.ThreadID))
					for aid, a := range st.Agents {
						f.t.Logf("  agent %s status=%s reason=%q", aid, a.Status, a.Reason)
					}
				}
			}
			f.t.Fatalf("run %s never reached the state it was waited for", runID)
		}
	}
}

// A design ↔ review run asks for one revision, pauses at the human gate, and
// approving the gate fans out two builds on different harnesses.
func TestWorkflowRunLoopsThroughReviewThenWaitsAtGate(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(workflowScript(t.TempDir()))
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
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

	design := contracts.ThreadID(gated.Nodes["d"].ThreadID)
	f.received(design, "Feedback to address")
	if st := f.state(design); !strings.Contains(st.Messages[0].Text, "login with passkeys") {
		t.Fatalf("the design's first turn did not carry the task: %q", st.Messages[0].Text)
	}
	review := contracts.ThreadID(gated.Nodes["r"].ThreadID)
	if got := f.state(review); got.Turn != 2 || got.PipelineFrom != design {
		t.Fatalf("review = turn %d from %q; want its second turn, stacked on the design", got.Turn, got.PipelineFrom)
	}
	if got := f.threadsFrom(design); len(got) != 1 {
		t.Fatalf("threads from the design = %v, want one reused review", got)
	}
	if gated.Nodes["r"].Loops != 1 || gated.Nodes["r"].Verdict != "APPROVE" {
		t.Fatalf("review = loops %d verdict %q", gated.Nodes["r"].Loops, gated.Nodes["r"].Verdict)
	}

	if _, err := f.disp.WorkflowDecide(ctx, run.ID, "h", workflow.Decision{Action: workflow.DecideApprove}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	a := f.state(contracts.ThreadID(done.Nodes["ia"].ThreadID))
	b := f.state(contracts.ThreadID(done.Nodes["ib"].ThreadID))
	if a.SoloRuntime == nil || b.SoloRuntime == nil || a.SoloRuntime.Harness != contracts.HarnessOpenCode || b.SoloRuntime.Harness != contracts.HarnessCodex {
		t.Fatalf("builds run on %+v and %+v, want opencode and codex", a.SoloRuntime, b.SoloRuntime)
	}
	if a.PipelineFrom != review || b.PipelineFrom != review {
		t.Fatalf("builds stack on %q and %q, want the review %s", a.PipelineFrom, b.PipelineFrom, review)
	}
}

// A run saved while its stage was running is finished by a fresh dispatcher:
// the boot recovery reads the stored run and drives it on.
func TestWorkflowRecoversAfterRestart(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(workflowScript(t.TempDir()))
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
	ctx := context.Background()

	// No runner is running: the run starts, and the design runs but nothing
	// reads its outcome.
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: authWorkflow(), ProjectID: f.projectID, Task: "login"})
	if err != nil {
		t.Fatal(err)
	}
	design := contracts.ThreadID(run.Nodes["d"].ThreadID)
	f.received(design, "login")

	// The restarted daemon builds its dispatcher over the same engine and store.
	restarted := NewDispatcher(DispatcherDeps{
		Engine: f.eng, Runner: f.disp.runner, Orchestrator: f.disp.orch, Settings: f.disp.settings,
		Logs: f.disp.logs, Workflows: store, Artifacts: f.disp.artifacts, BaseCtx: ctx,
	})
	stop := restarted.StartWorkflows(ctx)
	defer stop()

	gated := f.waitRun(store, restarted, run.ID, func(r *workflow.Run) bool {
		return r.Nodes["h"].Status == workflow.StatusWaiting
	})
	if gated.Nodes["d"].ThreadID != string(design) {
		t.Fatalf("the restarted runner opened a second design thread: %s", gated.Nodes["d"].ThreadID)
	}
}

// templateScript approves every review, makes the build's change in its
// checkout, and answers every other stage with a plain reply.
func templateScript() string {
	return `case "$0" in
*"Review this stage"*) printf '%s\n' '{"type":"text","text":"Ready. <verdict>APPROVE</verdict>"}' ;;
*"Implement the approved plan"*)
  echo built > built.txt && git add built.txt
  printf '%s\n' '{"type":"text","text":"built the cache"}' ;;
*) printf '%s\n' '{"type":"text","text":"stage output"}' ;;
esac
`
}

// The built-in template runs from its prompt to done with its reviews approving,
// and the plan's turn carries the approved design, not just the review's reply.
func TestBuiltInTemplateRunsEndToEnd(t *testing.T) {
	// The build review reads its checkout against origin/main, so the fixture has an origin.
	f, _ := newReviewFixture(t)
	f.withWorkflowScript(templateScript())
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	def := workflow.Template()
	for i, n := range def.Nodes {
		switch n.Kind {
		case workflow.KindDesign, workflow.KindPlan, workflow.KindImplement, workflow.KindReview:
			def.Nodes[i].Runtimes = []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
		}
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "add a cache"})
	if err != nil {
		t.Fatal(err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	for _, id := range []string{"review-design", "review-plan", "review-build"} {
		if done.Nodes[id].Verdict != "APPROVE" {
			t.Fatalf("%s verdict = %q, want APPROVE", id, done.Nodes[id].Verdict)
		}
	}
	plan := f.state(contracts.ThreadID(done.Nodes["plan"].ThreadID))
	if !strings.Contains(plan.Messages[0].Text, "## Output of Design (design)") {
		t.Fatalf("the plan's first turn does not carry the approved design:\n%s", plan.Messages[0].Text)
	}
}

// A design reports its risk in a <var> tag, and the condition on each build arm
// sends the run down the matching one: the other arm is skipped and never gets a thread.
func TestWorkflowVariableRoutesTheRunDownOneArm(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(`case "$0" in
*ROLE:DESIGN*) printf '%s\n' '{"type":"text","text":"Risky. <var name=\"risk\">high</var>"}' ;;
*) printf '%s\n' '{"type":"text","text":"built it"}' ;;
esac
`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	def := workflow.Workflow{
		Name: "branch",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design", Runtimes: opencode, Instructions: "ROLE:DESIGN"},
			{ID: "hi", Key: "fast", Kind: workflow.KindImplement, Label: "High risk", Runtimes: opencode, Instructions: "ROLE:IMPLEMENT"},
			{ID: "lo", Key: "safe", Kind: workflow.KindImplement, Label: "Low risk", Runtimes: opencode, Instructions: "ROLE:IMPLEMENT"},
		},
		Edges: []workflow.Edge{
			{From: "p", To: "d"},
			{From: "d", To: "hi", When: `design.risk == "high"`},
			{From: "d", To: "lo", When: `design.risk == "low"`},
		},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "login"})
	if err != nil {
		t.Fatal(err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	if done.Nodes["d"].Vars["risk"] != "high" {
		t.Fatalf("design vars = %v, want risk=high", done.Nodes["d"].Vars)
	}
	if done.Nodes["hi"].ThreadID == "" || done.Nodes["hi"].Status != workflow.StatusDone {
		t.Fatalf("taken arm = %s thread %q, want a finished build", done.Nodes["hi"].Status, done.Nodes["hi"].ThreadID)
	}
	if done.Nodes["lo"].Status != workflow.StatusSkipped || done.Nodes["lo"].ThreadID != "" {
		t.Fatalf("untaken arm = %s thread %q, want skipped with no thread", done.Nodes["lo"].Status, done.Nodes["lo"].ThreadID)
	}
	design := f.state(contracts.ThreadID(done.Nodes["d"].ThreadID))
	if !strings.Contains(design.Messages[0].Text, `<var name="NAME">`) || !strings.Contains(design.Messages[0].Text, "risk") {
		t.Fatalf("design's turn did not ask for the risk variable: %q", design.Messages[0].Text)
	}
}

// Two builds each change their own file. A pick compare reads the first
// candidate's checkout and names <winner>b</winner>, so the review after it runs
// on B's checkout, not A's.
func TestWorkflowComparePicksTheWinnersCheckout(t *testing.T) {
	f, _ := newReviewFixture(t)
	f.withWorkflowScript(`case "$0" in
*ROLE:BUILD-A*) echo a > a.txt && git add a.txt && printf '%s\n' '{"type":"text","text":"a built"}' ;;
*ROLE:BUILD-B*) echo b > b.txt && git add b.txt && printf '%s\n' '{"type":"text","text":"b built"}' ;;
*ROLE:COMPARE*) printf '%s\n' '{"type":"text","text":"B is smaller. <winner>b</winner>"}' ;;
*ROLE:REVIEW*) printf '%s\n' '{"type":"text","text":"Fine. <verdict>APPROVE</verdict>"}' ;;
esac
`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	def := workflow.Workflow{
		Name: "compare",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "a", Key: "a", Kind: workflow.KindImplement, Label: "Build A", Runtimes: opencode, Instructions: "ROLE:BUILD-A"},
			{ID: "b", Key: "b", Kind: workflow.KindImplement, Label: "Build B", Runtimes: opencode, Instructions: "ROLE:BUILD-B"},
			{ID: "c", Key: "pick", Kind: workflow.KindCompare, Label: "Pick", Mode: workflow.ModePick, Criteria: "smaller diff",
				Runtimes: opencode, Instructions: "ROLE:COMPARE"},
			{ID: "rv", Key: "check", Kind: workflow.KindReview, Label: "Check", Runtimes: opencode, Instructions: "ROLE:REVIEW"},
		},
		Edges: []workflow.Edge{
			{From: "p", To: "a"}, {From: "p", To: "b"}, {From: "a", To: "c"}, {From: "b", To: "c"}, {From: "c", To: "rv"},
		},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "pick a build"})
	if err != nil {
		t.Fatal(err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	if done.Nodes["c"].Winner != "b" {
		t.Fatalf("winner = %q, want b", done.Nodes["c"].Winner)
	}
	a := f.state(contracts.ThreadID(done.Nodes["a"].ThreadID))
	b := f.state(contracts.ThreadID(done.Nodes["b"].ThreadID))
	compare := f.state(contracts.ThreadID(done.Nodes["c"].ThreadID))
	review := f.state(contracts.ThreadID(done.Nodes["rv"].ThreadID))
	if a.Worktree == nil || b.Worktree == nil || a.Worktree.Path == b.Worktree.Path {
		t.Fatalf("the builds need their own checkouts: a=%+v b=%+v", a.Worktree, b.Worktree)
	}
	if compare.Worktree == nil || compare.Worktree.Path != a.Worktree.Path {
		t.Fatalf("the pick reads the first candidate's checkout: %+v", compare.Worktree)
	}
	if !strings.Contains(compare.Messages[0].Text, "Candidates: a, b") {
		t.Fatalf("the pick's turn does not name its candidates: %q", compare.Messages[0].Text)
	}
	if review.Worktree == nil || review.Worktree.Path != b.Worktree.Path {
		t.Fatalf("the review after the pick runs on %+v, want the winner's checkout %s", review.Worktree, b.Worktree.Path)
	}
}

// A merge compare stacks on the first candidate in its own checkout, and its
// turn names the other candidate's branch to bring in.
func TestWorkflowMergeStacksOnTheFirstCandidate(t *testing.T) {
	f, _ := newReviewFixture(t)
	f.withWorkflowScript(`case "$0" in
*ROLE:BUILD-A*) echo a > a.txt && git add a.txt && printf '%s\n' '{"type":"text","text":"a built"}' ;;
*ROLE:BUILD-B*) echo b > b.txt && git add b.txt && printf '%s\n' '{"type":"text","text":"b built"}' ;;
*) printf '%s\n' '{"type":"text","text":"merged"}' ;;
esac
`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	def := workflow.Workflow{
		Name: "merge",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "a", Key: "a", Kind: workflow.KindImplement, Label: "Build A", Runtimes: opencode, Instructions: "ROLE:BUILD-A"},
			{ID: "b", Key: "b", Kind: workflow.KindImplement, Label: "Build B", Runtimes: opencode, Instructions: "ROLE:BUILD-B"},
			{ID: "m", Key: "merged", Kind: workflow.KindCompare, Label: "Merge", Mode: workflow.ModeMerge, Runtimes: opencode},
		},
		Edges: []workflow.Edge{{From: "p", To: "a"}, {From: "p", To: "b"}, {From: "a", To: "m"}, {From: "b", To: "m"}},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "combine"})
	if err != nil {
		t.Fatal(err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	a := f.state(contracts.ThreadID(done.Nodes["a"].ThreadID))
	b := f.state(contracts.ThreadID(done.Nodes["b"].ThreadID))
	m := f.state(contracts.ThreadID(done.Nodes["m"].ThreadID))
	if m.PipelineFrom != contracts.ThreadID(done.Nodes["a"].ThreadID) {
		t.Fatalf("merge stacks on %q, want the first candidate", m.PipelineFrom)
	}
	if m.Worktree == nil || m.Worktree.Path == a.Worktree.Path || m.Worktree.Path == b.Worktree.Path {
		t.Fatalf("a merge works in its own checkout: %+v", m.Worktree)
	}
	if !strings.Contains(m.Messages[0].Text, b.Worktree.Branch) {
		t.Fatalf("the merge's turn does not name B's branch %q: %q", b.Worktree.Branch, m.Messages[0].Text)
	}
}

// A url source is fetched into the design's own checkout before its first turn,
// and the turn names the file. A source that cannot be fetched stays a link.
func TestWorkflowFetchesAURLSourceIntoTheThread(t *testing.T) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body><p>The cache TTL is 60s.</p></body></html>"))
	}))
	defer page.Close()

	f := newWorktreeFixture(t)
	f.withWorkflowScript(`printf '%s\n' '{"type":"text","text":"ok"}'`)
	// The test page is on loopback; production keeps the public-only rule.
	f.disp.fetch = sources.Fetcher{AllowAddr: func(net.IP) bool { return true }}
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	spec := page.URL + "/spec"
	dead := "http://127.0.0.1:1/gone"
	opencode := []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}
	def := workflow.Workflow{
		Name: "sources",
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}}"},
			{ID: "s", Key: "spec", Kind: workflow.KindContext, Source: &workflow.Source{Type: "url", Ref: spec}},
			{ID: "x", Key: "dead", Kind: workflow.KindContext, Source: &workflow.Source{Type: "url", Ref: dead}},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design", Runtimes: opencode},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}, {From: "s", To: "d"}, {From: "x", To: "d"}},
	}
	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: def, ProjectID: f.projectID, Task: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })

	design := f.state(contracts.ThreadID(done.Nodes["d"].ThreadID))
	if design.Worktree == nil {
		t.Fatal("the design has no checkout to fetch into")
	}
	file := sources.Path("url", spec, filepath.Join(design.Worktree.Path, ".deliverables", done.Nodes["d"].ThreadID, "sources"))
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("the page was not fetched into the checkout: %v", err)
	}
	if !strings.Contains(string(got), "The cache TTL is 60s.") {
		t.Fatalf("fetched source = %q", got)
	}
	first := design.Messages[0].Text
	if !strings.Contains(first, file) {
		t.Fatalf("the turn does not name the fetched file %s: %q", file, first)
	}
	if !strings.Contains(first, "## Context: link\n"+dead) {
		t.Fatalf("a source that failed to fetch should stay a link: %q", first)
	}
}

// One saved workflow runs twice with different tasks and input values: each
// run's first turn carries its own values, the default applies when an input is
// left blank, and the saved definition is the same afterwards.
func TestSavedWorkflowRunsTwiceWithItsOwnTasks(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(`printf '%s\n' '{"type":"text","text":"ok"}'`)
	store := openWorkflowStore(t)
	f.disp.workflows = store
	f.disp.artifacts = openArtifactStore(t)
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	saved, err := store.Save(workflow.Workflow{
		Name:   "tone",
		Inputs: []workflow.Input{{Name: "tone", Default: "plain"}},
		Nodes: []workflow.Node{
			{ID: "p", Key: "p", Kind: workflow.KindPrompt, Prompt: "Task: {{task}} in a {{input.tone}} tone"},
			{ID: "d", Key: "design", Kind: workflow.KindDesign, Label: "Design",
				Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode}}},
		},
		Edges: []workflow.Edge{{From: "p", To: "d"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	first, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: saved, ProjectID: f.projectID, Task: "login"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: saved, ProjectID: f.projectID, Task: "cache", Inputs: map[string]string{"tone": "terse"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []struct {
		id, want, notWant string
	}{
		{first.ID, "Task: login in a plain tone", "cache"},
		{second.ID, "Task: cache in a terse tone", "login"},
	} {
		done := f.waitRun(store, f.disp, run.id, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
		design := f.state(contracts.ThreadID(done.Nodes["d"].ThreadID))
		text := design.Messages[0].Text
		if !strings.Contains(text, run.want) || strings.Contains(text, run.notWant) {
			t.Fatalf("run %s: first turn = %q, want %q and not %q", run.id, text, run.want, run.notWant)
		}
	}

	after, err := store.Get(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Nodes[0].Prompt != saved.Nodes[0].Prompt || after.Inputs[0].Default != "plain" {
		t.Fatalf("a run changed the saved workflow: %+v", after)
	}
}

// A run paused at its gate is edited: one pending build is removed and a new
// one added. Approving the gate runs the new build on its own thread, and the
// removed one never starts.
func TestWorkflowRunEditAddsAndRemovesSteps(t *testing.T) {
	f := newWorktreeFixture(t)
	f.withWorkflowScript(workflowScript(t.TempDir()))
	store := openWorkflowStore(t)
	f.disp.workflows = store
	ctx := context.Background()
	stop := f.disp.StartWorkflows(ctx)
	defer stop()

	run, err := f.disp.WorkflowBegin(ctx, WorkflowStart{Def: authWorkflow(), ProjectID: f.projectID, Task: "login with passkeys"})
	if err != nil {
		t.Fatalf("WorkflowBegin: %v", err)
	}
	f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Nodes["h"].Status == workflow.StatusWaiting })

	swapBuild := func() workflow.Workflow {
		def := authWorkflow()
		def.Nodes = append(def.Nodes[:5], workflow.Node{ID: "ic", Key: "c", Kind: workflow.KindImplement, Label: "Build C",
			Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessCodex}}, Instructions: "ROLE:IMPLEMENT"})
		def.Edges = append(def.Edges[:5], workflow.Edge{From: "h", To: "ic"})
		return def
	}
	edited, err := f.disp.WorkflowEdit(ctx, run.ID, swapBuild())
	if err != nil {
		t.Fatalf("WorkflowEdit: %v", err)
	}
	if _, ok := edited.Nodes["ib"]; ok || edited.Nodes["ic"].Status != workflow.StatusPending {
		t.Fatalf("edited nodes = %+v, want ib gone and ic pending", edited.Nodes)
	}

	// Rewriting what already ran is refused, and leaves the run as it was.
	rewrite := swapBuild()
	rewrite.Nodes[1].Kind = workflow.KindPlan
	if _, err := f.disp.WorkflowEdit(ctx, run.ID, rewrite); err == nil {
		t.Fatal("changing the finished design's kind was allowed")
	}

	if _, err := f.disp.WorkflowDecide(ctx, run.ID, "h", workflow.Decision{Action: workflow.DecideApprove}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	done := f.waitRun(store, f.disp, run.ID, func(r *workflow.Run) bool { return r.Status == workflow.RunDone })
	c := f.state(contracts.ThreadID(done.Nodes["ic"].ThreadID))
	if c.SoloRuntime == nil || c.SoloRuntime.Harness != contracts.HarnessCodex {
		t.Fatalf("added build runs on %+v, want codex", c.SoloRuntime)
	}
	if len(f.threadsFrom(contracts.ThreadID(done.Nodes["r"].ThreadID))) != 2 {
		t.Fatalf("threads stacked on the review = %v, want build A and the added build C", f.threadsFrom(contracts.ThreadID(done.Nodes["r"].ThreadID)))
	}
}
