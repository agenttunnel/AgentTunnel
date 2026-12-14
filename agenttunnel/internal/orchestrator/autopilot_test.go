package orchestrator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// decisionServer is a System One server that gives each question the answer
// listed for its name.
func decisionServer(t *testing.T, answers map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Questions map[string]json.RawMessage `json:"questions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out := map[string]any{}
		for name := range req.Questions {
			out[name] = map[string]any{"choice": answers[name], "confidence": 0.9}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": out})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func useAutopilot(r *Runner, mode contracts.AutopilotMode, endpoint string) {
	r.settings.SetAutopilot(contracts.AutopilotConfig{Mode: mode, Endpoint: endpoint, Models: []contracts.AutopilotModel{
		{Harness: contracts.HarnessOpenCode, Model: "small"},
		{Harness: contracts.HarnessOpenCode, Model: "big"},
	}})
}

func autopilotNotes(t *testing.T, eng *domain.Engine, ctx context.Context) (state *domain.ThreadState, notes []string) {
	t.Helper()
	state, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range state.Messages {
		if m.Author == contracts.AuthorAutopilot {
			notes = append(notes, m.Text)
		}
	}
	return state, notes
}

// modelHarness fails with a usage limit on the "big" model and answers on any
// other.
func modelHarness(t *testing.T) (*Runner, *domain.Engine, context.Context) {
	t.Helper()
	return newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		script := `printf '{"type":"text","text":"done"}\n'`
		if spec.Model == "big" {
			script = `printf '{"type":"error","text":"You have hit your usage limit"}\n'; exit 1`
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
	})
}

func TestAutopilotRoutesTheFirstTurn(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/small"}))
	beginTurn(t, eng, ctx, "turn", "fix the typo")
	if err := New(r).RunTurn(ctx, "t1", "fix the typo"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "small" || state.Agents["agent-orchestrator"].Model != "small" {
		t.Fatalf("solo runtime = %+v", state.SoloRuntime)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "solo") || !strings.Contains(notes[0], "opencode/small") {
		t.Fatalf("notes = %q", notes)
	}

	// The user changes the model: from here on it is theirs.
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "mine"})
	beginTurn(t, eng, ctx, "turn2", "and again")
	if err := New(r).RunTurn(ctx, "t1", "and again"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	state, notes = autopilotNotes(t, eng, ctx)
	if state.SoloRuntime.Model != "mine" || len(notes) != 1 {
		t.Fatalf("user's choice was overridden: %+v %q", state.SoloRuntime, notes)
	}
}

func TestAutopilotOptedOutThreadKeepsItsRuntime(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/small"}))
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "mine"})
	off := false
	if err := eng.Dispatch(ctx, contracts.Command{ID: "ap-off", Type: contracts.CmdAutopilotSet, ThreadID: "t1", Autopilot: &off}); err != nil {
		t.Fatal(err)
	}
	beginTurn(t, eng, ctx, "turn", "fix the typo")
	if err := New(r).RunTurn(ctx, "t1", "fix the typo"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if !state.AutopilotOff || state.SoloRuntime.Model != "mine" || len(notes) != 0 {
		t.Fatalf("opted-out thread was routed: off=%v runtime=%+v notes=%q", state.AutopilotOff, state.SoloRuntime, notes)
	}
}

func TestAutopilotShadowChangesNothing(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	useAutopilot(r, contracts.AutopilotShadow, decisionServer(t, map[string]string{"flow": "plan", "model": "opencode/small"}))
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "mine"})
	beginTurn(t, eng, ctx, "turn", "do it")
	if err := New(r).RunTurn(ctx, "t1", "do it"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if state.Planning() || state.SoloRuntime.Model != "mine" {
		t.Fatalf("shadow changed the thread: %+v %+v", state.SoloRuntime, state.PlanRuntimes)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "would pick plan first") {
		t.Fatalf("notes = %q", notes)
	}
}

func TestAutopilotSwitchesModelWhenRateLimited(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/big", "action": "switch"}))
	beginTurn(t, eng, ctx, "turn", "do the work")
	if err := New(r).RunTurn(ctx, "t1", "do the work"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	a := state.Agents["agent-orchestrator"]
	if a.Status != contracts.AgentSucceeded || a.Model != "small" {
		t.Fatalf("agent = %s on %q", a.Status, a.Model)
	}
	if len(notes) != 2 || !strings.Contains(notes[1], "opencode/big is rate limited") || !strings.Contains(notes[1], "switch to opencode/small") {
		t.Fatalf("notes = %q", notes)
	}
}

func TestAutopilotMovesARateLimitedLeadAndSubagent(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	url := decisionServer(t, map[string]string{"model": "opencode/big", "action": "switch", "flow": "team"})
	useAutopilot(r, contracts.AutopilotOn, url)
	beginTurn(t, eng, ctx, "turn", "build it")
	if err := New(r).RunTurn(ctx, "t1", "build it"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := autopilotNotes(t, eng, ctx)
	if a := state.Agents["agent-orchestrator"]; a.Status != contracts.AgentSucceeded || a.Model != "small" {
		t.Fatalf("lead = %s on %q", a.Status, a.Model)
	}

	tasks := []contracts.DispatchTask{{AgentID: "agent-a", Name: "a", Role: contracts.RoleExecutor, Task: "A step"}}
	r.routeTasks(ctx, "t1", tasks)
	if tasks[0].Model != "big" || !tasks[0].Override {
		t.Fatalf("task was not routed: %+v", tasks[0])
	}
	if err := r.Dispatch(ctx, "t1", tasks); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, "t1", tasks); err != nil {
		t.Fatalf("run: %v", err)
	}
	state, _ = autopilotNotes(t, eng, ctx)
	if a := state.Agents["agent-a"]; a.Status != contracts.AgentSucceeded || a.Model != "small" {
		t.Fatalf("subagent = %s on %q (%s)", a.Status, a.Model, a.Reason)
	}
}

func TestAutopilotOffLeavesAFailureAlone(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "big"})
	beginTurn(t, eng, ctx, "turn", "do the work")
	if err := New(r).RunTurn(ctx, "t1", "do the work"); err == nil {
		t.Fatal("the rate limited turn should fail")
	}
	if _, notes := autopilotNotes(t, eng, ctx); len(notes) != 0 {
		t.Fatalf("autopilot spoke while off: %q", notes)
	}
}

// Stopping one agent is the user's decision, not a failure to recover from.
func TestAutopilotLeavesAStoppedRunAlone(t *testing.T) {
	stopped, stop := context.WithCancel(context.Background())
	stop()
	var tail failureTail
	if err := tail.wrap(stopped, context.Canceled); err != context.Canceled {
		t.Fatalf("a stopped run was marked recoverable: %#v", err)
	}
}

func TestAutopilotRecoversAPlanner(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "plan", "model": "opencode/big", "action": "switch"}))
	beginTurn(t, eng, ctx, "turn", "rework the store")
	if err := New(r).RunTurn(ctx, "t1", "rework the store"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if !state.Planning() {
		t.Fatalf("plan first was not applied: %q", notes)
	}
	planners := 0
	for _, a := range state.Agents {
		if a.Role == contracts.RolePlanner {
			planners++
			if a.Status != contracts.AgentSucceeded || a.Model != "small" {
				t.Fatalf("planner = %s on %q (%s)", a.Status, a.Model, a.Reason)
			}
		}
	}
	if planners == 0 {
		t.Fatalf("no planner ran: %q", notes)
	}
}

// A harness may announce its limit as a reply before exiting. Such a lead pass
// has output, but nothing worth keeping.
func TestAutopilotRecoversALeadThatOnlyAnnouncedItsLimit(t *testing.T) {
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		script := `printf '{"type":"text","text":"done"}\n'`
		if spec.Model == "big" {
			script = `printf '{"type":"text","text":"You have hit your usage limit"}\n'; exit 1`
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
	})
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "team", "model": "opencode/big", "action": "switch"}))
	beginTurn(t, eng, ctx, "turn", "build it")
	if err := New(r).RunTurn(ctx, "t1", "build it"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if a := state.Agents["agent-orchestrator"]; a.Status != contracts.AgentSucceeded || a.Model != "small" {
		t.Fatalf("lead = %s on %q: %q", a.Status, a.Model, notes)
	}
}
