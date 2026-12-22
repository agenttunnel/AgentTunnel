package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/autopilot"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// decisionServer is a System One server that gives each question the answer
// listed for its name. Unless a test says otherwise, nothing is split and no
// workflow fits.
func decisionServer(t *testing.T, listed map[string]string) string {
	t.Helper()
	answers := map[string]string{"subthreads": "keep", "workflow": "none"}
	maps.Copy(answers, listed)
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

// setThreadAutopilotModels gives a thread its own Autopilot candidates; an
// empty list clears the override, so the thread inherits Settings again.
func setThreadAutopilotModels(t *testing.T, eng *domain.Engine, ctx context.Context, threadID contracts.ThreadID, models []contracts.AutopilotModel) {
	t.Helper()
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "apm", Type: contracts.CmdAutopilotModelsSet, ThreadID: threadID, AutopilotModels: &models,
	}); err != nil {
		t.Fatal(err)
	}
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

// beginTurnOn records the user message the way the transport does, on a thread
// other than t1.
func beginTurnOn(t *testing.T, eng *domain.Engine, ctx context.Context, threadID contracts.ThreadID, id, text string) {
	t.Helper()
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: id, Type: contracts.CmdTurnStart, ThreadID: threadID, Text: text,
	}); err != nil {
		t.Fatal(err)
	}
}

// autopilotNotesOn reads a thread's state and its Autopilot notes, on a thread
// other than t1.
func autopilotNotesOn(t *testing.T, eng *domain.Engine, ctx context.Context, threadID contracts.ThreadID) (*domain.ThreadState, []string) {
	t.Helper()
	state, err := eng.State(ctx, threadID)
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, m := range state.Messages {
		if m.Author == contracts.AuthorAutopilot {
			notes = append(notes, m.Text)
		}
	}
	return state, notes
}

// A thread's own models replace the environment's for that thread — disabled
// ones are off without being deleted, and clearing the list inherits the
// environment's again. Only a first turn routes, so each list is proven on a
// fresh thread's first turn.
func TestAutopilotHonorsTheThreadsOwnModels(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/other"}))

	// The thread's own list: "other" is its pick; with the environment's
	// list the same answer would have fallen back to "small".
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c2", Type: contracts.CmdThreadCreate, ThreadID: "t2"}); err != nil {
		t.Fatal(err)
	}
	setThreadAutopilotModels(t, eng, ctx, "t2", []contracts.AutopilotModel{{Harness: contracts.HarnessOpenCode, Model: "other"}})
	beginTurnOn(t, eng, ctx, "t2", "turn", "fix the typo")
	if err := New(r).RunTurn(ctx, "t2", "fix the typo"); err != nil {
		t.Fatalf("first turn: %v", err)
	}
	state, _ := autopilotNotesOn(t, eng, ctx, "t2")
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "other" {
		t.Fatalf("solo runtime = %+v, want other", state.SoloRuntime)
	}

	// Every model switched off before a first turn: no pick at all, and the
	// runtime the thread already has stands.
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c3", Type: contracts.CmdThreadCreate, ThreadID: "t3"}); err != nil {
		t.Fatal(err)
	}
	setThreadAutopilotModels(t, eng, ctx, "t3", []contracts.AutopilotModel{
		{Harness: contracts.HarnessOpenCode, Model: "small", Disabled: true},
		{Harness: contracts.HarnessOpenCode, Model: "other", Disabled: true},
	})
	if err := eng.Dispatch(ctx, contracts.Command{ID: "solo-set", Type: contracts.CmdSoloRuntimeSet, ThreadID: "t3", SoloRuntime: &contracts.SoloRuntimeSet{Runtime: contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "mine"}}}); err != nil {
		t.Fatal(err)
	}
	beginTurnOn(t, eng, ctx, "t3", "turn", "fix another typo")
	if err := New(r).RunTurn(ctx, "t3", "fix another typo"); err != nil {
		t.Fatalf("all-off turn: %v", err)
	}
	state, notes := autopilotNotesOn(t, eng, ctx, "t3")
	if state.SoloRuntime.Model != "mine" {
		t.Fatalf("a disabled-only list changed the runtime: %+v", state.SoloRuntime)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "every model it may use is off") {
		t.Fatalf("notes = %q", notes)
	}

	// Cleared, the environment's models are candidates again (and a fresh
	// decision server now answers inside that list).
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c4", Type: contracts.CmdThreadCreate, ThreadID: "t4"}); err != nil {
		t.Fatal(err)
	}
	setThreadAutopilotModels(t, eng, ctx, "t4", nil)
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/small"}))
	beginTurnOn(t, eng, ctx, "t4", "turn", "fix a last typo")
	if err := New(r).RunTurn(ctx, "t4", "fix a last typo"); err != nil {
		t.Fatalf("cleared turn: %v", err)
	}
	state, _ = autopilotNotesOn(t, eng, ctx, "t4")
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "small" {
		t.Fatalf("solo runtime = %+v, want the environment's small back", state.SoloRuntime)
	}
}

func TestAutopilotRoutesTheFirstTurn(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/small"}))
	beginTurn(t, eng, ctx, "turn", "fix the typo")
	if err := New(r).RunTurn(ctx, "t1", "fix the typo"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, context.Background())
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "small" || state.Agents["agent-orchestrator"].Model != "small" {
		t.Fatalf("solo runtime = %+v", state.SoloRuntime)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "solo") || !strings.Contains(notes[0], "opencode/small") {
		t.Fatalf("notes = %q", notes)
	}

	// The user changes the model: the change stands on later turns.
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "mine"})
	beginTurn(t, eng, ctx, "turn2", "and again")
	if err := New(r).RunTurn(ctx, "t1", "and again"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	state, notes = autopilotNotes(t, eng, context.Background())
	if state.SoloRuntime.Model != "mine" || len(notes) != 1 {
		t.Fatalf("user's choice was overridden: %+v %q", state.SoloRuntime, notes)
	}
}

// reviewHarness is a solo review thread over prRepo: its reviewer starts on
// "mine" and the decision server sees the questions Autopilot asks.
func reviewRouteHarness(t *testing.T, mode contracts.AutopilotMode, answers map[string]string) (*Runner, *domain.Engine, context.Context, func() []string) {
	t.Helper()
	r, eng, ctx := modelHarness(t)
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Questions map[string]json.RawMessage `json:"questions"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out := map[string]any{}
		mu.Lock()
		for name := range body.Questions {
			asked = append(asked, name)
		}
		mu.Unlock()
		for name := range body.Questions {
			choice := answers[name]
			if choice == "" && name == "model" {
				choice = "opencode/small"
			}
			out[name] = map[string]any{"choice": choice, "confidence": 0.9}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": out})
	}))
	t.Cleanup(srv.Close)
	useAutopilot(r, mode, srv.URL)
	r.settings.SetWorkdir(prRepo(t))
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "mine"})
	on := true
	if err := eng.Dispatch(ctx, contracts.Command{ID: "iv", Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: &on}); err != nil {
		t.Fatal(err)
	}
	return r, eng, ctx, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}

// A review thread is already a solo interview: Autopilot picks only its
// reviewer model, keeping review mode and asking no flow, split or workflow.
func TestAutopilotRoutesAReviewThreadsReviewer(t *testing.T) {
	r, eng, ctx, asked := reviewRouteHarness(t, contracts.AutopilotOn, map[string]string{"model": "opencode/small"})
	beginTurn(t, eng, ctx, "turn", "Take in this PR.")
	if err := New(r).RunTurn(ctx, "t1", "Take in this PR."); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if !state.Interview || state.Mode() != contracts.ModeReview || state.Planning() {
		t.Fatalf("review mode changed: interview=%v mode=%q plan=%v", state.Interview, state.Mode(), state.Planning())
	}
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "small" {
		t.Fatalf("solo runtime = %+v", state.SoloRuntime)
	}
	if a := state.Agents["agent-orchestrator"]; a.Status != contracts.AgentSucceeded || a.Model != "small" {
		t.Fatalf("reviewer = %s on %q (%s)", a.Status, a.Model, a.Reason)
	}
	if got := asked(); !slices.Equal(got, []string{"model"}) {
		t.Fatalf("questions = %v, want only the model", got)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "for this review") || !strings.Contains(notes[0], "opencode/small") {
		t.Fatalf("notes = %q", notes)
	}
}

// Shadow mode records the would-pick on a review thread and changes nothing.
func TestAutopilotShadowReviewThreadChangesNothing(t *testing.T) {
	r, eng, ctx, _ := reviewRouteHarness(t, contracts.AutopilotShadow, map[string]string{"model": "opencode/small"})
	beginTurn(t, eng, ctx, "turn", "Take in this PR.")
	if err := New(r).RunTurn(ctx, "t1", "Take in this PR."); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "mine" {
		t.Fatalf("shadow changed the reviewer: %+v", state.SoloRuntime)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "would pick") || !strings.Contains(notes[0], "opencode/small") || !strings.Contains(notes[0], "for this review") {
		t.Fatalf("notes = %q", notes)
	}
}

// Recovery switches a rate-limited review thread to another model and writes
// the switch into its solo runtime, as it does for any other solo thread.
func TestAutopilotRecoversAReviewThread(t *testing.T) {
	r, eng, ctx, _ := reviewRouteHarness(t, contracts.AutopilotOn, map[string]string{"model": "opencode/big", "action": "switch"})
	beginTurn(t, eng, ctx, "turn", "Take in this PR.")
	if err := New(r).RunTurn(ctx, "t1", "Take in this PR."); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "small" || !state.Interview {
		t.Fatalf("after recovery: interview=%v solo=%+v", state.Interview, state.SoloRuntime)
	}
	if a := state.Agents["agent-orchestrator"]; a.Status != contracts.AgentSucceeded || a.Model != "small" {
		t.Fatalf("reviewer = %s on %q (%s)", a.Status, a.Model, a.Reason)
	}
	if len(notes) != 2 || !strings.Contains(notes[1], "opencode/big is rate limited") || !strings.Contains(notes[1], "switch to opencode/small") {
		t.Fatalf("notes = %q", notes)
	}
}

func TestAutopilotKeepsTheFirstTurnsPick(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	// The decision model would pick "big" for every turn, but only the first
	// turn asks it: later turns keep "small", and no new decision is recorded.
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/small"}))
	beginTurn(t, eng, ctx, "turn", "fix the typo")
	if err := New(r).RunTurn(ctx, "t1", "fix the typo"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	beginTurn(t, eng, ctx, "turn2", "and again")
	if err := New(r).RunTurn(ctx, "t1", "and again"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "small" || len(notes) != 1 {
		t.Fatalf("second turn re-picked: solo = %+v notes = %q", state.SoloRuntime, notes)
	}
}

func TestAutopilotKeepsASwitchOnLaterTurns(t *testing.T) {
	r, eng, ctx := modelHarness(t)
	// Turn 1 picks "big", which is rate limited, and recovery switches to "small".
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/big", "action": "switch"}))
	beginTurn(t, eng, ctx, "turn", "do the work")
	if err := New(r).RunTurn(ctx, "t1", "do the work"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	_, notes := autopilotNotes(t, eng, ctx)
	if len(notes) != 2 {
		t.Fatalf("turn 1 notes = %q", notes)
	}

	// Turn 2 runs on the thread's runtime, which the switch wrote as "small".
	// Without that, it would start on "big", fail again, and add two more notes.
	beginTurn(t, eng, ctx, "turn2", "and again")
	if err := New(r).RunTurn(ctx, "t1", "and again"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	state, notes := autopilotNotes(t, eng, ctx)
	if state.SoloRuntime == nil || state.SoloRuntime.Model != "small" {
		t.Fatalf("solo runtime after switch = %+v", state.SoloRuntime)
	}
	if a := state.Agents["agent-orchestrator"]; a.Status != contracts.AgentSucceeded || a.Model != "small" {
		t.Fatalf("turn 2 agent = %s on %q", a.Status, a.Model)
	}
	if len(notes) != 2 {
		t.Fatalf("turn 2 recovered again: notes = %q", notes)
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
	state, notes := autopilotNotes(t, eng, context.Background())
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
	state, notes := autopilotNotes(t, eng, context.Background())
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
	state, _ := autopilotNotes(t, eng, context.Background())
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
	state, _ = autopilotNotes(t, eng, context.Background())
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
	if _, notes := autopilotNotes(t, eng, context.Background()); len(notes) != 0 {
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
	state, notes := autopilotNotes(t, eng, context.Background())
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
	state, notes := autopilotNotes(t, eng, context.Background())
	if a := state.Agents["agent-orchestrator"]; a.Status != contracts.AgentSucceeded || a.Model != "small" {
		t.Fatalf("lead = %s on %q: %q", a.Status, a.Model, notes)
	}
}

// specLog records the specs a fake harness ran, safely across the background
// goroutines the turn spawns (title generation records its own runs).
type specLog struct {
	mu    sync.Mutex
	specs []providers.SessionSpec
}

func (l *specLog) record(s providers.SessionSpec) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.specs = append(l.specs, s)
}

func (l *specLog) snapshot() []providers.SessionSpec {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.specs)
}

// compactHarness is a harness that answers with one session id, so a later
// turn would resume it, and records every spec it ran.
func compactHarness(t *testing.T) (*Runner, *domain.Engine, context.Context, *specLog) {
	t.Helper()
	log := &specLog{}
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		log.record(spec)
		return shRun(`printf '{"type":"text","sessionID":"ses_solo","text":"done"}\n'`), nil
	})
	return r, eng, ctx, log
}

// dialogRuns keeps a thread's own runs, dropping the title runs generateTitle
// spawns off the turn onto the same registry.
func dialogRuns(specs []providers.SessionSpec) []providers.SessionSpec {
	return slices.DeleteFunc(slices.Clone(specs), func(s providers.SessionSpec) bool {
		return strings.Contains(s.Prompt, "Name this coding session")
	})
}

// compactRun leaves a thread one turn deep whose request outgrew the history
// digest, then runs a second turn under the given compact answer. It returns
// the thread's own specs — title runs aside — with the number the second
// turn's runs start at, and the first turn's long request, so a test can tell
// the digest from the whole of it.
func compactRun(t *testing.T, mode contracts.AutopilotMode, flow, compact string) (*domain.Engine, []providers.SessionSpec, int, string) {
	t.Helper()
	r, eng, ctx, log := compactHarness(t)
	useAutopilot(r, mode, decisionServer(t, map[string]string{
		"flow": flow, "model": "opencode/small", "compact": compact,
	}))
	long := strings.Repeat("earlier work on the tunnel. ", 1200)
	beginTurn(t, eng, ctx, "turn", long)
	if err := New(r).RunTurn(ctx, "t1", long); err != nil {
		t.Fatalf("first turn: %v", err)
	}
	_, notes := autopilotNotes(t, eng, context.Background())
	for _, note := range notes {
		if strings.Contains(note, "compact") {
			t.Fatalf("the first turn was asked about compacting: it has nothing to drop: %q", note)
		}
	}
	beginTurn(t, eng, ctx, "turn2", "and again")
	n := len(dialogRuns(log.snapshot()))
	if err := New(r).RunTurn(ctx, "t1", "and again"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	return eng, dialogRuns(log.snapshot()), n, long
}

func TestAutopilotCompactsATurnToTheDigest(t *testing.T) {
	eng, runs, n, long := compactRun(t, contracts.AutopilotOn, "solo", "digest")
	if len(runs) != n+1 {
		t.Fatalf("the compacted turn ran %d times, want once", len(runs)-n)
	}
	s := runs[n]
	if s.Resume || s.SessionID != "" {
		t.Fatalf("the compacted turn resumed the session: %+v", s)
	}
	if !strings.Contains(s.Prompt, "## Conversation so far") || strings.Contains(s.Prompt, long) {
		t.Fatalf("the compacted prompt must carry the digest, not the whole conversation")
	}
	_, notes := autopilotNotes(t, eng, context.Background())
	if !slices.ContainsFunc(notes, func(s string) bool { return strings.Contains(s, "compacted this turn") }) {
		t.Fatalf("no note of the compaction: %q", notes)
	}
}

func TestAutopilotKeepsTheSessionWhenToldTo(t *testing.T) {
	eng, runs, n, _ := compactRun(t, contracts.AutopilotOn, "solo", "keep")
	s := runs[n]
	if !s.Resume || s.SessionID != "ses_solo" {
		t.Fatalf("the turn did not resume the session as it was: %+v", s)
	}
	_, notes := autopilotNotes(t, eng, context.Background())
	if !slices.ContainsFunc(notes, func(s string) bool { return strings.Contains(s, "kept this turn on the thread's session") }) {
		t.Fatalf("no note of keeping the session: %q", notes)
	}
}

func TestAutopilotShadowCompactsNothing(t *testing.T) {
	eng, runs, n, _ := compactRun(t, contracts.AutopilotShadow, "solo", "digest")
	if s := runs[n]; !s.Resume || s.SessionID != "ses_solo" {
		t.Fatalf("shadow mode touched the run: %+v", s)
	}
	_, notes := autopilotNotes(t, eng, context.Background())
	if !slices.ContainsFunc(notes, func(s string) bool { return strings.Contains(s, "(shadow) would compact") }) {
		t.Fatalf("shadow said nothing about compacting: %q", notes)
	}
}

// A conversation that fits inside the digest has nothing to drop, so the
// question is not worth asking even with the model set to always compact.
func TestAutopilotAsksNothingWhenTheDigestHoldsAllOfIt(t *testing.T) {
	r, eng, ctx, log := compactHarness(t)
	useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{
		"flow": "solo", "model": "opencode/small", "compact": "digest",
	}))
	beginTurn(t, eng, ctx, "turn", "do the thing")
	if err := New(r).RunTurn(ctx, "t1", "do the thing"); err != nil {
		t.Fatalf("first turn: %v", err)
	}
	beginTurn(t, eng, ctx, "turn2", "and again")
	n := len(dialogRuns(log.snapshot()))
	if err := New(r).RunTurn(ctx, "t1", "and again"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	if s := dialogRuns(log.snapshot())[n]; !s.Resume || s.SessionID != "ses_solo" {
		t.Fatalf("a short conversation was compacted: %+v", s)
	}
	_, notes := autopilotNotes(t, eng, context.Background())
	for _, note := range notes {
		if strings.Contains(note, "compact") {
			t.Fatalf("compaction was asked about a conversation that fits: %q", note)
		}
	}
}

// A team thread's leads read the conversation the same way: a compacted turn
// takes none of their sessions and the digest rides the prompt.
func TestAutopilotCompactsLeadSessionsToo(t *testing.T) {
	eng, runs, n, _ := compactRun(t, contracts.AutopilotOn, "team", "digest")
	if s := runs[n]; s.Resume || s.SessionID != "" {
		t.Fatalf("the lead's compacted pass resumed its session: %+v", s)
	}
	_, notes := autopilotNotes(t, eng, context.Background())
	if !slices.ContainsFunc(notes, func(s string) bool { return strings.Contains(s, "compacted this turn") }) {
		t.Fatalf("no note of the compaction: %q", notes)
	}
}

// promptHarness answers every run and keeps what it was told. Title
// generation spawns off the turn and can still be appending when the turn
// returns, so the log is locked and its snapshot drops title sessions.
func promptHarness(t *testing.T) (*Runner, *domain.Engine, context.Context, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var prompts []string
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		if !strings.Contains(spec.Prompt, "Name this coding session") {
			mu.Lock()
			prompts = append(prompts, spec.SystemPrompt+spec.Prompt)
			mu.Unlock()
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"done"}\n'`}, PromptVia: "stdin"}, nil
	})
	return r, eng, ctx, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), prompts...)
	}
}

func TestAutopilotDecidesSubthreads(t *testing.T) {
	const offered, told = "## Subthreads", "Autopilot decided this request should be split"
	for _, flow := range []string{contracts.FlowSolo, contracts.FlowTeam} {
		for choice, split := range map[string]bool{"split": true, "keep": false} {
			t.Run(flow+" "+choice, func(t *testing.T) {
				r, eng, ctx, prompts := promptHarness(t)
				useAutopilot(r, contracts.AutopilotOn, decisionServer(t, map[string]string{"flow": flow, "model": "opencode/small", "subthreads": choice}))
				beginTurn(t, eng, ctx, "turn", "build both halves")
				if err := New(r).RunTurn(ctx, "t1", "build both halves"); err != nil {
					t.Fatalf("run turn: %v", err)
				}
				got := strings.Join(prompts(), "\n")
				if strings.Contains(got, offered) != split || strings.Contains(got, told) != split {
					t.Fatalf("split=%v, prompt:\n%s", split, got)
				}
				_, notes := autopilotNotes(t, eng, ctx)
				want := "without subthreads"
				if split {
					want = "split into subthreads"
				}
				if len(notes) != 1 || !strings.Contains(notes[0], want) {
					t.Fatalf("notes = %q", notes)
				}
				// The decision was about that turn alone.
				if _, ok := r.pilot.split["t1"]; ok {
					t.Fatal("the decision outlived its turn")
				}
			})
		}
	}
}

func TestAutopilotHandsARequestToAWorkflow(t *testing.T) {
	for name, tc := range map[string]struct {
		mode     contracts.AutopilotMode
		startErr error
		starts   int
		runs     bool // whether the thread works the request itself
		note     string
	}{
		"on":           {mode: contracts.AutopilotOn, starts: 1, note: `Autopilot started the workflow "Ship it"`},
		"shadow":       {mode: contracts.AutopilotShadow, runs: true, note: `would start the workflow "Ship it"`},
		"cannot start": {mode: contracts.AutopilotOn, startErr: errors.New("no harness"), starts: 1, runs: true, note: "could not start it"},
	} {
		t.Run(name, func(t *testing.T) {
			r, eng, ctx, prompts := promptHarness(t)
			var started []string
			r.workflows = func() []autopilot.Workflow {
				return []autopilot.Workflow{{Name: "Ship it", Start: func(_ context.Context, id contracts.ThreadID, task string) error {
					started = append(started, string(id)+": "+task)
					return tc.startErr
				}}}
			}
			useAutopilot(r, tc.mode, decisionServer(t, map[string]string{"flow": "solo", "model": "opencode/small", "workflow": "Ship it"}))
			beginTurn(t, eng, ctx, "turn", "ship the feature")
			if err := New(r).RunTurn(ctx, "t1", "ship the feature"); err != nil {
				t.Fatalf("run turn: %v", err)
			}
			state, notes := autopilotNotes(t, eng, ctx)
			if len(started) != tc.starts || tc.starts == 1 && started[0] != "t1: ship the feature" {
				t.Fatalf("started = %q", started)
			}
			if ran := len(prompts()); (ran > 0) != tc.runs {
				t.Fatalf("thread ran %d times", ran)
			}
			if len(notes) == 0 || !strings.Contains(notes[0], tc.note) {
				t.Fatalf("notes = %q", notes)
			}
			if turnOf(t, state).EndedAt.IsZero() {
				t.Fatal("the turn did not end")
			}
		})
	}
}
