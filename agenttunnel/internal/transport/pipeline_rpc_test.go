package transport

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/steering"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
	"github.com/agenttunnel/agenttunnel-go/internal/usage"
)

// withTurns wires a real orchestrator into the fixture over a harness that
// exits at once, so handoffs run real turns whose user message is recorded.
func (f *wtFixture) withTurns() { f.withTurnsRunning("true") }

// withTurnsRunning is withTurns with the shell script each agent run executes.
func (f *wtFixture) withTurnsRunning(script string) { f.withTurnsObserved(script, nil) }

// withTurnsObserved is withTurnsRunning with a hook that sees every run's spec
// before it starts, so a test can read the prompt the orchestrator was given.
func (f *wtFixture) withTurnsObserved(script string, observe func(providers.SessionSpec)) {
	driver := providers.NewGenericDriver(contracts.HarnessOpenCode, "sh", func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		if observe != nil {
			observe(spec)
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
	}, providers.JSONLineTranslator{})
	runner := orchestrator.NewRunner(orchestrator.Deps{
		Engine: f.eng, Registry: providers.NewRegistry(driver),
		Roles: contracts.NewRoleRegistry(contracts.BuiltinRoles()...),
		Logs:  logstore.New(f.t.TempDir()), Ledger: usage.NewLedger(), Mailbox: contextstore.NewMailbox(),
		Inherited: contextstore.NewInheritedContext(f.t.TempDir()), Settings: f.disp.settings,
		Tools: toolbox.New(), Steering: steering.New(), Artifacts: f.disp.artifacts,
		Cfg: orchestrator.Config{MaxPasses: 1, MaxConcurrency: 2},
	})
	f.disp.runner, f.disp.orch, f.disp.steering = runner, orchestrator.New(runner), steering.New()
	// A turn keeps writing after the assertion that watched its first message
	// returns, while the harness TempDirs' cleanups run before eng.Close,
	// which newWorktreeFixture registers first. A writer under a RemoveAll
	// is CI's "directory not empty" flake, so the fixture drains last.
	f.t.Cleanup(f.drainTurns)
}

// drainTurns waits for every dispatched turn to settle, so cleanup removes no
// directory a writer still uses. Terminal agent status is the turn's durable
// end — finishTurn writes the message, card and deliverable before anchors
// turn terminal — and a settling turn can itself open a thread (Autopilot's
// review), so passes repeat until they only see threads they have drained.
func (f *wtFixture) drainTurns() {
	var seen []contracts.ThreadID
	for {
		ids, err := f.eng.Threads(f.ctx)
		if err != nil {
			f.t.Fatalf("drain: %v", err)
		}
		var fresh []contracts.ThreadID
		for _, id := range ids {
			if !slices.Contains(seen, id) {
				fresh = append(fresh, id)
			}
		}
		if len(fresh) == 0 {
			return
		}
		seen = append(seen, fresh...)
		for _, id := range fresh {
			waitThreadState(f.t, f.eng, id, settled)
		}
	}
}

// settled reports whether a thread holds no agent still pending or running.
func settled(st *domain.ThreadState) bool {
	for _, a := range st.Agents {
		if !a.Status.Terminal() {
			return false
		}
	}
	return true
}

// received waits until thread id holds a message containing text.
func (f *wtFixture) received(id contracts.ThreadID, text string) *domain.ThreadState {
	f.t.Helper()
	return waitThreadState(f.t, f.eng, id, func(st *domain.ThreadState) bool {
		for _, m := range st.Messages {
			if strings.Contains(m.Text, text) {
				return true
			}
		}
		return false
	})
}

// threadsFrom lists the threads that carry on from id.
func (f *wtFixture) threadsFrom(id contracts.ThreadID) []contracts.ThreadID {
	ids, _ := f.eng.Threads(f.ctx)
	var out []contracts.ThreadID
	for _, other := range ids {
		if f.state(other).PipelineFrom == id {
			out = append(out, other)
		}
	}
	return out
}

// A plan hands its plan to one build thread; a revised plan goes to that same
// build instead of starting another.
func TestPipelinePlanAdvancesToOneBuild(t *testing.T) {
	f, _ := newReviewFixture(t)
	f.withTurns()
	plan := f.createThread("Cache the index", false)
	f.mustCall("thread.setPlan", map[string]any{"threadId": plan, "runtimes": []map[string]any{{"harness": "opencode"}}})

	if _, err := f.call("pipeline.advance", map[string]any{"threadId": plan}); err == nil || !strings.Contains(err.Error(), "no plan") {
		t.Fatalf("advance without a plan: err = %v", err)
	}
	setPlan := func(text string) {
		if err := f.eng.Dispatch(f.ctx, contracts.Command{
			ID: f.disp.nextID(), Type: contracts.CmdSharedContextSet, ThreadID: plan,
			SharedContext: &contracts.SharedContextSet{Key: planContextKey, Value: text},
		}); err != nil {
			t.Fatal(err)
		}
	}
	setPlan("# Cache the index\n## Steps\n1. Add the cache.")

	out := f.mustCall("pipeline.advance", map[string]any{"threadId": plan, "note": "keep it small"}).(map[string]any)
	build := out["threadId"].(contracts.ThreadID)
	if out["created"] != true {
		t.Fatalf("first advance = %+v, want a new build", out)
	}
	st := f.received(build, "1. Add the cache.")
	if st.PipelineFrom != plan || st.Mode() != contracts.ModeImplement || st.Title != "Build: Cache the index" {
		t.Fatalf("build = from %q mode %q title %q", st.PipelineFrom, st.Mode(), st.Title)
	}
	if !strings.Contains(st.Messages[0].Text, "keep it small") {
		t.Fatalf("the note did not travel: %q", st.Messages[0].Text)
	}

	setPlan("# Cache the index\n## Changes since last revision\nUse an LRU.")
	out = f.mustCall("pipeline.advance", map[string]any{"threadId": plan}).(map[string]any)
	if out["threadId"] != build || out["created"] != false {
		t.Fatalf("second advance = %+v, want the existing build %s", out, build)
	}
	f.received(build, "Use an LRU.")

	// A hand-edited diagram becomes the plan the next turn revises.
	edited := "# Cache the index\n```mermaid\nflowchart LR\n  api --> cache\n```"
	f.mustCall("plan.save", map[string]any{"threadId": plan, "plan": edited})
	if got := f.state(plan); got.Shared[planContextKey] != edited || got.SharedAuthors[planContextKey] != planEditor {
		t.Fatalf("saved plan = %q by %q", got.Shared[planContextKey], got.SharedAuthors[planContextKey])
	}
	if _, err := f.call("plan.save", map[string]any{"threadId": build, "plan": edited}); err == nil {
		t.Fatal("plan.save on a build thread")
	}
	if got := f.threadsFrom(plan); len(got) != 1 {
		t.Fatalf("threads from the plan = %v, want one build", got)
	}
}

// A build moves to a review that reads the build's own checkout, uncommitted
// edits included, and the review's findings go back to the build.
func TestPipelineBuildAdvancesToReviewOfItsCheckout(t *testing.T) {
	f, _ := newReviewFixture(t)
	f.withTurns()
	build := f.createThread("Cache", true)

	if _, err := f.call("pipeline.advance", map[string]any{"threadId": build}); err == nil || !strings.Contains(err.Error(), "not built") {
		t.Fatalf("advance before any turn: err = %v", err)
	}
	if err := f.eng.Dispatch(f.ctx, contracts.Command{
		ID: f.disp.nextID(), Type: contracts.CmdMessageAppend, ThreadID: build,
		Message: &contracts.MessageSent{MessageID: "m1", Author: "user", Text: "build it"},
	}); err != nil {
		t.Fatal(err)
	}
	wt := f.state(build).Worktree
	if err := os.WriteFile(filepath.Join(wt.Path, "cache.go"), []byte("package cache\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, wt.Path, "add", "cache.go") // staged, not committed

	out := f.mustCall("pipeline.advance", map[string]any{"threadId": build, "harness": "opencode"}).(map[string]any)
	review := out["threadId"].(contracts.ThreadID)
	st := f.received(review, reviewOpener)
	if st.PipelineFrom != build || !st.Interview || st.SoloRuntime == nil || st.SoloRuntime.Harness != contracts.HarnessOpenCode {
		t.Fatalf("review = from %q interview %v solo %+v", st.PipelineFrom, st.Interview, st.SoloRuntime)
	}
	if st.Worktree == nil || !st.Worktree.Inherited || st.Worktree.Path != wt.Path {
		t.Fatalf("review worktree = %+v, want the build's %s shared", st.Worktree, wt.Path)
	}
	res := f.mustCall("review.branch", map[string]any{"threadId": review}).(map[string]any)
	if files := res["diff"].(gitdiff.Diff).Files; len(files) != 1 || files[0].Path != "cache.go" {
		t.Fatalf("review diff files = %+v, want the uncommitted cache.go", files)
	}

	if _, err := f.call("pipeline.advance", map[string]any{"threadId": review}); err == nil {
		t.Fatal("a review has no next stage")
	}
	f.agentSays(review, reviewOpener)
	f.mustCall("pipeline.return", map[string]any{"threadId": review, "text": "cache.go: evict on write"})
	f.received(build, "cache.go: evict on write")

	if _, err := f.call("pipeline.return", map[string]any{"threadId": build, "text": "x"}); err == nil || !strings.Contains(err.Error(), "no earlier stage") {
		t.Fatalf("return from a thread outside a pipeline: err = %v", err)
	}
}

// setDesign gives a thread its designer and the design the designer returned.
func (f *wtFixture) setDesign(id contracts.ThreadID, design string) {
	f.mustCall("thread.setDesign", map[string]any{"threadId": id, "harness": "opencode"})
	if err := f.eng.Dispatch(f.ctx, contracts.Command{
		ID: f.disp.nextID(), Type: contracts.CmdSharedContextSet, ThreadID: id,
		SharedContext: &contracts.SharedContextSet{Key: designContextKey, Value: design, AuthorID: "design"},
	}); err != nil {
		f.t.Fatal(err)
	}
}

// design.save only edits a design thread; a build cannot take one.
func TestDesignSaveRefusedOnImplementThread(t *testing.T) {
	f, _ := newReviewFixture(t)
	build := f.createThread("Cache", false)
	if _, err := f.call("design.save", map[string]any{"threadId": build, "design": "x"}); err == nil || !strings.Contains(err.Error(), "not a design thread") {
		t.Fatalf("design.save on an implement thread: err = %v", err)
	}
}

// A hand edit to the design lands as the user's, and the next handoff carries it.
func TestDesignHandEditLands(t *testing.T) {
	f, _ := newReviewFixture(t)
	design := f.createThread("Queue", false)
	f.setDesign(design, "# Queue\n```mermaid\nflowchart LR\n  api --> q\n```")

	edited := "# Queue\n```mermaid\nflowchart LR\n  api --> worker\n```"
	f.mustCall("design.save", map[string]any{"threadId": design, "design": edited})
	if got := f.state(design); got.Shared[designContextKey] != edited || got.SharedAuthors[designContextKey] != planEditor {
		t.Fatalf("saved design = %q by %q", got.Shared[designContextKey], got.SharedAuthors[designContextKey])
	}
}

// A design hands off to a plan by default, and to an implement when asked. Each
// new thread's first message carries the design.
func TestDesignAdvancesToPlanOrImplement(t *testing.T) {
	f, _ := newReviewFixture(t)
	f.withTurns()

	if _, err := f.call("pipeline.advance", map[string]any{"threadId": f.createThread("Empty", false)}); err == nil {
		t.Fatal("advance on a thread with no mode to advance from")
	}

	planDesign := f.createThread("Queue", false)
	f.setDesign(planDesign, "# Queue\n```mermaid\nflowchart LR\n  api --> worker\n```")
	out := f.mustCall("pipeline.advance", map[string]any{"threadId": planDesign}).(map[string]any)
	plan := out["threadId"].(contracts.ThreadID)
	st := f.received(plan, "api --> worker")
	if st.PipelineFrom != planDesign || st.Mode() != contracts.ModePlan || st.Title != "Plan: Queue" {
		t.Fatalf("plan = from %q mode %q title %q", st.PipelineFrom, st.Mode(), st.Title)
	}

	implDesign := f.createThread("Cache", false)
	f.setDesign(implDesign, "# Cache\n```mermaid\nflowchart LR\n  api --> cache\n```")
	out = f.mustCall("pipeline.advance", map[string]any{"threadId": implDesign, "mode": "implement"}).(map[string]any)
	build := out["threadId"].(contracts.ThreadID)
	st = f.received(build, "api --> cache")
	if st.PipelineFrom != implDesign || st.Mode() != contracts.ModeImplement || st.Title != "Implement: Cache" {
		t.Fatalf("implement = from %q mode %q title %q", st.PipelineFrom, st.Mode(), st.Title)
	}
}

// Once a design has opened a plan, advancing it to implement is refused and
// names the plan as the place to go on.
func TestDesignAdvanceRefusesTheOtherMode(t *testing.T) {
	f, _ := newReviewFixture(t)
	f.withTurns()
	design := f.createThread("Queue", false)
	f.setDesign(design, "# Queue\n```mermaid\nflowchart LR\n  api --> worker\n```")
	f.mustCall("pipeline.advance", map[string]any{"threadId": design})

	_, err := f.call("pipeline.advance", map[string]any{"threadId": design, "mode": "implement"})
	if err == nil || !strings.Contains(err.Error(), "plan") {
		t.Fatalf("implement after a plan: err = %v, want a refusal naming the plan", err)
	}
}
