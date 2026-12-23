package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/autopilot"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// This file is the experimental Autopilot: it asks a decision model who should
// take a turn or a task and what to do about a failed run, records every answer
// in the thread, and — only when the mode is on — applies it. Everything here
// is a no-op while the mode is off, and nothing here fails a turn: a decision
// that cannot be made leaves the thread's own settings in charge.

const (
	// maxRecoveries bounds how often one run is retried or moved.
	maxRecoveries = 2
	// quotaTimeout bounds the quota read a decision waits for.
	quotaTimeout = 5 * time.Second
	// historyTTL is how long the per-model run history is reused: reading it
	// walks every thread.
	historyTTL = 5 * time.Minute
)

// autopilotState is what the runner keeps between decisions.
type autopilotState struct {
	mu sync.Mutex
	// moved holds the runtime a lead was switched to, for the rest of its turn.
	moved map[movedKey]contracts.LeadRuntime
	// compacted holds the threads whose current turn runs from the history
	// digest instead of the session holding the whole conversation.
	compacted map[contracts.ThreadID]bool
	// split holds, for the rest of a turn, whether Autopilot decided it should
	// be split into subthreads. A thread with no entry was not asked about.
	split   map[contracts.ThreadID]bool
	history []modelHistory
	readAt  time.Time
}

type movedKey struct {
	thread contracts.ThreadID
	agent  contracts.AgentID
}

type modelHistory struct {
	harness          contracts.Harness
	model            string
	runs, successful int
}

// autopilotConfig is the environment's Autopilot setup, and whether it acts on
// this thread: on in shadow or on mode, and the thread has not opted out.
func (r *Runner) autopilotConfig(ctx context.Context, threadID contracts.ThreadID) (contracts.AutopilotConfig, bool) {
	if r.settings == nil || r.engine == nil {
		return contracts.AutopilotConfig{}, false
	}
	cfg := r.settings.Autopilot()
	if cfg.Mode != contracts.AutopilotShadow && cfg.Mode != contracts.AutopilotOn {
		return cfg, false
	}
	if st, err := r.engine.State(ctx, threadID); err == nil && st.AutopilotOff {
		return cfg, false
	}
	return cfg, true
}

func askFor(cfg contracts.AutopilotConfig) autopilot.Ask {
	return autopilot.Client{Endpoint: cfg.Endpoint, Model: cfg.DecisionModel}.Ask
}

// withThreadModels bends cfg to the thread's own Autopilot models when it set
// any. Only what Autopilot may pick is the thread's to change; the mode, rules
// and decision server stay with the environment.
func (r *Runner) withThreadModels(ctx context.Context, threadID contracts.ThreadID, cfg contracts.AutopilotConfig) contracts.AutopilotConfig {
	st, err := r.engine.State(ctx, threadID)
	if err != nil || len(st.AutopilotModels) == 0 {
		return cfg
	}
	cfg.Models = st.AutopilotModels
	return cfg
}

// candidates are the configured models that can take work now, each carrying
// its quota and how its earlier runs went.
func (r *Runner) candidates(ctx context.Context, cfg contracts.AutopilotConfig, freshQuota bool) []autopilot.Candidate {
	var limits []contracts.HarnessLimits
	if r.limits != nil {
		quotaCtx, cancel := context.WithTimeout(ctx, quotaTimeout)
		limits = r.limits.Get(quotaCtx, freshQuota)
		cancel()
	}
	out := autopilot.Usable(cfg.Models, r.harnessAllowed, limits, r.clock())
	history := r.modelHistory(ctx)
	for i := range out {
		runs, successful := 0, 0
		for _, h := range history {
			// Harnesses report full model names ("claude-haiku-…") for the
			// short ones a user configures ("haiku").
			if h.harness == out[i].Harness && out[i].Model != "" && strings.Contains(h.model, out[i].Model) {
				runs, successful = runs+h.runs, successful+h.successful
			}
		}
		if runs < 5 {
			continue
		}
		note := fmt.Sprintf("%d%% of %d earlier tasks succeeded", successful*100/runs, runs)
		if out[i].Status != "" {
			note = out[i].Status + ", " + note
		}
		out[i].Status = note
	}
	return out
}

func (r *Runner) modelHistory(ctx context.Context) []modelHistory {
	r.pilot.mu.Lock()
	defer r.pilot.mu.Unlock()
	if !r.pilot.readAt.IsZero() && r.clock().Sub(r.pilot.readAt) < historyTTL {
		return r.pilot.history
	}
	stats, err := r.engine.ModelStats(ctx, domain.HarnessScope{})
	if err != nil {
		return r.pilot.history
	}
	history := make([]modelHistory, 0, len(stats))
	for _, s := range stats {
		history = append(history, modelHistory{harness: s.Harness, model: s.Model, runs: s.Subagents, successful: s.Resolved})
	}
	r.pilot.history, r.pilot.readAt = history, r.clock()
	return history
}

// autopilotNote records a decision in the thread's transcript.
func (r *Runner) autopilotNote(ctx context.Context, threadID contracts.ThreadID, d contracts.AutopilotDecision, text string) {
	err := r.engine.Dispatch(context.WithoutCancel(ctx), contracts.Command{
		ID:       r.nextID(),
		Type:     contracts.CmdMessageAppend,
		ThreadID: threadID,
		Message: &contracts.MessageSent{
			MessageID: fmt.Sprintf("autopilot-%d-%s", r.clock().UnixNano(), r.nextID()),
			Author:    contracts.AuthorAutopilot,
			Text:      text,
			Autopilot: &d,
		},
	})
	r.auditLog("autopilot.decision", map[string]any{"threadId": string(threadID), "text": text, "error": errString(err)})
}

func sure(confidence float64) string {
	return fmt.Sprintf("%.0f%% sure", confidence*100)
}

// routeTurn picks the flow and model of a thread's first turn. An applied pick
// is then the thread's runtime, and later turns run on it without a new pick.
// When that runtime fails, recovery (recoverRun) switches it and writes the
// switch into the thread's runtime, so the next turn starts on the new model.
// Shadow mode still records what it would pick on every turn. Threads in a
// mode picked for a purpose (plan, design, a council) are left alone; a review
// thread is always a solo interview, so only its reviewer's runtime is picked.
// It reports whether a workflow took the request, which ends the turn.
func (r *Runner) routeTurn(ctx context.Context, threadID contracts.ThreadID, message string, images bool) bool {
	cfg, ok := r.autopilotConfig(ctx, threadID)
	if !ok {
		return false
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st.Designing() || st.Planning() || st.LeadCount() > 1 {
		return false
	}
	review := st.Interview || st.ReviewURL != ""
	if len(st.AutopilotModels) > 0 {
		cfg.Models = st.AutopilotModels
	}
	apply := cfg.Mode == contracts.AutopilotOn
	first := st.Turn <= 1
	// A later turn keeps the thread's runtime: the first pick, the user's
	// overrule, and the switch recovery wrote into it all stand.
	if apply && !first {
		return false
	}
	// A subthread, pipeline stage or workflow stage already has the shape its
	// creator chose. A review is solo by construction, so only its model is asked.
	var extra autopilot.Extra
	extra.Flow = !review && first && st.ParentThreadID == "" && st.PipelineFrom == "" && st.WorkflowFrom == ""
	if extra.Flow {
		extra.Subthreads = st.PeerMailbox && len(st.Subthreads) < contracts.MaxSubthreads
		// A workflow takes the request as text and runs it once.
		if r.workflows != nil && st.WorkflowRun == "" && !st.Ralph && !images {
			extra.Workflows = r.workflows()
		}
	}

	decision := contracts.AutopilotDecision{Kind: contracts.DecisionRoute}
	candidates := r.candidates(ctx, cfg, false)
	if len(candidates) == 0 {
		r.autopilotNote(ctx, threadID, decision, "Autopilot made no pick: every model it may use is off or out of quota.")
		return false
	}
	route, err := autopilot.Pick(ctx, askFor(cfg), cfg.Rules, message, candidates, extra)
	if err != nil {
		if ctx.Err() == nil {
			r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot made no pick, so the thread's own settings apply: %v", err))
		}
		return false
	}

	if w := route.Workflow; w != nil {
		picked := contracts.AutopilotDecision{Kind: contracts.DecisionRoute, Workflow: w.Name, Confidence: route.WorkflowConfidence}
		what := fmt.Sprintf("the workflow %q (%s)", w.Name, sure(route.WorkflowConfidence))
		if !apply {
			r.autopilotNote(ctx, threadID, picked, "Autopilot (shadow) would start "+what+". Nothing changed.")
			return false
		}
		err := w.Start(context.WithoutCancel(ctx), threadID, message)
		if err == nil {
			picked.Applied = true
			r.autopilotNote(ctx, threadID, picked, "Autopilot started "+what+".")
			r.handOff(ctx, threadID, message)
			return true
		}
		r.autopilotNote(ctx, threadID, picked, fmt.Sprintf("Autopilot picked %s but could not start it, so this thread works the request: %v", what, err))
	}

	rt := contracts.LeadRuntime{Harness: route.Model.Harness, Model: route.Model.Model}
	decision.Harness, decision.Model, decision.Confidence = rt.Harness, rt.Model, route.Confidence

	var pick string
	if review {
		decision.Flow = contracts.FlowSolo
		pick = fmt.Sprintf("%s (%s) for this review", autopilot.Label(rt.Harness, rt.Model), sure(route.Confidence))
	} else {
		decision.Flow = route.Flow
		pick = fmt.Sprintf("%s (%s)", autopilot.Label(rt.Harness, rt.Model), sure(route.Confidence))
		if route.Flow != "" {
			how := map[string]string{contracts.FlowSolo: "solo", contracts.FlowTeam: "a team", contracts.FlowPlan: "plan first"}[route.Flow]
			pick = fmt.Sprintf("%s (%s) on %s", how, sure(route.FlowConfidence), pick)
		}
		// A plan changes nothing, so there is nothing to split yet.
		if route.Split != nil && route.Flow != contracts.FlowPlan {
			decision.Subthreads = route.Split
			how := "without subthreads"
			if *route.Split {
				how = "split into subthreads"
			}
			pick += fmt.Sprintf(", %s (%s)", how, sure(route.SplitConfidence))
		}
	}
	if !apply {
		r.autopilotNote(ctx, threadID, decision, "Autopilot (shadow) would pick "+pick+". Nothing changed.")
		return false
	}

	var commands []contracts.Command
	if review {
		commands = []contracts.Command{{Type: contracts.CmdSoloRuntimeSet, SoloRuntime: &contracts.SoloRuntimeSet{Runtime: rt}}}
	} else {
		flow := route.Flow
		if flow == "" {
			flow = contracts.FlowTeam
			if st.Solo() {
				flow = contracts.FlowSolo
			}
		}
		switch flow {
		case contracts.FlowSolo:
			commands = []contracts.Command{{Type: contracts.CmdSoloRuntimeSet, SoloRuntime: &contracts.SoloRuntimeSet{Runtime: rt}}}
		case contracts.FlowPlan:
			commands = []contracts.Command{{Type: contracts.CmdPlanRuntimeSet, PlanRuntime: &contracts.PlanRuntimeSet{Runtimes: []contracts.LeadRuntime{rt}}}}
		default:
			if st.Solo() {
				commands = append(commands, contracts.Command{Type: contracts.CmdSoloRuntimeSet, SoloRuntime: &contracts.SoloRuntimeSet{}})
			}
			commands = append(commands, contracts.Command{Type: contracts.CmdLeadRuntimeSet, LeadRuntime: &contracts.LeadRuntimeSet{Runtime: rt}})
		}
	}
	for _, cmd := range commands {
		cmd.ID, cmd.ThreadID = r.nextID(), threadID
		if err := r.engine.Dispatch(ctx, cmd); err != nil {
			r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot picked %s but could not apply it: %v", pick, err))
			return false
		}
	}
	if decision.Subthreads != nil {
		r.setSplit(threadID, *decision.Subthreads)
	}
	decision.Applied = true
	r.autopilotNote(ctx, threadID, decision, "Autopilot picked "+pick+".")
	return false
}

// handOff closes a turn a workflow took. No agent works it, but a turn ends
// when its lead does, so the lead is recorded as done.
func (r *Runner) handOff(ctx context.Context, threadID contracts.ThreadID, message string) {
	id := leadAgentID(0)
	if err := r.Dispatch(ctx, threadID, []contracts.DispatchTask{{
		AgentID: id, Name: leadName(0), Role: contracts.RoleOrchestrator, Task: message,
	}}); err != nil {
		return
	}
	r.setStatus(ctx, threadID, id, contracts.AgentRunning, "")
	r.setStatus(ctx, threadID, id, contracts.AgentSucceeded, "")
}

func (r *Runner) setSplit(threadID contracts.ThreadID, split bool) {
	r.pilot.mu.Lock()
	defer r.pilot.mu.Unlock()
	if r.pilot.split == nil {
		r.pilot.split = map[contracts.ThreadID]bool{}
	}
	r.pilot.split[threadID] = split
}

// subthreadChoice is what a turn's prompt says about subthreads: whether to
// offer them, and whether Autopilot decided the request should be split.
// Autopilot deciding against it withholds the offer.
func (r *Runner) subthreadChoice(threadID contracts.ThreadID, state *domain.ThreadState) (offered, split bool) {
	offered = subthreadsOffered(state)
	r.pilot.mu.Lock()
	defer r.pilot.mu.Unlock()
	decided, ok := r.pilot.split[threadID]
	if ok && !decided {
		return false, false
	}
	return offered, offered && decided
}

// electDesigners seats the panel for a collaborative design turn: Autopilot
// picks count distinct models to propose and debate designs, and the picks
// apply only in on mode. It returns nil — the thread's own designer draws
// alone, exactly as a singular design turn — whenever Autopilot is off, in
// shadow, errored, or has fewer than two models to seat. Every enabled case
// leaves a note in the transcript saying what happened.
func (r *Runner) electDesigners(ctx context.Context, threadID contracts.ThreadID, task string, count int) []contracts.LeadRuntime {
	cfg, ok := r.autopilotConfig(ctx, threadID)
	if !ok {
		return nil
	}
	cfg = r.withThreadModels(ctx, threadID, cfg)
	decision := contracts.AutopilotDecision{Kind: contracts.DecisionDesign}
	seated := func(seats []autopilot.Candidate, confidence float64) []contracts.LeadRuntime {
		labels := make([]string, len(seats))
		out := make([]contracts.LeadRuntime, len(seats))
		for i, c := range seats {
			rt := contracts.LeadRuntime{Harness: c.Harness, Model: c.Model}
			labels[i] = autopilot.Label(rt.Harness, rt.Model)
			out[i] = rt
			decision.Models = append(decision.Models, contracts.AutopilotModel{Harness: rt.Harness, Model: rt.Model})
		}
		decision.Confidence = confidence
		if len(seats) < 2 {
			// A panel needs at least two voices. One usable model is not an
			// election: the thread's own designer draws alone, and the note
			// says so rather than pretending a panel was seated.
			what := "no usable designer"
			if len(seats) == 1 {
				what = "only 1 usable designer (" + labels[0] + ")"
			}
			if cfg.Mode == contracts.AutopilotShadow {
				r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot (shadow) could seat %s for a panel of %d. Nothing changed; the thread's own designer draws alone.", what, count))
			} else {
				r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot could seat %s for a panel of %d, so the thread's own designer draws alone.", what, count))
			}
			return nil
		}
		pick := fmt.Sprintf("%d designers: %s (%s)", len(seats), strings.Join(labels, ", "), sure(confidence))
		if len(seats) < count {
			pick += fmt.Sprintf(", fewer than the %d asked for", count)
		}
		if cfg.Mode == contracts.AutopilotShadow {
			r.autopilotNote(ctx, threadID, decision, "Autopilot (shadow) would elect "+pick+". Nothing changed.")
			return nil
		}
		decision.Applied = true
		r.autopilotNote(ctx, threadID, decision, "Autopilot elected "+pick+".")
		return out
	}
	candidates := r.candidates(ctx, cfg, false)
	if len(candidates) == 0 {
		r.autopilotNote(ctx, threadID, decision, "Autopilot made no pick: every model it may use is off or out of quota. The thread's designer draws alone.")
		return nil
	}
	seats, confidence, err := autopilot.ElectDesigners(ctx, askFor(cfg), cfg.Rules, task, candidates, count)
	if err != nil {
		if ctx.Err() == nil {
			r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot could not elect designers, so the thread's designer applies: %v", err))
		}
		return nil
	}
	return seated(seats, confidence)
}

// routeTasks picks the model of each task a lead dispatched, in place, before
// the tasks are recorded. A task the user placed on a runtime, or one resuming
// a session, keeps it.
func (r *Runner) routeTasks(ctx context.Context, threadID contracts.ThreadID, tasks []contracts.DispatchTask) {
	cfg, ok := r.autopilotConfig(ctx, threadID)
	if !ok {
		return
	}
	cfg = r.withThreadModels(ctx, threadID, cfg)
	candidates := r.candidates(ctx, cfg, false)
	if len(candidates) == 0 {
		return
	}
	routes := make([]autopilot.Route, len(tasks))
	errs := make([]error, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		if t.Override || t.Resume != nil || t.Role == contracts.RoleOrchestrator {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			routes[i], errs[i] = autopilot.Pick(ctx, askFor(cfg), cfg.Rules, t.Task, candidates, autopilot.Extra{})
		}()
	}
	wg.Wait()
	for i := range tasks {
		t, route := &tasks[i], routes[i]
		if errs[i] != nil {
			r.auditLog("autopilot.error", map[string]any{"threadId": string(threadID), "task": t.Name, "error": errs[i].Error()})
			continue
		}
		if route.Model.Harness == "" {
			continue
		}
		apply := cfg.Mode == contracts.AutopilotOn
		label := autopilot.Label(route.Model.Harness, route.Model.Model)
		text := fmt.Sprintf("Autopilot put task %q on %s (%s).", t.Name, label, sure(route.Confidence))
		if apply {
			t.Harness, t.Model, t.Override = route.Model.Harness, route.Model.Model, true
		} else {
			text = fmt.Sprintf("Autopilot (shadow) would put task %q on %s (%s).", t.Name, label, sure(route.Confidence))
		}
		r.autopilotNote(ctx, threadID, contracts.AutopilotDecision{
			Kind: contracts.DecisionTask, Applied: apply, AgentID: t.AgentID,
			Harness: route.Model.Harness, Model: route.Model.Model, Confidence: route.Confidence,
		}, text)
	}
}

// compactRuleBytes is the conversation size, tool output included, past which a
// turn runs from the digest when Autopilot does not decide: about 100k tokens.
const compactRuleBytes = 400_000

// compactTurn decides, before a turn runs, whether that turn resumes the
// session holding the whole conversation or runs from the bounded history
// digest instead. Autopilot decides when it is on and answers; otherwise a size
// rule does. Neither is worth it until what the session holds beyond the last
// compaction outgrows a digest. A thread in a mode picked for a purpose (plan,
// design, review, an interview) is left alone, as routeTurn leaves it.
func (r *Runner) compactTurn(ctx context.Context, threadID contracts.ThreadID, state *domain.ThreadState, current string) {
	if state.Designing() || state.Planning() || state.Interview || state.ReviewURL != "" {
		return
	}
	prior := conversation(priorMessages(state, current))
	// A compacted turn's session began from the digest, so only the turns
	// since then count as the session's own.
	since := slices.DeleteFunc(slices.Clone(prior), func(m domain.Message) bool { return m.Turn < state.CompactedTurn })
	if len(since) == 0 {
		return
	}
	full := r.conversationBytes(threadID, since)
	if full <= historyBudget+outlineBudget {
		return
	}
	digest := len(renderHistory(prior))
	if state.CompactedTurn > 0 {
		full += digest
	}
	if r.autopilotCompacts(ctx, threadID, state, prior, full, digest) || full < compactRuleBytes || ctx.Err() != nil {
		return
	}
	r.markCompacted(threadID)
	r.autopilotNote(ctx, threadID, contracts.AutopilotDecision{Kind: contracts.DecisionCompact, Action: contracts.CompactDigest, Applied: true}, fmt.Sprintf(
		"Compacted this turn: the conversation reached about %dk tokens, so it runs from a digest of it (recent messages, older ones shortened) instead of the whole session.", full/4000))
}

// conversationBytes is how much of a session the messages' turns take: what was
// said, and the tool calls and output that went with it.
func (r *Runner) conversationBytes(threadID contracts.ThreadID, messages []domain.Message) int {
	noImage := func(contracts.ImageRef) providers.ImageInput { return providers.ImageInput{} }
	total := 0
	for _, t := range recordTurns(messages, r.logs.AllAgentEntries(threadID, leadAgentID(0)), noImage) {
		total += len(t.Prompt)
		for _, s := range t.Steps {
			total += len(s.Text)
			for _, c := range s.Calls {
				total += len(c.Command) + len(c.Path) + len(c.Detail) + len(c.Output)
			}
		}
	}
	return total
}

// autopilotCompacts puts the compaction to Autopilot. It reports whether that
// settled it: Autopilot is on and gave an answer, which is applied.
func (r *Runner) autopilotCompacts(ctx context.Context, threadID contracts.ThreadID, state *domain.ThreadState, prior []domain.Message, full, digest int) bool {
	cfg, ok := r.autopilotConfig(ctx, threadID)
	if !ok {
		return false
	}
	turns := 0
	for i, m := range prior {
		if i == 0 || m.Turn != prior[i-1].Turn {
			turns++
		}
	}
	rt := state.LeadRuntimeFor(0)
	if state.SoloRuntime != nil {
		rt = *state.SoloRuntime
	}
	d, err := autopilot.Compact(ctx, askFor(cfg), cfg.Rules, autopilot.CompactState{
		Runtime: autopilot.Label(rt.Harness, rt.Model), Turns: turns, Messages: len(prior), Full: full, Digest: digest,
	})
	decision := contracts.AutopilotDecision{Kind: contracts.DecisionCompact, Confidence: d.Confidence}
	if err != nil {
		if ctx.Err() == nil {
			r.autopilotNote(ctx, threadID, decision, fmt.Sprintf(
				"Autopilot could not decide whether to compact this turn, so its size decides: %v", err))
		}
		return false
	}
	on := cfg.Mode == contracts.AutopilotOn
	if !d.Digest {
		decision.Action = contracts.CompactKeep
		r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot kept this turn on the thread's session (%s).", sure(d.Confidence)))
		return on
	}
	decision.Action = contracts.CompactDigest
	if !on {
		r.autopilotNote(ctx, threadID, decision, fmt.Sprintf(
			"Autopilot (shadow) would compact this turn and run it from the conversation's digest (%s). Nothing changed.", sure(d.Confidence)))
		return false
	}
	decision.Applied = true
	r.markCompacted(threadID)
	r.autopilotNote(ctx, threadID, decision, fmt.Sprintf(
		"Autopilot compacted this turn (%s): it runs from the conversation's digest rather than the session holding all of it.", sure(d.Confidence)))
	return true
}

// compacted reports whether this thread's current turn runs from the digest.
func (r *Runner) compacted(threadID contracts.ThreadID) bool {
	r.pilot.mu.Lock()
	defer r.pilot.mu.Unlock()
	return r.pilot.compacted[threadID]
}

func (r *Runner) markCompacted(threadID contracts.ThreadID) {
	r.pilot.mu.Lock()
	defer r.pilot.mu.Unlock()
	if r.pilot.compacted == nil {
		r.pilot.compacted = map[contracts.ThreadID]bool{}
	}
	r.pilot.compacted[threadID] = true
}

// harnessError is a failed run together with the end of what the harness said,
// which is where it explains itself: the error alone is usually an exit status.
type harnessError struct {
	error
	output string
}

func (e *harnessError) Unwrap() error { return e.error }

// failureTail collects the part of a run's stream that can explain a failure:
// errors, stderr, and a short last message. Tool output is left out, so a file
// the agent read cannot pass for the harness's own complaint.
type failureTail struct {
	complaints []string
	last       string
}

func (t *failureTail) add(ev providers.Event) {
	if ev.Tool != nil || strings.TrimSpace(ev.Text) == "" {
		return
	}
	switch {
	case ev.Stderr || ev.Kind == contracts.LogError:
		t.complaints = append(t.complaints, clip(ev.Text, 500))
		if len(t.complaints) > 8 {
			t.complaints = t.complaints[1:]
		}
	case ev.Kind == contracts.LogText:
		t.last = ev.Text
	}
}

// wrap attaches the tail to err, marking it as a run that failed on its own. A
// nil err stays nil, and a run that was stopped is not marked: ctx is the run's
// own, so stopping one agent counts.
func (t *failureTail) wrap(ctx context.Context, err error) error {
	if err == nil || ctx.Err() != nil {
		return err
	}
	lines := t.complaints
	// A harness announces a spent quota as a short reply; a long one is work.
	if len(t.last) > 0 && len(t.last) <= 300 {
		lines = append(slices.Clone(lines), t.last)
	}
	return &harnessError{error: err, output: strings.Join(lines, "\n")}
}

// autopilotTakes reports whether a failed lead pass that did say something is
// still Autopilot's to recover: its quota is spent and it dispatched nothing, so
// keeping the pass would end the turn on the limit message.
func (r *Runner) autopilotTakes(ctx context.Context, threadID contracts.ThreadID, err error, calls []ToolCall) bool {
	var he *harnessError
	cfg, ok := r.autopilotConfig(ctx, threadID)
	return ok && cfg.Mode == contracts.AutopilotOn && len(calls) == 0 &&
		errors.As(err, &he) && autopilot.RateLimited(he.output)
}

// recoverRun asks what to do about a failed run. It reports the runtime to try
// next, or false to let the failure stand: Autopilot is off or in shadow, the
// run was stopped, the retries are spent, or the answer was to stop. failed
// lists the runtimes this run already failed on.
func (r *Runner) recoverRun(ctx context.Context, threadID contracts.ThreadID, agentID contracts.AgentID, task string, rt contracts.LeadRuntime, runErr error, failed []string) (contracts.LeadRuntime, bool) {
	var he *harnessError
	cfg, ok := r.autopilotConfig(ctx, threadID)
	if !ok || ctx.Err() != nil || !errors.As(runErr, &he) || len(failed) >= maxRecoveries {
		return rt, false
	}
	cfg = r.withThreadModels(ctx, threadID, cfg)
	candidates := slices.DeleteFunc(r.candidates(ctx, cfg, true), func(c autopilot.Candidate) bool {
		return slices.Contains(failed, autopilot.Label(c.Harness, c.Model))
	})
	f := autopilot.Failure{Task: task, Output: he.output + "\n" + he.Error(), Harness: rt.Harness, Model: rt.Model}
	rec := autopilot.Recover(ctx, askFor(cfg), cfg.Rules, f, candidates)
	if ctx.Err() != nil {
		return rt, false
	}

	next := rt
	if rec.Action == contracts.RecoverSwitch {
		next = contracts.LeadRuntime{Harness: rec.Model.Harness, Model: rec.Model.Model}
	}
	decision := contracts.AutopilotDecision{
		Kind: contracts.DecisionRecovery, Action: rec.Action, AgentID: agentID,
		Harness: next.Harness, Model: next.Model, Confidence: rec.Confidence,
	}
	from := autopilot.Label(rt.Harness, rt.Model)
	what := map[string]string{
		contracts.RecoverResume: "resume on " + from,
		contracts.RecoverSwitch: "switch to " + autopilot.Label(next.Harness, next.Model),
		contracts.RecoverStop:   "stop and leave it to you",
	}[rec.Action]
	why := " failed"
	if autopilot.RateLimited(f.Output) {
		why = " is rate limited"
	}
	if rec.Fallback != nil {
		what += fmt.Sprintf(" (decided without the model: %v)", rec.Fallback)
	}
	if cfg.Mode != contracts.AutopilotOn {
		r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot (shadow): %s%s. It would %s.", from, why, what))
		return rt, false
	}
	decision.Applied = rec.Action != contracts.RecoverStop
	r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot: %s%s. Decision: %s.", from, why, what))
	return next, decision.Applied
}

// recovering runs run on rt, and again for as long as Autopilot says to after a
// failure, on the same runtime or another. note is empty on the first try and
// afterwards tells the run to pick up the earlier work. It returns the runtime
// the last try ran on, and its error.
func (r *Runner) recovering(ctx context.Context, threadID contracts.ThreadID, agentID contracts.AgentID, task string, rt contracts.LeadRuntime, run func(rt contracts.LeadRuntime, note string) error) (contracts.LeadRuntime, error) {
	var failed []string
	note := ""
	for {
		err := run(rt, note)
		next, retry := r.recoverRun(ctx, threadID, agentID, task, rt, err, failed)
		if !retry {
			return rt, err
		}
		failed = append(failed, autopilot.Label(rt.Harness, rt.Model))
		note = retryNote(err)
		if next != rt {
			rt = next
			r.redispatch(ctx, threadID, agentID, rt)
		}
	}
}

// keepSwitch writes a recovery switch into the thread's runtime, so the next
// turn starts on the model the run moved to instead of the one that failed. cmd
// is the runtime-set command for the slot the run used: the solo runtime or a
// lead's. A switch that cannot be written stays in effect for this turn only.
func (r *Runner) keepSwitch(ctx context.Context, threadID contracts.ThreadID, cmd contracts.Command) {
	cmd.ID, cmd.ThreadID = r.nextID(), threadID
	if err := r.engine.Dispatch(context.WithoutCancel(ctx), cmd); err != nil {
		r.auditLog("autopilot.error", map[string]any{"threadId": string(threadID), "error": err.Error()})
	}
}

// retryNote tells a run that takes over from a failed one to pick up its work.
func retryNote(err error) string {
	return "\n\n## Retry\nAn earlier attempt at this was cut off (" + err.Error() + "). It may have done part of the work: check the working tree and the conversation, and continue from there instead of starting over."
}

// movedLead is the runtime Autopilot moved a lead to during this turn.
func (r *Runner) movedLead(threadID contracts.ThreadID, agentID contracts.AgentID) (contracts.LeadRuntime, bool) {
	r.pilot.mu.Lock()
	defer r.pilot.mu.Unlock()
	rt, ok := r.pilot.moved[movedKey{threadID, agentID}]
	return rt, ok
}

func (r *Runner) moveLead(threadID contracts.ThreadID, agentID contracts.AgentID, rt contracts.LeadRuntime) {
	r.pilot.mu.Lock()
	defer r.pilot.mu.Unlock()
	if r.pilot.moved == nil {
		r.pilot.moved = map[movedKey]contracts.LeadRuntime{}
	}
	r.pilot.moved[movedKey{threadID, agentID}] = rt
}

// forgetTurn drops what Autopilot decided for the turn that is ending.
func (r *Runner) forgetTurn(threadID contracts.ThreadID) {
	r.pilot.mu.Lock()
	defer r.pilot.mu.Unlock()
	delete(r.pilot.split, threadID)
	for k := range r.pilot.moved {
		if k.thread == threadID {
			delete(r.pilot.moved, k)
		}
	}
	delete(r.pilot.compacted, threadID)
}

// redispatch records that a running agent now runs on rt, so its row, stats and
// usage name the runtime doing the work.
func (r *Runner) redispatch(ctx context.Context, threadID contracts.ThreadID, agentID contracts.AgentID, rt contracts.LeadRuntime) {
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return
	}
	a, ok := st.Agents[agentID]
	if !ok || a.Harness == rt.Harness && a.Model == rt.Model {
		return
	}
	if err := r.Dispatch(ctx, threadID, []contracts.DispatchTask{{
		AgentID: a.ID, ParentAgentID: a.ParentAgentID, Name: a.Name, Role: a.Role, Task: a.Task,
		Harness: rt.Harness, Model: rt.Model, DependsOn: a.DependsOn,
	}}); err != nil {
		return
	}
	r.setStatus(ctx, threadID, agentID, contracts.AgentRunning, "")
}

// ReviewTurn decides whether the change a finished turn made gets a code review,
// and when Autopilot is on, opens it with launch. Only an implementation is
// asked about. A subthread and a workflow stage get advice alone: the thread or
// the workflow that opened them already says who reads their work.
func (r *Runner) ReviewTurn(ctx context.Context, threadID contracts.ThreadID, change autopilot.Change, launch func(context.Context) error) {
	cfg, ok := r.autopilotConfig(ctx, threadID)
	if !ok {
		return
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || !st.Exists || st.Mode() != contracts.ModeImplement || st.ReviewURL != "" {
		return
	}
	d := autopilot.Review(ctx, askFor(cfg), cfg.Rules, change)
	if ctx.Err() != nil {
		return
	}
	decision := contracts.AutopilotDecision{Kind: contracts.DecisionReview, Action: contracts.ReviewSkip, Confidence: d.Confidence}
	why := " (" + sure(d.Confidence) + ")"
	if d.Fallback != nil {
		why = fmt.Sprintf(" (decided without the model: %v)", d.Fallback)
	}
	if !d.Review {
		r.autopilotNote(ctx, threadID, decision, "Autopilot sees no need to review this turn"+why+".")
		return
	}
	if d.Reason != "" {
		why = ": " + d.Reason + why
	}
	decision.Action = contracts.ReviewStart
	switch {
	case cfg.Mode != contracts.AutopilotOn:
		r.autopilotNote(ctx, threadID, decision, "Autopilot (shadow) would start a review of this turn"+why+". Nothing changed.")
	case st.ParentThreadID != "" || st.WorkflowFrom != "":
		r.autopilotNote(ctx, threadID, decision, "Autopilot recommends a review of this turn"+why+".")
	default:
		if err := launch(ctx); err != nil {
			r.autopilotNote(ctx, threadID, decision, fmt.Sprintf("Autopilot wanted a review of this turn%s but could not start it: %v", why, err))
			return
		}
		decision.Applied = true
		r.autopilotNote(ctx, threadID, decision, "Autopilot started a review of this turn"+why+". It runs in this thread's review thread.")
	}
}
