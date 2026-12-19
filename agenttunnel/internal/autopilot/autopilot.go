package autopilot

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

const (
	// taskClip bounds how much of a request the decision model reads. Its
	// latency grows with length, and the shape of a request shows early.
	taskClip = 4000
	// maxOptions is the most options a choice question takes (vLLM's limit).
	maxOptions = 26
	// full is the used share at which a quota window counts as spent.
	full = 99.0
)

// Candidate is a model that can take work right now. Status says what the
// decision model should know about it beyond the user's note: quota, history.
type Candidate struct {
	contracts.AutopilotModel
	Status string
}

// Label names a runtime as the decision model and the transcript see it.
func Label(h contracts.Harness, model string) string {
	if model == "" {
		model = "default"
	}
	return string(h) + "/" + model
}

func (c Candidate) label() string { return Label(c.Harness, c.Model) }

// Usable drops the models whose harness is off or whose quota is spent, and
// notes how much quota the rest have used. A harness that reports no quota is
// assumed to have some.
func Usable(models []contracts.AutopilotModel, enabled func(contracts.Harness) bool, limits []contracts.HarnessLimits, now time.Time) []Candidate {
	var out []Candidate
	for _, m := range models {
		if !enabled(m.Harness) {
			continue
		}
		status, spent := quota(m, limits, now)
		if spent || len(out) == maxOptions {
			continue
		}
		c := Candidate{AutopilotModel: m, Status: status}
		if !slices.ContainsFunc(out, func(o Candidate) bool { return o.label() == c.label() }) {
			out = append(out, c)
		}
	}
	return out
}

// quota reads the windows that apply to one model. Usage credits, where an
// account has them, carry it past a spent plan window.
func quota(m contracts.AutopilotModel, limits []contracts.HarnessLimits, now time.Time) (status string, spent bool) {
	var used []string
	planSpent, credits, creditsSpent := false, false, false
	for _, l := range limits {
		if l.Harness != m.Harness {
			continue
		}
		for _, w := range l.Windows {
			if w.ID == "weekly_opus" && !strings.Contains(strings.ToLower(m.Model), "opus") {
				continue
			}
			over := w.UsedPercent >= full && (w.ResetsAt.IsZero() || w.ResetsAt.After(now))
			if w.ID == "extra_usage" {
				credits, creditsSpent = true, over
			} else if over {
				planSpent = true
			}
			used = append(used, fmt.Sprintf("%s quota %.0f%% used", w.Label, w.UsedPercent))
		}
	}
	if credits {
		spent = creditsSpent && (planSpent || len(used) == 1)
	} else {
		spent = planSpent
	}
	return strings.Join(used, ", "), spent
}

// Route is who should take a piece of work. Flow is empty when it was not
// asked for.
type Route struct {
	Flow           string
	FlowConfidence float64
	Model          Candidate
	Confidence     float64
}

var flowCriteria = map[string]string{
	contracts.FlowSolo: "one agent does it directly: a question, a small change, or a well-scoped task",
	contracts.FlowTeam: "a lead splits it between several agents: large work with independent parts that is already clearly specified",
	contracts.FlowPlan: "write a plan for the user to approve before changing anything: vague, risky or architectural work",
}

// Pick asks which model should do task and, withFlow, how it should be worked.
// candidates must not be empty.
func Pick(ctx context.Context, ask Ask, rules, task string, candidates []Candidate, withFlow bool) (Route, error) {
	questions := map[string]Question{}
	if len(candidates) > 1 {
		questions["model"] = Question{
			Type:         "choice",
			Instructions: withRules("Which model should do this task? Match the size of the model to how hard the task is.", rules),
			Criteria:     criteria(candidates),
		}
	}
	if withFlow {
		questions["flow"] = Question{
			Type:         "choice",
			Instructions: withRules("How should this task be worked?", rules),
			Criteria:     flowCriteria,
		}
	}
	route := Route{Model: candidates[0], Confidence: 1}
	if len(questions) == 0 {
		return route, nil
	}
	answers, err := ask(ctx, "Task:\n"+contextstore.ClipMiddle(strings.TrimSpace(task), taskClip), questions)
	if err != nil {
		return Route{}, err
	}
	if a, ok := answers["model"]; ok {
		route.Model, route.Confidence = find(candidates, a.Choice), a.Confidence
	}
	if a, ok := answers["flow"]; ok {
		route.Flow, route.FlowConfidence = a.Choice, a.Confidence
	}
	return route, nil
}

// ElectDesigners asks which n models should design task as a panel. The
// decision model answers one question per seat (designer_1..designer_n), but
// its answers are not trusted: collisions and missing answers are filled in
// candidate order, so the seats are always distinct and there are always
// min(n, len(candidates)) of them. With fewer than two candidates, or fewer
// than two seats asked for, there is nothing to choose between, so nobody is
// asked. Confidence is the average over every seat asked for, counting a
// duplicate answer as the confidence it was given.
func ElectDesigners(ctx context.Context, ask Ask, rules, task string, candidates []Candidate, n int) ([]Candidate, float64, error) {
	if n > len(candidates) {
		n = len(candidates)
	}
	if len(candidates) <= 1 || n <= 1 {
		return slices.Clone(candidates[:max(n, 0)]), 1, nil
	}
	criteria := criteria(candidates)
	questions := make(map[string]Question, n)
	for i := 0; i < n; i++ {
		questions[fmt.Sprintf("designer_%d", i+1)] = Question{
			Type:         "choice",
			Instructions: withRules(fmt.Sprintf("Which model should be designer %d of %d on this design panel? Give the panel a spread of strengths and viewpoints.", i+1, n), rules),
			Criteria:     criteria,
		}
	}
	answers, err := ask(ctx, "Task:\n"+contextstore.ClipMiddle(strings.TrimSpace(task), taskClip), questions)
	if err != nil {
		return nil, 0, err
	}
	var seats []Candidate
	seen := map[string]bool{}
	confidence := 0.0
	for i := 0; i < n; i++ {
		confidence += answers[fmt.Sprintf("designer_%d", i+1)].Confidence
	}
	for i := 0; i < n; i++ {
		a, ok := answers[fmt.Sprintf("designer_%d", i+1)]
		if !ok {
			continue
		}
		choice := find(candidates, a.Choice)
		if seen[choice.label()] {
			continue
		}
		seen[choice.label()] = true
		seats = append(seats, choice)
	}
	for _, c := range candidates {
		if len(seats) == n || seen[c.label()] {
			continue
		}
		seen[c.label()] = true
		seats = append(seats, c)
	}
	return seats, confidence / float64(n), nil
}

// rateLimit matches how harnesses say a subscription or key is spent. It must
// not match the daemon's own "check its auth or quota" for a silent exit.
var rateLimit = regexp.MustCompile(`(?i)rate.?limit|usage limit|session limit|weekly limit|hit your .{0,20}limit|limit reached|too many requests|\b429\b|quota (?:exceeded|exhausted)|exceeded .{0,30}quota|out of (?:quota|credits)|insufficient (?:quota|credits|balance|funds)|credit balance`)

// RateLimited reports whether a failure's output says the model's quota is
// spent, so trying it again cannot help.
func RateLimited(output string) bool { return rateLimit.MatchString(output) }

// Failure is one failed run.
type Failure struct {
	Task    string
	Output  string // the end of what the harness said, error included
	Harness contracts.Harness
	Model   string
}

// Recovery is what to do about a Failure. Model is set when Action is switch.
type Recovery struct {
	Action     string
	Model      Candidate
	Confidence float64
	// Fallback is set when the decision model could not be asked and a rule
	// decided; it holds why.
	Fallback error
}

// Recover decides what to do about a failed run. candidates are the models
// usable right now, the failed one included or not. Whatever the model says, a
// rate limited run is never retried on the same model, and a switch lands on a
// different one — another harness when the limit is spent and there is one. With
// no decision server, only a rate limit is acted on.
func Recover(ctx context.Context, ask Ask, rules string, f Failure, candidates []Candidate) Recovery {
	limited := RateLimited(f.Output)
	failed := Label(f.Harness, f.Model)
	others := slices.DeleteFunc(slices.Clone(candidates), func(c Candidate) bool { return c.label() == failed })
	if limited {
		// A subscription limit usually covers the whole harness.
		elsewhere := slices.DeleteFunc(slices.Clone(others), func(c Candidate) bool { return c.Harness == f.Harness })
		if len(elsewhere) > 0 {
			others = elsewhere
		}
	}

	actions := map[string]string{
		contracts.RecoverResume: "try the same model again: a passing error such as an overloaded service, a network failure, a timeout or a crashed process",
		contracts.RecoverSwitch: "carry on with a different model: this one is rate limited, out of quota or credits, or not available",
		contracts.RecoverStop:   "leave it to the user: a person has to act, such as signing in, granting a permission or fixing the request",
	}
	if limited {
		delete(actions, contracts.RecoverResume)
	}
	if len(others) == 0 {
		delete(actions, contracts.RecoverSwitch)
		if limited {
			return Recovery{Action: contracts.RecoverStop, Confidence: 1}
		}
	}

	questions := map[string]Question{"action": {
		Type:         "choice",
		Instructions: withRules("A coding agent's run failed. What should happen next?", rules),
		Criteria:     actions,
	}}
	if len(others) > 1 {
		questions["model"] = Question{
			Type:         "choice",
			Instructions: withRules("If another model takes over, which one should it be?", rules),
			Criteria:     criteria(others),
		}
	}
	// The error is at the end of the output, so the end is what is kept.
	output := strings.TrimSpace(f.Output)
	if len(output) > 1500 {
		output = strings.ToValidUTF8(output[len(output)-1500:], "")
	}
	state := fmt.Sprintf("The run on %s failed with:\n%s\n\nIts task:\n%s", failed, output, contextstore.ClipMiddle(f.Task, 1000))
	answers, err := ask(ctx, state, questions)
	if err != nil {
		if limited {
			return Recovery{Action: contracts.RecoverSwitch, Model: others[0], Fallback: err}
		}
		return Recovery{Action: contracts.RecoverStop, Fallback: err}
	}
	out := Recovery{Action: answers["action"].Choice, Confidence: answers["action"].Confidence}
	if out.Action == contracts.RecoverSwitch {
		out.Model = others[0]
		if a, ok := answers["model"]; ok {
			out.Model = find(others, a.Choice)
		}
	}
	return out
}

func withRules(question, rules string) string {
	if rules = strings.TrimSpace(rules); rules == "" {
		return question
	}
	return question + "\nFollow the user's rules:\n" + rules
}

func criteria(candidates []Candidate) map[string]string {
	out := make(map[string]string, len(candidates))
	for _, c := range candidates {
		var parts []string
		for _, p := range []string{c.Note, c.Status} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		out[c.label()] = strings.Join(parts, ". ")
		if out[c.label()] == "" {
			out[c.label()] = c.label()
		}
	}
	return out
}

func find(candidates []Candidate, label string) Candidate {
	i := slices.IndexFunc(candidates, func(c Candidate) bool { return c.label() == label })
	return candidates[max(i, 0)]
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// A change this big is worth a second look whatever it touches.
const (
	reviewFiles = 8
	reviewLines = 300
)

// risky matches paths where a small mistake is expensive.
var risky = regexp.MustCompile(`(?i)auth|secur|secret|credential|password|token|crypt|payment|billing|migrat|permission`)

// ReviewReason says why a turn's changes deserve a review, or "" when they do
// not. It reads the diff, not the request: what was done is better evidence
// than what was asked, so no model is consulted.
func ReviewReason(files []string, changedLines int) string {
	code := slices.DeleteFunc(slices.Clone(files), func(f string) bool { return strings.HasSuffix(f, ".md") })
	if len(code) == 0 {
		return ""
	}
	if i := slices.IndexFunc(code, risky.MatchString); i >= 0 {
		return "it changes " + code[i]
	}
	if len(code) >= reviewFiles || changedLines >= reviewLines {
		return fmt.Sprintf("it changes %d files and %d lines", len(files), changedLines)
	}
	return ""
}
