package autopilot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func model(h contracts.Harness, name string) Candidate {
	return Candidate{AutopilotModel: contracts.AutopilotModel{Harness: h, Model: name}}
}

func labels(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.label())
	}
	return out
}

func TestUsableDropsDisabledAndSpentModels(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	models := []contracts.AutopilotModel{
		{Harness: contracts.HarnessClaude, Model: "opus"},
		{Harness: contracts.HarnessClaude, Model: "haiku"},
		{Harness: contracts.HarnessCodex, Model: "gpt"},
	}
	window := func(id string, used float64, resets time.Time) contracts.LimitWindow {
		return contracts.LimitWindow{ID: id, Label: id, UsedPercent: used, ResetsAt: resets}
	}
	later, earlier := now.Add(time.Hour), now.Add(-time.Hour)
	on := func(contracts.Harness) bool { return true }
	for name, tc := range map[string]struct {
		windows []contracts.LimitWindow
		enabled func(contracts.Harness) bool
		want    []string
	}{
		"no quota reported": {nil, on, []string{"claude/opus", "claude/haiku", "codex/gpt"}},
		"disabled harness": {nil, func(h contracts.Harness) bool { return h != contracts.HarnessCodex },
			[]string{"claude/opus", "claude/haiku"}},
		"spent window": {[]contracts.LimitWindow{window("five_hour", 100, later)}, on, []string{"codex/gpt"}},
		"window already reset": {[]contracts.LimitWindow{window("five_hour", 100, earlier)}, on,
			[]string{"claude/opus", "claude/haiku", "codex/gpt"}},
		"opus window spares other models": {[]contracts.LimitWindow{window("weekly_opus", 100, later)}, on,
			[]string{"claude/haiku", "codex/gpt"}},
		"credits carry past the plan": {[]contracts.LimitWindow{window("five_hour", 100, later), window("extra_usage", 10, later)}, on,
			[]string{"claude/opus", "claude/haiku", "codex/gpt"}},
		"credits spent too": {[]contracts.LimitWindow{window("five_hour", 100, later), window("extra_usage", 100, later)}, on,
			[]string{"codex/gpt"}},
	} {
		limits := []contracts.HarnessLimits{{Harness: contracts.HarnessClaude, Available: true, Windows: tc.windows}}
		if got := labels(Usable(models, tc.enabled, limits, now)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: usable = %v, want %v", name, got, tc.want)
		}
	}
}

func TestRateLimited(t *testing.T) {
	for _, s := range []string{
		"You've hit your limit · resets 3pm",
		"You've hit your usage limit. Upgrade to Pro",
		"API Error: 429 Too Many Requests",
		"rate_limit_error: This request would exceed your rate limit",
		"Your credit balance is too low",
		"quota exceeded for this project",
	} {
		if !RateLimited(s) {
			t.Errorf("not detected: %q", s)
		}
	}
	for _, s := range []string{
		"harness exited without any output (check its auth or quota)",
		"exit status 1",
		"API Error: 529 Overloaded",
		"request id 14290 failed",
	} {
		if RateLimited(s) {
			t.Errorf("false positive: %q", s)
		}
	}
}

// answering returns an Ask that gives each question its listed answer and
// keeps the questions it was asked.
func answering(answers map[string]string, asked *map[string]Question) Ask {
	return func(_ context.Context, _ string, qs map[string]Question) (map[string]Answer, error) {
		if asked != nil {
			*asked = qs
		}
		out := map[string]Answer{}
		for name := range qs {
			out[name] = Answer{Choice: answers[name], Confidence: 0.8}
		}
		return out, nil
	}
}

func TestPickSendsTheUsersRules(t *testing.T) {
	var asked map[string]Question
	cs := []Candidate{model(contracts.HarnessClaude, "haiku"), model(contracts.HarnessClaude, "opus")}
	route, err := Pick(context.Background(), answering(map[string]string{"model": "claude/opus", "flow": "plan"}, &asked),
		"- use opus for migrations", "migrate the database", cs, true)
	if err != nil {
		t.Fatal(err)
	}
	if route.Model.Model != "opus" || route.Flow != contracts.FlowPlan {
		t.Fatalf("route = %+v", route)
	}
	for name, q := range asked {
		if !strings.Contains(q.Instructions, "- use opus for migrations") {
			t.Errorf("question %q is missing the rules: %q", name, q.Instructions)
		}
	}
}

// ElectDesigners asks one question per seat, dedupes collisions, and fills
// the seats the model left empty or doubled in candidate order — the panel
// is always distinct and always full.
func TestElectDesignersDedupesAndFills(t *testing.T) {
	cs := []Candidate{
		model(contracts.HarnessClaude, "opus"),
		model(contracts.HarnessClaude, "sonnet"),
		model(contracts.HarnessCodex, "gpt"),
	}
	ask := answering(map[string]string{
		"designer_1": "codex/gpt",
		"designer_2": "codex/gpt", // collision
		"designer_3": "claude/opus",
	}, nil)
	seats, conf, err := ElectDesigners(context.Background(), ask, "", "design a queue", cs, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"codex/gpt", "claude/opus", "claude/sonnet"}
	if got := labels(seats); !slices.Equal(got, want) {
		t.Fatalf("seats = %v, want %v", got, want)
	}
	if conf < 0.79 || conf > 0.81 {
		t.Fatalf("confidence = %v, want ~0.8 (the average of the answers)", conf)
	}
}

// Asking for more seats than there are candidates still asks — once per
// seat there is — and seats everyone; a single candidate, or a single seat
// asked for, never costs a question.
func TestElectDesignersNoAskCases(t *testing.T) {
	cs := []Candidate{model(contracts.HarnessClaude, "opus"), model(contracts.HarnessCodex, "gpt")}
	boom := func(context.Context, string, map[string]Question) (map[string]Answer, error) {
		return nil, errors.New("must not be asked")
	}
	var asked map[string]Question
	seats, _, err := ElectDesigners(context.Background(), answering(map[string]string{
		"designer_1": "codex/gpt",
		"designer_2": "codex/gpt",
	}, &asked), "", "design a queue", cs, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 {
		t.Fatalf("asked %d questions, want one per seat there is (2)", len(asked))
	}
	if got := labels(seats); !slices.Equal(got, []string{"codex/gpt", "claude/opus"}) {
		t.Fatalf("seats = %v, want everyone, first pick kept", got)
	}
	seats, _, err = ElectDesigners(context.Background(), boom, "", "design a queue", cs[:1], 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := labels(seats); !slices.Equal(got, []string{"claude/opus"}) {
		t.Fatalf("seats = %v, want the only candidate", got)
	}
	seats, _, err = ElectDesigners(context.Background(), boom, "", "design a queue", cs, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := labels(seats); !slices.Equal(got, []string{"claude/opus"}) {
		t.Fatalf("seats = %v, want the first candidate", got)
	}
}

func TestRecoverNeverRetriesARateLimitedModel(t *testing.T) {
	cs := []Candidate{
		model(contracts.HarnessClaude, "opus"), model(contracts.HarnessClaude, "haiku"), model(contracts.HarnessCodex, "gpt"),
	}
	f := Failure{Task: "t", Output: "You've hit your usage limit", Harness: contracts.HarnessClaude, Model: "opus"}
	var asked map[string]Question
	rec := Recover(context.Background(), answering(map[string]string{"action": "switch"}, &asked), "", f, cs)
	if _, ok := asked["action"].Criteria[contracts.RecoverResume]; ok {
		t.Fatal("resume was offered for a rate limited model")
	}
	// The limit is the subscription's, so the switch leaves the harness.
	if rec.Action != contracts.RecoverSwitch || rec.Model.Harness != contracts.HarnessCodex {
		t.Fatalf("recovery = %+v", rec)
	}

	down := func(context.Context, string, map[string]Question) (map[string]Answer, error) {
		return nil, errors.New("down")
	}
	if rec := Recover(context.Background(), down, "", f, cs); rec.Action != contracts.RecoverSwitch || rec.Fallback == nil {
		t.Fatalf("with no server a rate limit still switches: %+v", rec)
	}
	f.Output = "segmentation fault"
	if rec := Recover(context.Background(), down, "", f, cs); rec.Action != contracts.RecoverStop {
		t.Fatalf("with no server any other failure stops: %+v", rec)
	}
	f.Output = "429"
	if rec := Recover(context.Background(), down, "", f, cs[:1]); rec.Action != contracts.RecoverStop {
		t.Fatalf("nothing to switch to: %+v", rec)
	}
}

func TestClientSpeaksSystemOne(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string
			State     string
			Questions map[string]Question
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Path != "/v1/systemone" || req.Model != "d1" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		choice := "a"
		if req.State == "unknown" {
			choice = "z"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{
			"q": map[string]any{"choice": choice, "confidence": 0.5, "probabilities": map[string]float64{"a": 0.75, "b": 0.25}},
		}})
	}))
	defer srv.Close()
	qs := map[string]Question{"q": {Type: "choice", Instructions: "pick", Criteria: map[string]string{"a": "A", "b": "B"}}}
	c := Client{Endpoint: srv.URL + "/", Model: "d1"}
	got, err := c.Ask(context.Background(), "state", qs)
	if err != nil || got["q"] != (Answer{Choice: "a", Confidence: 0.75}) {
		t.Fatalf("answers = %+v, %v", got, err)
	}
	if _, err := c.Ask(context.Background(), "unknown", qs); err == nil {
		t.Fatal("an answer outside the options must be refused")
	}
}

func TestReviewReason(t *testing.T) {
	many := []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go", "g.go", "h.go"}
	for name, tc := range map[string]struct {
		files []string
		lines int
		want  bool
	}{
		"small change":    {[]string{"a.go"}, 12, false},
		"sensitive path":  {[]string{"internal/auth/login.go"}, 3, true},
		"many files":      {many, 40, true},
		"many lines":      {[]string{"a.go"}, 400, true},
		"only documents":  {[]string{"docs/security.md"}, 900, false},
		"nothing changed": {nil, 0, false},
	} {
		if got := ReviewReason(tc.files, tc.lines) != ""; got != tc.want {
			t.Errorf("%s: review = %v, want %v", name, got, tc.want)
		}
	}
}
