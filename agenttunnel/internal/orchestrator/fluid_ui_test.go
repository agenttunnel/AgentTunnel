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
	final := SplitOrchestratorPrompt(OrchestratorPrompt{FluidUI: true, Final: true, UserMessage: "go"})
	if !strings.Contains(final.Static, fluidUIFinal) {
		t.Fatalf("closing report prompt misses the fluid block requirement:\n%s", final.Static)
	}
	off := SplitOrchestratorPrompt(OrchestratorPrompt{UserMessage: "go"})
	if strings.Contains(off.String(), "## Fluid UI") {
		t.Fatalf("fluid UI is off but the lead prompt documents it:\n%s", off.String())
	}
}

// A closing report that has no ```fluid block gets one when fluid UI is on:
// the lead is asked for it once and the block joins the report. With fluid UI
// off the report stands as the lead wrote it.
func TestFluidReportGetsBlockWhenOn(t *testing.T) {
	script := strings.ReplaceAll(`case "$1" in
  *"Reply with that block only"*) printf '{"type":"text","text":"@@fluid\\n<p>green</p>\\n@@"}\n' ;;
  *) printf '{"type":"text","text":"The build is green."}\n' ;;
esac`, "@@", "```")
	for _, on := range []bool{false, true} {
		r, eng, ctx := newPromptHarness(t, script)
		r.settings.SetFluidUI(on)
		if err := New(r).RunTurn(ctx, "t1", "report the build"); err != nil {
			t.Fatalf("run turn (fluid on=%v): %v", on, err)
		}
		state, _ := eng.State(ctx, "t1")
		report := orchestratorReport(state)
		if !on {
			if report != "The build is green." {
				t.Fatalf("fluid UI is off but the report changed: %q", report)
			}
			continue
		}
		if !strings.Contains(report, "The build is green.") || !hasFluidBlock(report) {
			t.Fatalf("fluid UI is on but the report has no fluid block: %q", report)
		}
	}
}

func TestHasFluidBlock(t *testing.T) {
	if !hasFluidBlock("intro\n```fluid\n<p>x</p>\n```") {
		t.Fatal("a ```fluid fence was not found")
	}
	for _, text := range []string{"```html\n<p>x</p>\n```", "```fluids\n", "plain prose"} {
		if hasFluidBlock(text) {
			t.Fatalf("hasFluidBlock(%q) = true, want false", text)
		}
	}
}
