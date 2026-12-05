package orchestrator

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/gitguard"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// planHarness answers each session from Go, so a test can read the prompt the
// planner was given: reply gets the spawn and returns the agent's text, or
// ok=false to make it fail. Title generation (the lead's own agent id) gets a
// fixed title.
func planHarness(t *testing.T, reply func(spec providers.SessionSpec) (text string, ok bool)) (*Runner, *domain.Engine, context.Context) {
	t.Helper()
	return newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		text, ok := "a title", true
		if spec.AgentID != "agent-orchestrator" {
			text, ok = reply(spec)
		}
		script := "exit 1"
		if ok {
			line, _ := json.Marshal(map[string]string{"type": "text", "text": text})
			script = "printf '%s\\n' '" + strings.ReplaceAll(string(line), "'", `'\''`) + "'"
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
	})
}

// setPlanRuntimes turns thread t1 into a plan thread on the given panel, the
// way a client's thread.setPlan would.
func setPlanRuntimes(t *testing.T, eng *domain.Engine, ctx context.Context, rts ...contracts.LeadRuntime) {
	t.Helper()
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "plan-set", Type: contracts.CmdPlanRuntimeSet, ThreadID: "t1",
		PlanRuntime: &contracts.PlanRuntimeSet{Runtimes: rts},
	}); err != nil {
		t.Fatal(err)
	}
}

func opencode(model string) contracts.LeadRuntime {
	return contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: model}
}

func messagesBy(st *domain.ThreadState, author string) []string {
	var out []string
	for _, m := range st.Messages {
		if m.Author == author {
			out = append(out, m.Text)
		}
	}
	return out
}

// A solo plan runs one planner: the anchor lead and its single child succeed,
// the plan is the turn's message and the thread's current plan, and nothing is
// merged.
func TestPlanTurnSoloRunsOnePlanner(t *testing.T) {
	r, eng, ctx := newHarness(t, `printf '{"type":"text","text":"# Plan: add a flag"}\n'`)
	setPlanRuntimes(t, eng, ctx, opencode("plan-model"))
	beginTurn(t, eng, ctx, "turn", "add a flag")

	if err := New(r).RunTurn(ctx, "t1", "add a flag"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got := messagesBy(state, "plan"); len(got) != 1 || got[0] != "# Plan: add a flag" {
		t.Fatalf("plan messages = %q", got)
	}
	if state.Shared["plan"] != "# Plan: add a flag" {
		t.Fatalf("shared plan = %q", state.Shared["plan"])
	}
	if len(state.AgentOrder) != 2 {
		t.Fatalf("agents = %v, want the anchor and one planner", state.AgentOrder)
	}
	anchor := state.Agents["agent-orchestrator"]
	if anchor.Name != "plan" || anchor.ParentAgentID != "" || anchor.Status != contracts.AgentSucceeded {
		t.Fatalf("anchor = %+v", anchor)
	}
	planner := state.Agents["agent-plan-1"]
	if planner.Role != contracts.RolePlanner || planner.ParentAgentID != "agent-orchestrator" ||
		planner.Model != "plan-model" || planner.Status != contracts.AgentSucceeded {
		t.Fatalf("planner = %+v", planner)
	}
	if tu := turnOf(t, state); tu.EndedAt.IsZero() || tu.Failed {
		t.Fatalf("turn rollup = %+v, want ended and not failed", tu)
	}
	if _, ok := state.Shared["plan_draft_planner-1"]; ok {
		t.Fatal("a solo plan has no separate draft to keep")
	}
}

// A multi-model plan drafts independently, each planner from its own angle,
// then the first planner merges the drafts it is shown.
func TestPlanTurnMultiDraftsThenMerges(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		has := func(sub string) bool { return strings.Contains(spec.Prompt, sub) }
		switch spec.AgentID {
		case "agent-plan-merge":
			if has("draft-from-1") && has("draft-from-2") && has("Where the planners differed") && !has("one of 2 planners") {
				return "merged both drafts", true
			}
			return "merge missed a draft", true
		case "agent-plan-1":
			if has("smallest change") && !has("draft-from-2") {
				return "draft-from-1", true
			}
		case "agent-plan-2":
			if has("what could go wrong") && !has("draft-from-1") {
				return "draft-from-2", true
			}
		}
		return "planner lost its angle: " + string(spec.AgentID), true
	})
	setPlanRuntimes(t, eng, ctx, opencode("lead"), opencode("second"))
	beginTurn(t, eng, ctx, "turn", "add a flag")

	if err := New(r).RunTurn(ctx, "t1", "add a flag"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got := messagesBy(state, "plan"); len(got) != 1 || got[0] != "merged both drafts" {
		t.Fatalf("plan messages = %q", got)
	}
	if state.Shared["plan"] != "merged both drafts" {
		t.Fatalf("shared plan = %q", state.Shared["plan"])
	}
	for name, want := range map[string]string{"plan_draft_planner-1": "draft-from-1", "plan_draft_planner-2": "draft-from-2"} {
		if state.Shared[name] != want {
			t.Fatalf("shared %s = %q, want %q", name, state.Shared[name], want)
		}
	}
	merge := state.Agents["agent-plan-merge"]
	if merge.Status != contracts.AgentSucceeded || merge.Model != "lead" || merge.ParentAgentID != "agent-orchestrator" {
		t.Fatalf("merge agent = %+v, want the lead planner's runtime", merge)
	}
	if state.Agents["agent-plan-2"].Model != "second" {
		t.Fatalf("planner 2 = %+v", state.Agents["agent-plan-2"])
	}
}

// A planner that fails costs only its own draft. The plan says so, so a
// multi-model plan never passes for more than it was.
func TestPlanTurnSurvivesAFailedPlanner(t *testing.T) {
	r, eng, ctx := newHarness(t, `case "$AT_AGENT_ID" in
  agent-plan-2) printf '{"type":"error","text":"quota exceeded"}\n'; exit 1 ;;
  agent-plan-merge) printf '{"type":"text","text":"merge must not run for one draft"}\n' ;;
  *) printf '{"type":"text","text":"the only draft"}\n' ;;
esac`)
	setPlanRuntimes(t, eng, ctx, opencode("a"), opencode("b"))
	beginTurn(t, eng, ctx, "turn", "add a flag")

	if err := New(r).RunTurn(ctx, "t1", "add a flag"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	got := messagesBy(state, "plan")
	if len(got) != 1 || !strings.HasPrefix(got[0], "the only draft") || !strings.Contains(got[0], "1 of 2 planners returned a draft") ||
		!strings.Contains(got[0], "planner-2") {
		t.Fatalf("plan messages = %q", got)
	}
	// The stored plan is the draft alone, without the note.
	if state.Shared["plan"] != "the only draft" {
		t.Fatalf("shared plan = %q", state.Shared["plan"])
	}
	if state.Agents["agent-plan-2"].Status != contracts.AgentFailed {
		t.Fatalf("planner 2 status = %s", state.Agents["agent-plan-2"].Status)
	}
	if _, ran := state.Agents["agent-plan-merge"]; ran {
		t.Fatal("a single surviving draft has nothing to merge")
	}
}

// With no draft at all the turn fails and the anchor says why.
func TestPlanTurnFailsWhenNoPlannerAnswers(t *testing.T) {
	r, eng, ctx := newHarness(t, `printf '{"type":"error","text":"no auth"}\n'; exit 1`)
	setPlanRuntimes(t, eng, ctx, opencode("a"))
	beginTurn(t, eng, ctx, "turn", "add a flag")

	err := New(r).RunTurn(ctx, "t1", "add a flag")
	if err == nil || !strings.Contains(err.Error(), "no planner returned a plan") {
		t.Fatalf("err = %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if state.Agents["agent-orchestrator"].Status != contracts.AgentFailed {
		t.Fatalf("anchor status = %s", state.Agents["agent-orchestrator"].Status)
	}
	if got := messagesBy(state, "plan"); len(got) != 0 {
		t.Fatalf("a failed turn posted a plan: %q", got)
	}
}

// A follow-up turn revises the plan it was given: the planner reads the
// current plan and the new request, not the old transcript's copy of it.
func TestPlanTurnRevisesTheCurrentPlan(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		p := spec.Prompt
		if i := strings.Index(p, "## Current plan (revision 1)\nv1 plan"); i >= 0 &&
			strings.Contains(p, "## Request\nuse sqlite") &&
			!strings.Contains(p, "- plan:") {
			return "v2 plan", true
		}
		return "v1 plan", true
	})
	setPlanRuntimes(t, eng, ctx, opencode("a"))
	o := New(r)

	beginTurn(t, eng, ctx, "turn-1", "add storage")
	if err := o.RunTurn(ctx, "t1", "add storage"); err != nil {
		t.Fatal(err)
	}
	beginTurn(t, eng, ctx, "turn-2", "use sqlite")
	if err := o.RunTurn(ctx, "t1", "use sqlite"); err != nil {
		t.Fatal(err)
	}
	state, _ := eng.State(ctx, "t1")
	if got := messagesBy(state, "plan"); len(got) != 2 || got[0] != "v1 plan" || got[1] != "v2 plan" {
		t.Fatalf("plan messages = %q, want v1 then a revision", got)
	}
	if state.Shared["plan"] != "v2 plan" {
		t.Fatalf("shared plan = %q", state.Shared["plan"])
	}
}

// Planners are confined to read-only git; the solo lead keeps full git.
func TestPlannersRunUnderTheGitGuard(t *testing.T) {
	var env []string
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		env = spec.Env
		return "a plan", true
	})
	setPlanRuntimes(t, eng, ctx, opencode("a"))
	beginTurn(t, eng, ctx, "turn", "add a flag")
	if err := New(r).RunTurn(ctx, "t1", "add a flag"); err != nil {
		t.Fatal(err)
	}
	for _, want := range gitguard.Env() {
		if !slices.Contains(env, want) {
			t.Fatalf("planner env lacks %q: %v", want, env)
		}
	}
}

func TestPlanPromptsFrameThePlan(t *testing.T) {
	in := planInput{Request: "add storage", Panel: 2}
	draft := buildPlanDraftPrompt(in, planLenses[0])
	for _, want := range []string{"Do not edit files", "## Request\nadd storage", "## Open questions", "## Architecture", "```mermaid", "sequenceDiagram", "one of 2 planners", planLenses[0]} {
		if !strings.Contains(draft, want) {
			t.Fatalf("draft prompt lacks %q:\n%s", want, draft)
		}
	}
	if strings.Contains(draft, "Changes since last revision") {
		t.Fatal("a first draft has nothing to diff against")
	}
	solo := buildPlanDraftPrompt(planInput{Request: "x", Panel: 1}, "")
	if strings.Contains(solo, "planners drafting independently") {
		t.Fatal("a solo plan has no panel to mention")
	}

	in.Current, in.Revision = "the old plan", 2
	revised := buildPlanDraftPrompt(in, "")
	for _, want := range []string{"## Current plan (revision 1)\nthe old plan", "Changes since last revision", "edited a diagram by hand"} {
		if !strings.Contains(revised, want) {
			t.Fatalf("revision prompt lacks %q:\n%s", want, revised)
		}
	}

	merge := buildPlanMergePrompt(in, []planDraft{{Name: "planner-1", Runtime: "claude opus", Text: "A"}, {Name: "planner-2", Runtime: "codex", Text: "B"}})
	for _, want := range []string{"lead planner", "### planner-1 (claude opus)\nA", "### planner-2 (codex)\nB", "Where the planners differed", "independent agreement"} {
		if !strings.Contains(merge, want) {
			t.Fatalf("merge prompt lacks %q:\n%s", want, merge)
		}
	}
}

// A later build reads the whole plan back from the history, not the usual clip.
func TestHistoryKeepsPostedPlansWhole(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("step ", 1000))
	h := renderHistory([]domain.Message{
		{Author: "user", Text: strings.Repeat("u", 3000)},
		{Author: "plan", Text: long},
	})
	if !strings.Contains(h, long) {
		t.Fatal("a plan in history was clipped")
	}
	if strings.Contains(h, strings.Repeat("u", 3000)) {
		t.Fatal("other messages should still clip")
	}
}
