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
	// critical is the used share at which a model is nearly out: it gives way
	// to a model with comfortable headroom, when one exists.
	critical = 95.0
	// low is the used share at which a window is running low. It changes no
	// pick by itself; it is what the decision model is told, and the line a
	// model must be under to count as the comfortable alternative.
	low = 80.0
	// resetGrace spares a model whose binding window resets this soon: it is
	// about to refill, so it is not meaningfully worse than one with headroom
	// on a window that resets tomorrow. A nearly-out model is spared the
	// drop outright; a spent one is demoted to nearly-out, so it still gives
	// way to a comfortable alternative but is kept when there is none.
	resetGrace = 15 * time.Minute
	// quotaTieBreak is told to the decision model wherever it chooses between
	// models, so picking and recovery weigh remaining quota the same way.
	quotaTieBreak = "Quota left breaks a tie between models that fit the task equally well; it never outweighs fit."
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

// Usable drops the models the user switched off, the ones whose harness is off
// or whose quota is spent, and notes how much quota the rest have used. A model
// that is nearly out gives way to one with comfortable headroom, when there is
// one: quota breaks the tie between models that fit the task, it does not
// decide alone, so the nearly-out model stays when every alternative is nearly
// out too, reports no quota to compare against, or its window resets within
// the grace. A harness that reports no quota is assumed to have some, but
// unknown is not comfortable: it never evicts a nearly-out model.
func Usable(models []contracts.AutopilotModel, enabled func(contracts.Harness) bool, limits []contracts.HarnessLimits, now time.Time) []Candidate {
	type scored struct {
		candidate Candidate
		nearlyOut bool
	}
	var kept []scored
	comfortable := false
	for _, m := range models {
		if m.Disabled || !enabled(m.Harness) {
			continue
		}
		status, spent, nearlyOut, fresh := quota(m, limits, now)
		if spent {
			continue
		}
		if fresh {
			comfortable = true
		}
		kept = append(kept, scored{Candidate{AutopilotModel: m, Status: status}, nearlyOut})
	}
	var out []Candidate
	for _, s := range kept {
		if comfortable && s.nearlyOut {
			continue
		}
		if len(out) == maxOptions {
			continue
		}
		if !slices.ContainsFunc(out, func(o Candidate) bool { return o.label() == s.candidate.label() }) {
			out = append(out, s.candidate)
		}
	}
	return out
}

// quota reads the windows that apply to one model: its status text, whether
// it is spent (>= full) or nearly out (>= critical), and whether it has
// reported comfortable headroom. Usage credits, where an account has them,
// carry a model past a plan window at every threshold, so credits bind only
// once the plan window is spent or nearly out; before that the plan's share
// decides. A snapshot older than a reset may still show the old share:
// a window whose reset time is at or before now has already refilled, so its
// share is zero whatever the snapshot says.
func quota(m contracts.AutopilotModel, limits []contracts.HarnessLimits, now time.Time) (status string, spent, nearlyOut, fresh bool) {
	type seen struct {
		w     contracts.LimitWindow
		share float64 // after post-reset zeroing
	}
	var windows []seen
	var plan, credits float64
	hasPlan, hasCredits := false, false
	var planResetsAt, res time.Time
	planAt, creditsAt := -1, -1 // index of the window carrying the binding share
	for _, l := range limits {
		if l.Harness != m.Harness {
			continue
		}
		for _, w := range l.Windows {
			if w.ID == "weekly_opus" && !strings.Contains(strings.ToLower(m.Model), "opus") {
				continue
			}
			share := w.UsedPercent
			if !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) {
				share = 0
			}
			windows = append(windows, seen{w, share})
			if w.ID == "extra_usage" {
				hasCredits = true
				if share > credits {
					credits, res, creditsAt = share, w.ResetsAt, len(windows)-1
				}
			} else {
				hasPlan = true
				if share > plan {
					plan, planResetsAt, planAt = share, w.ResetsAt, len(windows)-1
				}
			}
		}
	}
	// bindAt reads the used share that binds at a threshold: credits carry
	// the model past a plan window once the plan is at or over it, so below
	// that the plan's share binds and at or over it the credits' does.
	bindAt := func(threshold float64) (share float64, ok bool) {
		switch {
		case hasCredits && (!hasPlan || plan >= threshold):
			return credits, true
		case hasPlan:
			return plan, true
		default:
			return 0, false
		}
	}
	bind := func(threshold float64) bool {
		share, ok := bindAt(threshold)
		return ok && share >= threshold
	}
	// The binding window for the low tier: its share words the cue, its
	// reset drives the grace. (At the spent/nearly-out tiers the binding
	// window is the same one only when the plan is over those lines too;
	// where it is not, the credits are simply not the binding share yet.)
	lowShare, _ := bindAt(low)
	lowBindCredits := hasCredits && (!hasPlan || plan >= low)
	resetsAt := planResetsAt
	if lowBindCredits {
		resetsAt = res
	}
	inGrace := !resetsAt.IsZero() && !resetsAt.After(now.Add(resetGrace))
	spent = bind(full)
	nearlyOut = !spent && bind(critical)
	if inGrace {
		if spent {
			// About to refill: demote spent to nearly-out, so it still
			// gives way to a comfortable alternative but survives when
			// there is none instead of leaving nothing to offer.
			spent, nearlyOut = false, true
		} else if nearlyOut {
			nearlyOut = false
		}
	}
	// Unknown is not comfortable: a harness that reports no window may be
	// spent for all anyone knows, so it never evicts a nearly-out model.
	// Comfortable requires a reported binding share under low.
	fresh = (hasPlan || hasCredits) && !bind(low)
	bindingAt := planAt
	if lowBindCredits {
		bindingAt = creditsAt
	}
	var used []string
	for i, s := range windows {
		cue := ""
		if i == bindingAt && !inGrace {
			// The cue rides the binding window only, once per model, and
			// is worded from the low tier's binding share — the same
			// share fresh judges — so a credits-carried plan window
			// does not read running low while the model counts as
			// comfortable, and a healthy window never reads nearly out
			// because a sibling window binds. The grace drops the cue
			// too: the model is being kept, so it must not read nearly
			// out, but its window's reset time stays.
			switch {
			case lowShare >= critical:
				cue = ", nearly out"
			case lowShare >= low:
				cue = ", running low"
			}
		}
		used = append(used, fmt.Sprintf("%s quota %.0f%% left%s", s.w.Label, 100-s.share, cue))
		if !s.w.ResetsAt.IsZero() && s.w.ResetsAt.After(now) {
			used[len(used)-1] += ", resets " + s.w.ResetsAt.Format("Mon 15:04")
		}
	}
	return strings.Join(used, ", "), spent, nearlyOut, fresh
}

// Workflow is a saved workflow a request may be handed to. About says what it
// does, for the decision model. Start runs it on a thread; an error means it did
// not get going and the thread should work the request itself.
type Workflow struct {
	Name  string
	About string
	Start func(ctx context.Context, threadID contracts.ThreadID, task string) error
}

// Extra says what Pick decides besides the model.
type Extra struct {
	// Flow asks how the request should be worked.
	Flow bool
	// Subthreads asks whether it should be split into subthreads.
	Subthreads bool
	// Workflows offers these saved workflows for the request.
	Workflows []Workflow
}

// Route is who should take a piece of work. Flow is empty, Split is nil and
// Workflow is nil when they were not asked for; a nil Workflow also means none
// fits.
type Route struct {
	Flow               string
	FlowConfidence     float64
	Model              Candidate
	Confidence         float64
	Split              *bool
	SplitConfidence    float64
	Workflow           *Workflow
	WorkflowConfidence float64
}

const (
	splitYes = "split"
	splitNo  = "keep"
	// noWorkflow is the choice that leaves a request in its thread.
	noWorkflow = "none"
)

var splitCriteria = map[string]string{
	splitYes: "several parts that could each ship as their own pull request: each reviewed, tested and merged on its own, without waiting on the rest",
	splitNo:  "one pull request: a single change, parts that depend on each other, or a request that changes nothing",
}

var flowCriteria = map[string]string{
	contracts.FlowSolo: "one agent does it directly: a question, a small change, or one well-scoped task whose steps depend on each other",
	contracts.FlowTeam: "a lead splits it between several agents working in parallel: clearly specified work with two or more independent parts, whatever its size",
	contracts.FlowPlan: "write a plan for the user to approve before changing anything: vague, risky or architectural work",
}

// Pick asks which model should do task, and whatever else extra asks for.
// candidates must not be empty.
func Pick(ctx context.Context, ask Ask, rules, task string, candidates []Candidate, extra Extra) (Route, error) {
	questions := map[string]Question{}
	if len(candidates) > 1 {
		questions["model"] = Question{
			Type:         "choice",
			Instructions: withRules("Which model should do this task? Match the size of the model to how hard the task is. "+quotaTieBreak, rules),
			Criteria:     criteria(candidates),
		}
	}
	if extra.Flow {
		questions["flow"] = Question{
			Type:         "choice",
			Instructions: withRules("How should this task be worked?", rules),
			Criteria:     flowCriteria,
		}
	}
	if extra.Subthreads {
		questions["subthreads"] = Question{
			Type:         "choice",
			Instructions: withRules("Should this task be split into subthreads, separate threads that each open their own pull request?", rules),
			Criteria:     splitCriteria,
		}
	}
	workflows := map[string]Workflow{}
	if len(extra.Workflows) > 0 {
		choices := map[string]string{noWorkflow: "no saved workflow: work the request in this thread, the right answer unless one clearly calls for a workflow's stages"}
		for _, w := range extra.Workflows {
			if _, taken := choices[w.Name]; taken || len(choices) == maxOptions {
				continue
			}
			choices[w.Name], workflows[w.Name] = w.About, w
		}
		questions["workflow"] = Question{
			Type:         "choice",
			Instructions: withRules("Does this task need one of the saved multi-stage workflows?", rules),
			Criteria:     choices,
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
	if a, ok := answers["subthreads"]; ok {
		split := a.Choice == splitYes
		route.Split, route.SplitConfidence = &split, a.Confidence
	}
	if a, ok := answers["workflow"]; ok {
		if w, ok := workflows[a.Choice]; ok {
			route.Workflow, route.WorkflowConfidence = &w, a.Confidence
		}
	}
	return route, nil
}

// CompactState is what a turn's compaction decision is made from: how much
// conversation the thread has, and how much of it the bounded digest carries.
type CompactState struct {
	// Runtime is the label of the harness and model the turn will run on.
	Runtime string
	// Turns and Messages count the conversation before this turn.
	Turns, Messages int
	// Full is the session's size in characters, tool output included; Digest is the size of
	// the bounded digest the turn would run from instead of the session.
	Full, Digest int
}

// CompactDecision says what a turn does with the thread's session.
type CompactDecision struct {
	// Digest is true when the turn runs from the bounded digest instead of
	// resuming — or writing out — the session holding the whole conversation.
	Digest     bool
	Confidence float64
}

var compactCriteria = map[string]string{
	contracts.CompactKeep:   "resume the session: the conversation is short, or its older turns still matter and are worth the context they cost",
	contracts.CompactDigest: "run from the digest: the conversation is long, its older turns cost more than they're worth in context and price, and the recent turns carry what matters",
}

// Compact asks whether this turn should resume the session holding the whole
// conversation or run from the bounded digest instead.
func Compact(ctx context.Context, ask Ask, rules string, s CompactState) (CompactDecision, error) {
	state := fmt.Sprintf(
		"A turn is about to run on %s. The thread's conversation before it: %d turns, %d messages, %d characters with their tool output, held by the harness session the turn would resume. A bounded digest — the newest messages, older ones shortened, no tool output — would carry %d characters instead.",
		s.Runtime, s.Turns, s.Messages, s.Full, s.Digest)
	answers, err := ask(ctx, state, map[string]Question{"compact": {
		Type:         "choice",
		Instructions: withRules("Should this turn resume the session, or run from the digest of the conversation?", rules),
		Criteria:     compactCriteria,
	}})
	if err != nil {
		return CompactDecision{}, err
	}
	a := answers["compact"]
	return CompactDecision{Digest: a.Choice == contracts.CompactDigest, Confidence: a.Confidence}, nil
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
			Instructions: withRules("If another model takes over, which one should it be? "+quotaTieBreak, rules),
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

// Change is what one finished turn did to its worktree.
type Change struct {
	Task  string
	Files []string
	Lines int // added plus deleted
}

// code is the changed files without the documents.
func (c Change) code() []string {
	return slices.DeleteFunc(slices.Clone(c.Files), func(f string) bool { return strings.HasSuffix(f, ".md") })
}

// maxListed bounds the paths the decision model reads.
const maxListed = 40

// ReviewDecision is whether a change gets a review.
type ReviewDecision struct {
	Review     bool
	Reason     string // the rule's reason, "" when it saw none
	Confidence float64
	// Fallback is set when the decision model could not be asked and
	// ReviewReason decided; it holds why.
	Fallback error
}

// Review decides whether a finished change gets a code review. What ReviewReason
// sees is put to the model as evidence, and decides when there is no answer. A
// change to documents alone is never asked about.
func Review(ctx context.Context, ask Ask, rules string, c Change) ReviewDecision {
	if len(c.code()) == 0 {
		return ReviewDecision{Confidence: 1}
	}
	reason := ReviewReason(c.Files, c.Lines)
	var state strings.Builder
	fmt.Fprintf(&state, "Task:\n%s\n\nWhat changed: %d files, %d lines", contextstore.ClipMiddle(strings.TrimSpace(c.Task), 1000), len(c.Files), c.Lines)
	for _, f := range c.Files[:min(len(c.Files), maxListed)] {
		state.WriteString("\n- " + f)
	}
	if reason != "" {
		state.WriteString("\nWorth noting: " + reason + ".")
	}
	answers, err := ask(ctx, state.String(), map[string]Question{"review": {
		Type:         "choice",
		Instructions: withRules("A coding agent finished this work. Should its changes get a code review?", rules),
		Criteria: map[string]string{
			contracts.ReviewStart: "start a review: the change adds or alters behaviour, is large, or touches something sensitive where a mistake is expensive",
			contracts.ReviewSkip:  "no review: a small, low-risk change such as a typo, a label, styling, a version bump or only tests",
		},
	}})
	if err != nil {
		return ReviewDecision{Review: reason != "", Reason: reason, Fallback: err}
	}
	a := answers["review"]
	return ReviewDecision{Review: a.Choice == contracts.ReviewStart, Reason: reason, Confidence: a.Confidence}
}

// ReviewReason says why a turn's changes deserve a review, or "" when they do
// not. It reads the diff, not the request: what was done is better evidence
// than what was asked.
func ReviewReason(files []string, changedLines int) string {
	code := Change{Files: files}.code()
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

// Decide answers a workflow's decision point: which of options (name to
// meaning) the work so far calls for under the user's rule. state is what the
// decision model reads: the task and the work before the decision.
func Decide(ctx context.Context, ask Ask, rules, rule, state string, options map[string]string) (Answer, error) {
	instructions := "A coding workflow has reached a decision point. Decide by this rule:\n" + strings.TrimSpace(rule)
	answers, err := ask(ctx, state, map[string]Question{"decision": {
		Type:         "choice",
		Instructions: withRules(instructions, rules),
		Criteria:     options,
	}})
	if err != nil {
		return Answer{}, err
	}
	return answers["decision"], nil
}
