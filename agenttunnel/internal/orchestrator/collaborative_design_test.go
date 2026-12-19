package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// useAutopilotPanel puts Autopilot on a three-model panel, the way the
// autopilot tests do, so an election can seat three distinct designers.
func useAutopilotPanel(r *Runner, mode contracts.AutopilotMode, endpoint string) {
	r.settings.SetAutopilot(contracts.AutopilotConfig{Mode: mode, Endpoint: endpoint, Models: []contracts.AutopilotModel{
		{Harness: contracts.HarnessOpenCode, Model: "small"},
		{Harness: contracts.HarnessOpenCode, Model: "big"},
		{Harness: contracts.HarnessOpenCode, Model: "mid"},
	}})
}

// setDesignPanel turns thread t1 into a design thread asking for n designers.
func setDesignPanel(t *testing.T, eng interface {
	Dispatch(context.Context, contracts.Command) error
}, ctx context.Context, rt contracts.LeadRuntime, n int) {
	t.Helper()
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "design-panel-set", Type: contracts.CmdDesignRuntimeSet, ThreadID: "t1",
		DesignRuntime: &contracts.DesignRuntimeSet{Runtime: rt, Designers: n},
	}); err != nil {
		t.Fatal(err)
	}
}

// seatOf names the designer an agent id belongs to; a seat's reply text must
// not contain a '$', so it names the seat by its number.
func seatOf(id contracts.AgentID) int {
	s := string(id)
	if strings.Contains(s, "designer-2") {
		return 2
	}
	if strings.Contains(s, "designer-3") {
		return 3
	}
	return 1
}

func roundOf(id contracts.AgentID) int {
	s := string(id)
	switch {
	case strings.HasSuffix(s, "-r1"):
		return 1
	case strings.HasSuffix(s, "-r2"):
		return 2
	case strings.HasSuffix(s, "-r3"):
		return 3
	}
	return 0
}

// electionAnswers elects the three panel models in order.
var electionAnswers = map[string]string{
	"designer_1": "opencode/small",
	"designer_2": "opencode/big",
	"designer_3": "opencode/mid",
}

// A collaborative turn seats three elected designers: each proposes
// independently, they debate by name, and the facilitator's synthesis is the
// thread's design. Round 2 converges — every fresh reply says yes — so no
// round 3 runs.
func TestCollaborativeDesignTurnConverges(t *testing.T) {
	var round2Prompt string
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-facilitator" {
			if !strings.Contains(spec.Prompt, "## Where the designers differed") || !strings.Contains(spec.Prompt, "revised 1") {
				t.Errorf("facilitator prompt lacks the debate:\n%s", spec.Prompt)
			}
			return "agreed design", true
		}
		seat, round := seatOf(spec.AgentID), roundOf(spec.AgentID)
		if round == 1 {
			return "proposal-" + string(rune('0'+seat)), true
		}
		if seat == 2 && round == 2 {
			round2Prompt = spec.Prompt
		}
		return "revised " + string(rune('0'+seat)) + "\n\nCONSENSUS: yes", true
	})
	useAutopilotPanel(r, contracts.AutopilotOn, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if len(notes) != 1 || !strings.Contains(notes[0], "Autopilot elected 3 designers") {
		t.Fatalf("notes = %q", notes)
	}
	if state.Shared["design"] != "agreed design" {
		t.Fatalf("shared design = %q, want the facilitator's synthesis", state.Shared["design"])
	}
	for _, key := range []string{"design_proposals_round_1", "design_proposals_round_2"} {
		if _, ok := state.Shared[key]; !ok {
			t.Fatalf("shared context missing %q (have %v)", key, keysOf(state.Shared))
		}
	}
	if _, ok := state.Shared["design_proposals_round_3"]; ok {
		t.Fatal("round 3 ran after the panel converged in round 2")
	}
	if !strings.Contains(state.Shared["design_proposals_round_1"], "designer-2 (opencode big)") {
		t.Fatalf("round 1 snapshot lacks the named seats: %q", state.Shared["design_proposals_round_1"])
	}
	if got := messagesBy(state, "design"); len(got) != 1 || got[0] != "agreed design" {
		t.Fatalf("design messages = %q", got)
	}
	// Peer debate: a round-2 prompt carries every peer by name.
	for _, want := range []string{"designer-1 (opencode small)", "designer-3 (opencode mid)", "— you", "CONSENSUS: yes"} {
		if !strings.Contains(round2Prompt, want) {
			t.Fatalf("round 2 prompt lacks %q:\n%s", want, round2Prompt)
		}
	}
	seats := 0
	for id, a := range state.Agents {
		if a.Role != contracts.RoleDesigner {
			continue
		}
		seats++
		if a.ParentAgentID != "agent-orchestrator" || a.Status != contracts.AgentSucceeded {
			t.Fatalf("seat %s = %+v", id, a)
		}
	}
	if seats != 6 {
		t.Fatalf("designer seats ran = %d, want 3 seats x 2 rounds", seats)
	}
	if a := state.Agents["agent-designer-1-r1"]; a.Model != "small" {
		t.Fatalf("designer-1 ran on %q, want elected small", a.Model)
	}
	if a := state.Agents["agent-design-facilitator"]; a.Role != contracts.RoleFacilitator || a.Model != "small" || a.Status != contracts.AgentSucceeded {
		t.Fatalf("facilitator = %+v", a)
	}
}

// When nobody signs the consensus, the debate runs all three rounds and the
// facilitator still synthesizes.
func TestCollaborativeDesignTurnRunsOutOfRounds(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-facilitator" {
			return "agreed design", true
		}
		if roundOf(spec.AgentID) == 1 {
			return "proposal", true
		}
		return "still mine\n\nCONSENSUS: no", true
	})
	useAutopilotPanel(r, contracts.AutopilotOn, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if _, ok := state.Shared["design_proposals_round_3"]; !ok {
		t.Fatalf("round 3 should have run (have %v)", keysOf(state.Shared))
	}
	if state.Shared["design"] != "agreed design" {
		t.Fatalf("shared design = %q", state.Shared["design"])
	}
}

// A designer that fails a discussion round keeps its earlier proposal,
// marked stale; the turn still succeeds and the loss is named in the
// transcript, never in the stored design.
func TestCollaborativeDesignTurnStaleSeat(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-facilitator" {
			return "agreed design", true
		}
		seat, round := seatOf(spec.AgentID), roundOf(spec.AgentID)
		if round == 1 {
			return "proposal-" + string(rune('0'+seat)), true
		}
		if seat == 3 {
			return "", false
		}
		return "revised " + string(rune('0'+seat)) + "\n\nCONSENSUS: yes", true
	})
	useAutopilotPanel(r, contracts.AutopilotOn, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	r2 := state.Shared["design_proposals_round_2"]
	if !strings.Contains(r2, "(stale: from round 1; this designer failed in round 2)") {
		t.Fatalf("round 2 snapshot lacks the stale marker:\n%s", r2)
	}
	if state.Shared["design"] != "agreed design" {
		t.Fatalf("shared design = %q, want the pure synthesis", state.Shared["design"])
	}
	msgs := messagesBy(state, "design")
	if len(msgs) != 1 || !strings.Contains(msgs[0], "agreed design") {
		t.Fatalf("design messages = %q", msgs)
	}
}

// Two fresh yeses and one fresh no is dissent: the debate must not stop at
// round 2. Round 3 unanimous yes converges.
func TestCollaborativeDesignTurnMixedVoteDoesNotConverge(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-facilitator" {
			return "agreed design", true
		}
		seat, round := seatOf(spec.AgentID), roundOf(spec.AgentID)
		switch {
		case round == 1:
			return "proposal-" + string(rune('0'+seat)), true
		case round == 2 && seat == 3:
			return "still no\n\nCONSENSUS: no", true
		case round == 2:
			return "close\n\nCONSENSUS: yes", true
		}
		return "settled\n\nCONSENSUS: yes", true
	})
	useAutopilotPanel(r, contracts.AutopilotOn, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if _, ok := state.Shared["design_proposals_round_3"]; !ok {
		t.Fatalf("a fresh no in round 2 must keep the debate going (have %v)", keysOf(state.Shared))
	}
	if state.Shared["design"] != "agreed design" {
		t.Fatalf("shared design = %q", state.Shared["design"])
	}
}

// A discussion reply that is only the marker line must not wipe the seat's
// proposal: the turn still succeeds and the facilitator synthesizes.
func TestCollaborativeDesignTurnBareMarkerKeepsProposals(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-facilitator" {
			return "agreed design", true
		}
		if roundOf(spec.AgentID) == 1 {
			return "real proposal", true
		}
		return "CONSENSUS: yes", true
	})
	useAutopilotPanel(r, contracts.AutopilotOn, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if state.Shared["design"] != "agreed design" {
		t.Fatalf("shared design = %q", state.Shared["design"])
	}
	if !strings.Contains(state.Shared["design_proposals_round_2"], "real proposal") {
		t.Fatalf("round 2 lost the round-1 proposals:\n%s", state.Shared["design_proposals_round_2"])
	}
}

// A seat that fails round 1 and recovers is not lost: the transcript note,
// if any, does not name it.
func TestCollaborativeDesignTurnRecoveredSeatIsNotLost(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-facilitator" {
			return "agreed design", true
		}
		seat, round := seatOf(spec.AgentID), roundOf(spec.AgentID)
		if seat == 2 && round == 1 {
			return "", false
		}
		if round == 1 {
			return "proposal-" + string(rune('0'+seat)), true
		}
		return "revised\n\nCONSENSUS: yes", true
	})
	useAutopilotPanel(r, contracts.AutopilotOn, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if state.Shared["design"] != "agreed design" {
		t.Fatalf("shared design = %q", state.Shared["design"])
	}
	msgs := messagesBy(state, "design")
	if len(msgs) != 1 || strings.Contains(msgs[0], "lost: designer-2") {
		t.Fatalf("design messages = %q, a recovered seat must not be named lost", msgs)
	}
}

// If every designer fails round 1 the turn fails: no design is stored or
// posted.
func TestCollaborativeDesignTurnAllFailRound1(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		return "", false
	})
	useAutopilotPanel(r, contracts.AutopilotOn, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err == nil {
		t.Fatal("a turn whose designers all failed must fail")
	}
	state, _ := eng.State(ctx, "t1")
	if _, ok := state.Shared["design"]; ok {
		t.Fatal("a failed turn stored a design")
	}
	if got := messagesBy(state, "design"); len(got) != 0 {
		t.Fatalf("a failed turn posted a design: %q", got)
	}
}

// Autopilot off: asking for three designers still draws with the thread's
// own designer alone, and says nothing.
func TestCollaborativeDesignTurnAutopilotOffIsSingular(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-1" {
			return "solo design", true
		}
		return "not the designer", true
	})
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if len(notes) != 0 {
		t.Fatalf("autopilot spoke while off: %q", notes)
	}
	if a := state.Agents["agent-design-1"]; a.Model != "design-model" || a.Status != contracts.AgentSucceeded {
		t.Fatalf("singular designer = %+v", a)
	}
	if _, ok := state.Agents["agent-designer-1-r1"]; ok {
		t.Fatal("a collaborative seat ran with Autopilot off")
	}
	if state.Shared["design"] != "solo design" {
		t.Fatalf("shared design = %q", state.Shared["design"])
	}
}

// Shadow records what it would elect and changes nothing: the thread's own
// designer draws alone.
func TestCollaborativeDesignTurnShadow(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-1" {
			return "solo design", true
		}
		return "not the designer", true
	})
	useAutopilotPanel(r, contracts.AutopilotShadow, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 3)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if len(notes) != 1 || !strings.Contains(notes[0], "would elect 3 designers") || !strings.Contains(notes[0], "Nothing changed.") {
		t.Fatalf("notes = %q", notes)
	}
	if _, ok := state.Agents["agent-designer-1-r1"]; ok {
		t.Fatal("shadow seated a panel")
	}
	if state.Shared["design"] != "solo design" {
		t.Fatalf("shared design = %q", state.Shared["design"])
	}
}

// Asking for one designer never elects, even with Autopilot on.
func TestCollaborativeDesignTurnCountOneNeverElects(t *testing.T) {
	r, eng, ctx := planHarness(t, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-design-1" {
			return "solo design", true
		}
		return "not the designer", true
	})
	useAutopilotPanel(r, contracts.AutopilotOn, decisionServer(t, electionAnswers))
	setDesignPanel(t, eng, ctx, opencode("design-model"), 1)
	beginTurn(t, eng, ctx, "turn", "design a queue")

	if err := New(r).RunTurn(ctx, "t1", "design a queue"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if len(notes) != 0 {
		t.Fatalf("autopilot elected for a one-designer thread: %q", notes)
	}
	if a := state.Agents["agent-design-1"]; a.Model != "design-model" || a.Status != contracts.AgentSucceeded {
		t.Fatalf("singular designer = %+v", a)
	}
}
