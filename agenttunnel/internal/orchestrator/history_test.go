package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// TestSwitchingHarnessCarriesTheTurns drives solo turns across two harnesses
// and checks which session each run continues: its own while that holds the
// whole thread, otherwise one written from the thread's turns.
func TestSwitchingHarnessCarriesTheTurns(t *testing.T) {
	r, eng, ctx := newHarness(t, "true")
	var tick atomic.Int64
	clock := func() time.Time { return time.Unix(tick.Add(1), 0).UTC() }
	eng.SetClock(clock)
	r.clock = clock

	var mu sync.Mutex
	var spec providers.SessionSpec
	var written []providers.Turn
	writes, rejectResume := 0, false
	driver := func(h contracts.Harness, script string) providers.Driver {
		invoke := func(s providers.SessionSpec) (providers.CommandSpec, error) {
			out := script
			if !strings.Contains(s.SystemPrompt+s.Prompt, soloHeader) && !s.Resume {
				out = "true" // a title run
			} else {
				mu.Lock()
				spec = s
				if s.Resume && rejectResume {
					out = "echo 'no such session' >&2; exit 1"
				}
				mu.Unlock()
			}
			return providers.CommandSpec{Binary: "sh", Args: []string{"-c", out}, PromptVia: "stdin"}, nil
		}
		return providers.NewGenericDriver(h, "sh", invoke, providers.JSONLineTranslator{}).
			WithSessions(func(_ context.Context, _ string, turns []providers.Turn) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				writes++
				written = turns
				return fmt.Sprintf("written-%d", writes), nil
			})
	}
	r.registry = providers.NewRegistry(
		driver(contracts.HarnessClaude, `
printf '{"type":"system","subtype":"init","session_id":"claude-own"}\n'
printf '{"type":"assistant","message":{"content":[{"type":"text","text":"Running the tests."},{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"go test"}}]}}\n'
printf '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"c1","content":"FAIL: TestParse","is_error":true}]}}\n'
printf '{"type":"assistant","message":{"content":[{"type":"text","text":"It fails."}]}}\n'`),
		driver(contracts.HarnessPi, `
printf '{"type":"session","id":"pi-own"}\n'
printf '{"type":"text","text":"Fixed."}\n'`),
	)

	turn := 0
	run := func(h contracts.Harness, message string) providers.SessionSpec {
		t.Helper()
		turn++
		if err := eng.Dispatch(ctx, contracts.Command{
			ID: fmt.Sprintf("runtime-%d", turn), Type: contracts.CmdSoloRuntimeSet, ThreadID: "t1",
			SoloRuntime: &contracts.SoloRuntimeSet{Runtime: contracts.LeadRuntime{Harness: h}},
		}); err != nil {
			t.Fatal(err)
		}
		beginTurn(t, eng, ctx, fmt.Sprintf("turn-%d", turn), message)
		if err := New(r).RunTurn(ctx, "t1", message); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return spec
	}

	first := run(contracts.HarnessClaude, "run the tests")
	if first.Resume || first.Prompt != "run the tests" || !strings.Contains(first.SystemPrompt, soloHeader) {
		t.Errorf("first turn: resume=%v prompt=%q", first.Resume, first.Prompt)
	}

	// Autopilot's late note about the run leaves the session current.
	seedMessage(t, eng, ctx, "note-1", contracts.AuthorAutopilot, "Autopilot recommends a review")
	second := run(contracts.HarnessClaude, "why?")
	if second.SessionID != "claude-own" || second.Prompt != "why?" || writes != 0 {
		t.Errorf("same harness: session=%q prompt=%q writes=%d, want its own session", second.SessionID, second.Prompt, writes)
	}

	third := run(contracts.HarnessPi, "fix it")
	if third.SessionID != "written-1" || !third.Resume {
		t.Fatalf("switch: session=%q resume=%v, want the written one", third.SessionID, third.Resume)
	}
	if !strings.HasSuffix(third.Prompt, "## Request\nfix it") || strings.Contains(third.Prompt, "Conversation so far") {
		t.Errorf("switch prompt should add only the instructions:\n%s", third.Prompt)
	}
	if len(written) != 2 || written[0].Prompt != "run the tests" || written[1].Prompt != "why?" {
		t.Fatalf("written turns = %+v", written)
	}
	steps := written[0].Steps
	if len(steps) != 2 || steps[0].Text != "Running the tests." || steps[1].Text != "It fails." || len(steps[0].Calls) != 1 {
		t.Fatalf("written steps = %+v", steps)
	}
	if call := steps[0].Calls[0]; call.Command != "go test" || !strings.Contains(call.Output, "FAIL: TestParse") || !call.Failed {
		t.Errorf("written call = %+v", call)
	}

	fourth := run(contracts.HarnessClaude, "thanks")
	if fourth.SessionID != "written-2" || len(written) != 3 || written[2].Prompt != "fix it" {
		t.Errorf("switch back: session=%q turns=%d, want all three rewritten", fourth.SessionID, len(written))
	}

	// A harness that rejects the session still gets the conversation.
	mu.Lock()
	rejectResume = true
	mu.Unlock()
	fifth := run(contracts.HarnessClaude, "and now?")
	if fifth.Resume || !strings.Contains(fifth.Prompt, "- user: fix it") {
		t.Errorf("rejected resume: resume=%v prompt=%q, want the history as text", fifth.Resume, fifth.Prompt)
	}
}

// TestAutopilotMoveCarriesTheCutOffTurn has Autopilot move a rate-limited run
// to another harness, which must get that turn's partial work as well.
func TestAutopilotMoveCarriesTheCutOffTurn(t *testing.T) {
	r, eng, ctx := newHarness(t, "true")
	var mu sync.Mutex
	var written []providers.Turn
	var retried providers.SessionSpec
	driver := func(h contracts.Harness, model, script string) providers.Driver {
		invoke := func(s providers.SessionSpec) (providers.CommandSpec, error) {
			mu.Lock()
			defer mu.Unlock()
			if s.Resume {
				retried = s
			}
			return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
		}
		return providers.NewGenericDriver(h, "sh", invoke, providers.JSONLineTranslator{}).
			WithSessions(func(_ context.Context, _ string, turns []providers.Turn) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				written = turns
				return "written", nil
			})
	}
	r.registry = providers.NewRegistry(
		driver(contracts.HarnessClaude, "big", `
printf '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"make build"}}]}}\n'
printf '{"type":"error","text":"You have hit your usage limit"}\n'
exit 1`),
		driver(contracts.HarnessPi, "small", `printf '{"type":"text","text":"done"}\n'`),
	)
	r.settings.SetAutopilot(contracts.AutopilotConfig{
		Mode:     contracts.AutopilotOn,
		Endpoint: decisionServer(t, map[string]string{"flow": "solo", "model": "claude/big", "action": "switch"}),
		Models: []contracts.AutopilotModel{
			{Harness: contracts.HarnessClaude, Model: "big"},
			{Harness: contracts.HarnessPi, Model: "small"},
		},
	})
	beginTurn(t, eng, ctx, "turn", "build it")
	if err := New(r).RunTurn(ctx, "t1", "build it"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(written) != 1 || written[0].Prompt != "build it" || len(written[0].Steps) != 1 || written[0].Steps[0].Calls[0].Command != "make build" {
		t.Fatalf("written turns = %+v, want the cut-off turn with its call", written)
	}
	if retried.Harness != contracts.HarnessPi || retried.SessionID != "written" || !strings.Contains(retried.Prompt, "## Retry") {
		t.Errorf("retry = %s session %q prompt %q", retried.Harness, retried.SessionID, retried.Prompt)
	}
}

// TestHarnessSwitchForkResumesTheCopiedTurns runs a turn on one harness, forks
// the thread onto another the way thread.switchHarness does, and checks that
// the fork's first turn resumes a session written from the copied turns, tool
// calls included.
func TestHarnessSwitchForkResumesTheCopiedTurns(t *testing.T) {
	r, eng, ctx := newHarness(t, "true")
	var tick atomic.Int64
	clock := func() time.Time { return time.Unix(tick.Add(1), 0).UTC() }
	eng.SetClock(clock)
	r.clock = clock

	var mu sync.Mutex
	var spec providers.SessionSpec
	var written []providers.Turn
	driver := func(h contracts.Harness, script string) providers.Driver {
		invoke := func(s providers.SessionSpec) (providers.CommandSpec, error) {
			out := script
			if !strings.Contains(s.SystemPrompt+s.Prompt, soloHeader) && !s.Resume {
				out = "true" // a title run
			} else {
				mu.Lock()
				spec = s
				mu.Unlock()
			}
			return providers.CommandSpec{Binary: "sh", Args: []string{"-c", out}, PromptVia: "stdin"}, nil
		}
		return providers.NewGenericDriver(h, "sh", invoke, providers.JSONLineTranslator{}).
			WithSessions(func(_ context.Context, _ string, turns []providers.Turn) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				written = turns
				return "written", nil
			})
	}
	r.registry = providers.NewRegistry(
		driver(contracts.HarnessClaude, `
printf '{"type":"system","subtype":"init","session_id":"claude-own"}\n'
printf '{"type":"assistant","message":{"content":[{"type":"text","text":"Running the tests."},{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"go test"}}]}}\n'
printf '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"c1","content":"ok"}]}}\n'
printf '{"type":"assistant","message":{"content":[{"type":"text","text":"They pass."}]}}\n'`),
		driver(contracts.HarnessPi, `
printf '{"type":"session","id":"pi-own"}\n'
printf '{"type":"text","text":"Done."}\n'`),
	)

	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "runtime", Type: contracts.CmdSoloRuntimeSet, ThreadID: "t1",
		SoloRuntime: &contracts.SoloRuntimeSet{Runtime: contracts.LeadRuntime{Harness: contracts.HarnessClaude}},
	}); err != nil {
		t.Fatal(err)
	}
	beginTurn(t, eng, ctx, "turn-1", "run the tests")
	if err := New(r).RunTurn(ctx, "t1", "run the tests"); err != nil {
		t.Fatal(err)
	}

	src, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	var transcript []contracts.MessageSent
	for _, m := range src.Messages {
		transcript = append(transcript, contracts.MessageSent{MessageID: m.ID, Author: m.Author, Text: m.Text, At: m.At})
	}
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "fork", Type: contracts.CmdThreadFork, ThreadID: "t2", Transcript: transcript,
		SoloRuntime: &contracts.SoloRuntimeSet{Runtime: contracts.LeadRuntime{Harness: contracts.HarnessPi}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.logs.Copy("t1", "t2"); err != nil {
		t.Fatal(err)
	}
	if err := eng.Dispatch(ctx, contracts.Command{ID: "turn-2", Type: contracts.CmdTurnStart, ThreadID: "t2", Text: "now ship it"}); err != nil {
		t.Fatal(err)
	}
	if err := New(r).RunTurn(ctx, "t2", "now ship it"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if spec.Harness != contracts.HarnessPi || spec.SessionID != "written" || !spec.Resume {
		t.Fatalf("fork turn: harness=%q session=%q resume=%v, want pi resuming the written session", spec.Harness, spec.SessionID, spec.Resume)
	}
	if len(written) != 1 || written[0].Prompt != "run the tests" {
		t.Fatalf("written turns = %+v", written)
	}
	steps := written[0].Steps
	if len(steps) != 2 || len(steps[0].Calls) != 1 || steps[0].Calls[0].Command != "go test" || steps[1].Text != "They pass." {
		t.Fatalf("written steps = %+v, want the source's words and tool call", steps)
	}
}
