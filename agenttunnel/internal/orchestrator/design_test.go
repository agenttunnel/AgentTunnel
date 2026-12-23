package orchestrator

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/gitguard"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// setDesignRuntime turns thread t1 into a design thread on the given runtime,
// the way a client's thread.setDesign would.
func setDesignRuntime(t *testing.T, eng interface {
	Dispatch(context.Context, contracts.Command) error
}, ctx context.Context, rt contracts.LeadRuntime) {
	t.Helper()
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "design-set", Type: contracts.CmdDesignRuntimeSet, ThreadID: "t1",
		DesignRuntime: &contracts.DesignRuntimeSet{Runtime: rt},
	}); err != nil {
		t.Fatal(err)
	}
}

// A design turn runs one designer: the reply is the thread's current design and
// the turn's one message, authored design, and the designer is the anchor's
// only child.
func TestDesignTurnPromptsForADesignAndKeepsIt(t *testing.T) {
	var prompt string
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-1" {
			prompt = spec.Prompt
			return "# Queue\n\n### Parts\n```mermaid\nflowchart LR\n  api[\"API\"] --> q[\"Queue\"]\n```", true
		}
		return "not the designer", true
	})
	setDesignRuntime(t, eng, ctx, opencode("design-model"))
	beginTurn(t, eng, ctx, "turn", "a queue with one worker")

	if err := New(r).RunTurn(ctx, "t1", "a queue with one worker"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	for _, want := range []string{"You are the designer", "## Request\na queue with one worker", "```mermaid", "classDef added"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("designer prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "## Current design") {
		t.Fatal("a first design has nothing to revise")
	}

	state, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	want := "# Queue\n\n### Parts\n```mermaid\nflowchart LR\n  api[\"API\"] --> q[\"Queue\"]\n```"
	if got := messagesBy(state, "design"); len(got) != 1 || got[0] != want {
		t.Fatalf("design messages = %q", got)
	}
	if state.Shared["design"] != want {
		t.Fatalf("shared design = %q", state.Shared["design"])
	}
	if got := messagesBy(state, "plan"); len(got) != 0 {
		t.Fatalf("a design turn posted a plan: %q", got)
	}
	anchor := state.Agents["agent-orchestrator"]
	if anchor.Name != "design" || anchor.Status != contracts.AgentSucceeded {
		t.Fatalf("anchor = %+v", anchor)
	}
	designer := state.Agents["agent-design-1"]
	if designer.Role != contracts.RoleDesigner || designer.ParentAgentID != "agent-orchestrator" ||
		designer.Model != "design-model" || designer.Status != contracts.AgentSucceeded {
		t.Fatalf("designer = %+v", designer)
	}
}

// An empty reply fails the turn and posts nothing: an empty design is never a
// green result.
func TestDesignTurnFailsOnEmptyReply(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		return "  \n", true
	})
	setDesignRuntime(t, eng, ctx, opencode("a"))
	beginTurn(t, eng, ctx, "turn", "a queue")

	if err := New(r).RunTurn(ctx, "t1", "a queue"); err == nil {
		t.Fatal("an empty reply must fail the turn")
	}
	state, _ := eng.State(ctx, "t1")
	if state.Agents["agent-orchestrator"].Status != contracts.AgentFailed {
		t.Fatalf("anchor status = %s", state.Agents["agent-orchestrator"].Status)
	}
	if state.Agents["agent-design-1"].Status != contracts.AgentFailed {
		t.Fatalf("designer status = %s", state.Agents["agent-design-1"].Status)
	}
	if got := messagesBy(state, "design"); len(got) != 0 {
		t.Fatalf("a failed turn posted a design: %q", got)
	}
	if _, ok := state.Shared["design"]; ok {
		t.Fatal("a failed turn stored a design")
	}
}

// A revision turn hands the designer the current design, not only the old
// transcript, and replaces it.
func TestDesignTurnRevisesTheCurrentDesign(t *testing.T) {
	var second string
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID != "agent-design-1" {
			return "", false
		}
		if strings.Contains(spec.Prompt, "## Current design\nv1 design") {
			second = spec.Prompt
			return "v2 design", true
		}
		return "v1 design", true
	})
	setDesignRuntime(t, eng, ctx, opencode("a"))
	o := New(r)

	beginTurn(t, eng, ctx, "turn-1", "a queue")
	if err := o.RunTurn(ctx, "t1", "a queue"); err != nil {
		t.Fatal(err)
	}
	beginTurn(t, eng, ctx, "turn-2", "add a retry edge")
	if err := o.RunTurn(ctx, "t1", "add a retry edge"); err != nil {
		t.Fatal(err)
	}
	if second == "" {
		t.Fatal("the revision prompt did not carry the current design")
	}
	if !strings.Contains(second, "## Request\nadd a retry edge") || !strings.Contains(second, "change only what the request changes") {
		t.Fatalf("revision prompt:\n%s", second)
	}
	state, _ := eng.State(ctx, "t1")
	if state.Shared["design"] != "v2 design" {
		t.Fatalf("shared design = %q", state.Shared["design"])
	}
	if got := messagesBy(state, "design"); len(got) != 2 || got[1] != "v2 design" {
		t.Fatalf("design messages = %q", got)
	}
}

// The designer is confined to read-only git.
func TestDesignerRunsUnderTheGitGuard(t *testing.T) {
	var env []string
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		env = spec.Env
		return "a design", true
	})
	setDesignRuntime(t, eng, ctx, opencode("a"))
	beginTurn(t, eng, ctx, "turn", "a queue")
	if err := New(r).RunTurn(ctx, "t1", "a queue"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(env, "AT_GIT_POLICY=readonly") {
		t.Fatalf("designer env lacks AT_GIT_POLICY=readonly: %v", env)
	}
	for _, want := range gitguard.Env() {
		if !slices.Contains(env, want) {
			t.Fatalf("designer env lacks %q: %v", want, env)
		}
	}
}

// The designer writes a full design document, not a bare diagram set: the
// prompt must keep asking for the sections a reader needs to judge it, and for
// the web research that grounds the choice against existing solutions.
func TestDesignPromptAsksForAFullDesignDocument(t *testing.T) {
	prompt := buildDesignPrompt(designInput{Request: "add a cache"})
	for _, want := range []string{
		"complete design document",
		"Search the web for existing solutions",
		"**Existing solutions**",
		"**Alternatives considered**",
		"**Trade-offs and risks**",
		"**Evidence**",
		"Name each design pattern",
		"diagrams support the text and never replace it",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("design prompt is missing %q", want)
		}
	}
}
