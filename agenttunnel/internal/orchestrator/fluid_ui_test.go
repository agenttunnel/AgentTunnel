package orchestrator

import (
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// TestFluidUIReachesSubagentsOnlyWhenOn runs the same subagent with the setting
// off, then on: only the second prompt documents ```fluid blocks, and it tells
// the subagent its blocks go through the lead.
func TestFluidUIReachesSubagentsOnlyWhenOn(t *testing.T) {
	var mu sync.Mutex
	var prompts []string
	r, _, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		mu.Lock()
		prompts = append(prompts, spec.Prompt)
		mu.Unlock()
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"ok"}\n'`}, PromptVia: "stdin"}, nil
	})
	run := func(id contracts.AgentID) {
		tasks := []contracts.DispatchTask{{AgentID: id, Name: string(id), Role: contracts.RoleExecutor, Task: "x"}}
		if err := r.Dispatch(ctx, "t1", tasks); err != nil {
			t.Fatal(err)
		}
		if err := r.Run(ctx, "t1", tasks); err != nil {
			t.Fatal(err)
		}
	}

	run("agent-off")
	r.settings.SetFluidUI(true)
	run("agent-on")

	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d, want 2", len(prompts))
	}
	if strings.Contains(prompts[0], "## Fluid UI") {
		t.Fatalf("fluid UI is off but the prompt documents it:\n%s", prompts[0])
	}
	if !strings.Contains(prompts[1], fluidUIHelp+fluidUISubagent) {
		t.Fatalf("fluid UI is on but the subagent prompt misses it:\n%s", prompts[1])
	}
}

// TestFluidUIReachesSoloAgent covers the solo shape: no team, so no hand-off line.
func TestFluidUIReachesSoloAgent(t *testing.T) {
	var mu sync.Mutex
	var prompt string
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		if strings.Contains(spec.Prompt, soloHeader) {
			mu.Lock()
			prompt = spec.Prompt
			mu.Unlock()
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"ok"}\n'`}, PromptVia: "stdin"}, nil
	})
	r.settings.SetFluidUI(true)
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "solo-model"})
	beginTurn(t, eng, ctx, "turn", "chart the results")
	if err := New(r).RunTurn(ctx, "t1", "chart the results"); err != nil {
		t.Fatalf("run turn: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(prompt, "## Fluid UI\n"+fluidUIHelp) {
		t.Fatalf("solo prompt misses fluid UI:\n%s", prompt)
	}
	if strings.Contains(prompt, fluidUISubagent) || strings.Contains(prompt, fluidUILead) {
		t.Fatalf("solo prompt carries a team hand-off line:\n%s", prompt)
	}
}

// TestFluidUIInLeadStaticHalf keeps the section in the cacheable half and out
// of the prompt when the setting is off.
func TestFluidUIInLeadStaticHalf(t *testing.T) {
	on := SplitOrchestratorPrompt(OrchestratorPrompt{FluidUI: true, UserMessage: "go"})
	if !strings.Contains(on.Static, fluidUIHelp+fluidUILead) {
		t.Fatalf("lead static half misses fluid UI:\n%s", on.Static)
	}
	off := SplitOrchestratorPrompt(OrchestratorPrompt{UserMessage: "go"})
	if strings.Contains(off.String(), "## Fluid UI") {
		t.Fatalf("fluid UI is off but the lead prompt documents it:\n%s", off.String())
	}
}
