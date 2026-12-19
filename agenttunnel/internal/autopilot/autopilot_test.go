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
		{Harness: contracts.HarnessClaude, Model: "haiku", Disabled: true}, // switched off, not deleted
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
		codex   []contracts.LimitWindow // nil: codex reports no quota
	}{
		"no quota reported":                         {windows: nil, enabled: on, want: []string{"claude/opus", "codex/gpt"}},
		"disabled harness":                          {windows: nil, enabled: func(h contracts.Harness) bool { return h != contracts.HarnessCodex }, want: []string{"claude/opus"}},
		"spent window":                              {windows: []contracts.LimitWindow{window("five_hour", 100, later)}, enabled: on, want: []string{"codex/gpt"}},
		"window already reset":                      {windows: []contracts.LimitWindow{window("five_hour", 100, earlier)}, enabled: on, want: []string{"claude/opus", "codex/gpt"}},
		"opus window spares other models":           {windows: []contracts.LimitWindow{window("weekly_opus", 100, later)}, enabled: on, want: []string{"codex/gpt"}},
		"credits carry past the plan":               {windows: []contracts.LimitWindow{window("five_hour", 100, later), window("extra_usage", 10, later)}, enabled: on, want: []string{"claude/opus", "codex/gpt"}},
		"credits spent too":                         {windows: []contracts.LimitWindow{window("five_hour", 100, later), window("extra_usage", 100, later)}, enabled: on, want: []string{"codex/gpt"}},
		"nearly out with a comfortable alternative": {windows: []contracts.LimitWindow{window("five_hour", 96, later)}, enabled: on, want: []string{"codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 10, later)}},
		// A nearly-out model gives way only to a reported comfortable
		// alternative. Unknown quota is not comfortable, and even every
		// candidate nearly out keeps them all.
		"nearly out kept when the alternative is unknown":    {windows: []contracts.LimitWindow{window("five_hour", 96, later)}, enabled: on, want: []string{"claude/opus", "codex/gpt"}},
		"nearly out kept when every candidate is nearly out": {windows: []contracts.LimitWindow{window("five_hour", 96, later)}, enabled: on, want: []string{"claude/opus", "codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 97, later)}},
		"running low is kept":                                {windows: []contracts.LimitWindow{window("five_hour", 85, later)}, enabled: on, want: []string{"claude/opus", "codex/gpt"}},
		"credits carry past a nearly out plan":               {windows: []contracts.LimitWindow{window("five_hour", 96, later), window("extra_usage", 10, later)}, enabled: on, want: []string{"claude/opus", "codex/gpt"}},
		"opus window nearly out spares other models":         {windows: []contracts.LimitWindow{window("weekly_opus", 96, later)}, enabled: on, want: []string{"codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 10, later)}},
		// Threshold boundaries: exactly at a line counts as that tier.
		"at the low line is not comfortable": {windows: []contracts.LimitWindow{window("five_hour", 96, later)}, enabled: on, want: []string{"claude/opus", "codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 80, later)}},
		"under the low line is comfortable":  {windows: []contracts.LimitWindow{window("five_hour", 96, later)}, enabled: on, want: []string{"codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 79, later)}},
		"at the critical line is nearly out": {windows: []contracts.LimitWindow{window("five_hour", 95, later)}, enabled: on, want: []string{"codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 10, later)}},
		"at the spent line is spent":         {windows: []contracts.LimitWindow{window("five_hour", 99, later)}, enabled: on, want: []string{"codex/gpt"}},
		// A window past its reset has refilled whatever the snapshot said,
		// even below the spent line.
		"past reset at 96% counts as refilled": {windows: []contracts.LimitWindow{window("five_hour", 96, earlier)}, enabled: on, want: []string{"claude/opus", "codex/gpt"}},
		// A nearly-out model whose window resets within the grace is spared:
		// about to refill beats comfortable headroom on a later window.
		"nearly out resetting soon is spared":                {windows: []contracts.LimitWindow{window("five_hour", 96, now.Add(5*time.Minute))}, enabled: on, want: []string{"claude/opus", "codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 79, later)}},
		"nearly out resetting at the grace line is spared":   {windows: []contracts.LimitWindow{window("five_hour", 96, now.Add(resetGrace))}, enabled: on, want: []string{"claude/opus", "codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 79, later)}},
		"nearly out resetting just past the grace gives way": {windows: []contracts.LimitWindow{window("five_hour", 96, now.Add(resetGrace+time.Minute))}, enabled: on, want: []string{"codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 79, later)}},
		// The grace also spares a credits-binding nearly-out model, and
		// demotes a spent one to nearly-out: kept with no comfortable
		// alternative, giving way when there is one.
		"credits nearly out resetting soon is spared":                  {windows: []contracts.LimitWindow{window("five_hour", 100, later), window("extra_usage", 96, now.Add(5*time.Minute))}, enabled: on, want: []string{"claude/opus", "codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 79, later)}},
		"credits nearly out resetting past the grace gives way":        {windows: []contracts.LimitWindow{window("five_hour", 100, later), window("extra_usage", 96, now.Add(resetGrace+time.Minute))}, enabled: on, want: []string{"codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 79, later)}},
		"spent resetting soon is kept when the alternative is unknown": {windows: []contracts.LimitWindow{window("five_hour", 100, now.Add(5*time.Minute))}, enabled: on, want: []string{"claude/opus", "codex/gpt"}},
		"spent resetting soon gives way to a comfortable alternative":  {windows: []contracts.LimitWindow{window("five_hour", 100, now.Add(5*time.Minute))}, enabled: on, want: []string{"codex/gpt"}, codex: []contracts.LimitWindow{window("weekly", 10, later)}},
		// Credits carrying at the low tier make the model comfortable, so
		// it evicts a nearly-out alternative even though its plan window
		// alone reads running low.
		"credits carry past a running low plan": {windows: []contracts.LimitWindow{window("five_hour", 85, later), window("extra_usage", 10, later)}, enabled: on, want: []string{"claude/opus"}, codex: []contracts.LimitWindow{window("weekly", 97, later)}},
		// Duplicate credit windows take the max share, like plan windows.
		"duplicate credit windows take the max": {windows: []contracts.LimitWindow{window("five_hour", 100, later), window("extra_usage", 10, later), window("extra_usage", 100, later)}, enabled: on, want: []string{"codex/gpt"}},
	} {
		limits := []contracts.HarnessLimits{{Harness: contracts.HarnessClaude, Available: true, Windows: tc.windows}}
		if tc.codex != nil {
			limits = append(limits, contracts.HarnessLimits{Harness: contracts.HarnessCodex, Available: true, Windows: tc.codex})
		}
		if got := labels(Usable(models, tc.enabled, limits, now)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: usable = %v, want %v", name, got, tc.want)
		}
	}
}

func TestUsableReportsQuotaLeft(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	models := []contracts.AutopilotModel{{Harness: contracts.HarnessClaude, Model: "opus"}}
	at := func(used float64, resets time.Time) []contracts.HarnessLimits {
		return []contracts.HarnessLimits{{Harness: contracts.HarnessClaude, Available: true,
			Windows: []contracts.LimitWindow{{ID: "five_hour", Label: "5-hour", UsedPercent: used, ResetsAt: resets}}}}
	}
	for name, tc := range map[string]struct {
		limits []contracts.HarnessLimits
		want   string
	}{
		"comfortable":                      {at(42, now.Add(2*time.Hour)), "5-hour quota 58% left, resets Tue 14:00"},
		"running low":                      {at(85, now.Add(2*time.Hour)), "5-hour quota 15% left, running low, resets Tue 14:00"},
		"nearly out":                       {at(97, now.Add(2*time.Hour)), "5-hour quota 3% left, nearly out, resets Tue 14:00"},
		"no reset":                         {at(10, time.Time{}), "5-hour quota 90% left"},
		"already reset":                    {at(100, now.Add(-time.Hour)), "5-hour quota 100% left"},
		"past reset at 96% reads refilled": {at(96, now.Add(-time.Hour)), "5-hour quota 100% left"},
		"credits carry the cue, not the plan window": {[]contracts.HarnessLimits{{Harness: contracts.HarnessClaude, Available: true, Windows: []contracts.LimitWindow{
			{ID: "five_hour", Label: "5-hour", UsedPercent: 96, ResetsAt: now.Add(2 * time.Hour)},
			{ID: "extra_usage", Label: "extra usage", UsedPercent: 10, ResetsAt: now.Add(2 * time.Hour)},
		}}}, "5-hour quota 4% left, resets Tue 14:00, extra usage quota 90% left, resets Tue 14:00"},
		"credits carry at the low tier too": {[]contracts.HarnessLimits{{Harness: contracts.HarnessClaude, Available: true, Windows: []contracts.LimitWindow{
			{ID: "five_hour", Label: "5-hour", UsedPercent: 85, ResetsAt: now.Add(2 * time.Hour)},
			{ID: "extra_usage", Label: "extra usage", UsedPercent: 10, ResetsAt: now.Add(2 * time.Hour)},
		}}}, "5-hour quota 15% left, resets Tue 14:00, extra usage quota 90% left, resets Tue 14:00"},
		"cue rides the binding window only": {[]contracts.HarnessLimits{{Harness: contracts.HarnessClaude, Available: true, Windows: []contracts.LimitWindow{
			{ID: "five_hour", Label: "5-hour", UsedPercent: 10, ResetsAt: now.Add(2 * time.Hour)},
			{ID: "weekly", Label: "weekly", UsedPercent: 96, ResetsAt: now.Add(2 * time.Hour)},
		}}}, "5-hour quota 90% left, resets Tue 14:00, weekly quota 4% left, nearly out, resets Tue 14:00"},
		"grace spared reads without the cue": {at(96, now.Add(5*time.Minute)), "5-hour quota 4% left, resets Tue 12:05"},
	} {
		got := Usable(models, func(contracts.Harness) bool { return true }, tc.limits, now)
		if len(got) != 1 || got[0].Status != tc.want {
			t.Errorf("%s: candidates = %+v, want status %q", name, got, tc.want)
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
		"- use opus for migrations", "migrate the database", cs, Extra{Flow: true})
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
	if !strings.Contains(asked["model"].Instructions, "Quota left breaks a tie") {
		t.Errorf("model question is missing the quota tie-breaker: %q", asked["model"].Instructions)
	}
}

func TestCompactCarriesTheConversationNumbers(t *testing.T) {
	var state string
	var asked map[string]Question
	s := CompactState{Runtime: "claude/opus", Turns: 9, Messages: 40, Full: 90_000, Digest: 24_000}
	ask := func(_ context.Context, st string, qs map[string]Question) (map[string]Answer, error) {
		state, asked = st, qs
		return answering(map[string]string{"compact": "digest"}, nil)(context.Background(), st, qs)
	}
	d, err := Compact(context.Background(), ask, "be frugal", s)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Digest || d.Confidence != 0.8 {
		t.Fatalf("decision = %+v", d)
	}
	if _, ok := asked["compact"].Criteria[contracts.CompactKeep]; !ok {
		t.Fatalf("choices = %v", asked["compact"].Criteria)
	}
	if !strings.Contains(asked["compact"].Instructions, "be frugal") {
		t.Errorf("instructions are missing the rules: %q", asked["compact"].Instructions)
	}
	for _, want := range []string{"9 turns", "40 messages", "90000 characters", "24000 characters", "claude/opus"} {
		if !strings.Contains(state, want) {
			t.Errorf("state is missing %q: %q", want, state)
		}
	}

	d, err = Compact(context.Background(), answering(map[string]string{"compact": "keep"}, nil), "", s)
	if err != nil || d.Digest {
		t.Fatalf("keep decision = %+v, err = %v", d, err)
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
	// A non-rate-limit failure leaves every other model in play, so the
	// recovery model question carries the same quota tie-breaker as Pick.
	Recover(context.Background(), answering(map[string]string{"action": "switch"}, &asked), "", Failure{Task: "t", Output: "segfault", Harness: contracts.HarnessCodex, Model: "gpt"}, cs)
	if !strings.Contains(asked["model"].Instructions, "Quota left breaks a tie") {
		t.Errorf("recovery model question is missing the quota tie-breaker: %q", asked["model"].Instructions)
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

func TestPickDecidesSubthreadsAndWorkflow(t *testing.T) {
	var asked map[string]Question
	cs := []Candidate{model(contracts.HarnessClaude, "opus")}
	extra := Extra{Subthreads: true, Workflows: []Workflow{{Name: "Ship it", About: "stages: Plan, Build"}}}
	route, err := Pick(context.Background(), answering(map[string]string{"subthreads": "split", "workflow": "Ship it"}, &asked),
		"", "task", cs, extra)
	if err != nil {
		t.Fatal(err)
	}
	if route.Split == nil || !*route.Split || route.Workflow == nil || route.Workflow.Name != "Ship it" {
		t.Fatalf("route = %+v", route)
	}

	route, err = Pick(context.Background(), answering(map[string]string{"subthreads": "keep", "workflow": "none"}, &asked),
		"", "task", cs, extra)
	if err != nil {
		t.Fatal(err)
	}
	if route.Split == nil || *route.Split || route.Workflow != nil {
		t.Fatalf("route = %+v", route)
	}
}

func TestReviewAsksTheModelAndFallsBackToTheRule(t *testing.T) {
	down := func(context.Context, string, map[string]Question) (map[string]Answer, error) {
		return nil, errors.New("no server")
	}
	auth := Change{Task: "fix login", Files: []string{"internal/auth/login.go"}, Lines: 3}
	small := Change{Task: "rename it", Files: []string{"a.go"}, Lines: 3}
	docs := Change{Task: "write docs", Files: []string{"docs/security.md"}, Lines: 900}
	for name, tc := range map[string]struct {
		ask    Ask
		change Change
		want   bool
	}{
		"model wants one":            {answering(map[string]string{"review": "review"}, nil), small, true},
		"model overrules the rule":   {answering(map[string]string{"review": "skip"}, nil), auth, false},
		"no model, sensitive change": {down, auth, true},
		"no model, small change":     {down, small, false},
		"documents are never asked":  {answering(map[string]string{"review": "review"}, nil), docs, false},
	} {
		if got := Review(context.Background(), tc.ask, "", tc.change); got.Review != tc.want {
			t.Errorf("%s: %+v, want review %v", name, got, tc.want)
		}
	}

	var asked map[string]Question
	var state string
	inner := answering(map[string]string{"review": "review"}, &asked)
	Review(context.Background(), func(ctx context.Context, s string, qs map[string]Question) (map[string]Answer, error) {
		state = s
		return inner(ctx, s, qs)
	}, "- always review auth", auth)
	if !strings.Contains(asked["review"].Instructions, "- always review auth") {
		t.Errorf("the rules are missing: %q", asked["review"].Instructions)
	}
	for _, want := range []string{"fix login", "internal/auth/login.go", "Worth noting: it changes"} {
		if !strings.Contains(state, want) {
			t.Errorf("state is missing %q: %q", want, state)
		}
	}
}
