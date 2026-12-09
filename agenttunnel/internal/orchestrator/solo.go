package orchestrator

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// soloName is the roster name of a solo thread's single agent.
const soloName = "solo"

// runSoloTurn executes one user turn on a solo thread: a single parentless
// agent on the thread's solo runtime works the request itself. There is no
// orchestrator team, nothing dispatches, and every text line the harness
// prints is conversation. Steering still earns extra passes: the loop runs
// while steering is queued, so a steer typed mid-run is weighed before the
// turn reports done.
func (o *Orchestrator) runSoloTurn(ctx context.Context, threadID contracts.ThreadID, userMessage string, images []providers.ImageInput, rt contracts.LeadRuntime) (err error) {
	// Nothing curates a solo thread — there is no runTask, so no
	// requestCuration — but the wait mirrors RunTurn's so every turn shape
	// keeps the same "no event lands after the turn reports done" invariant.
	defer o.runner.curator.wait(threadID)

	state, err := o.runner.engine.State(ctx, threadID)
	if err != nil {
		return err
	}

	retitle := o.startTitle(threadID, state.Title, userMessage)

	// The solo agent rides the lead-seed shape: the lead-zero agent id and the
	// orchestrator role keep it parentless, so usage attribution, the board,
	// the graph fold, and the projector's turn-end stamping all read it as the
	// thread's anchor. DispatchTask carries no variant; the session spec takes
	// it from rt.
	id := leadAgentID(0)
	seed := []contracts.DispatchTask{{
		AgentID: id,
		Name:    soloName,
		Role:    contracts.RoleOrchestrator,
		Task:    userMessage,
		Harness: rt.Harness,
		Model:   rt.Model,
	}}
	if err := o.runner.Dispatch(ctx, threadID, seed); err != nil {
		return err
	}
	o.runner.setStatus(ctx, threadID, id, contracts.AgentRunning, "")

	// Whatever goes wrong mid-turn — failure, engine errors, or a stop landing
	// between passes — the solo agent owes the thread a terminal status.
	// setStatus detaches from the turn context so a cancelled turn can still
	// record it.
	defer func() {
		if err == nil {
			return
		}
		finishCtx := context.WithoutCancel(ctx)
		if ctx.Err() != nil {
			o.runner.setStatus(finishCtx, threadID, id, contracts.AgentCancelled, "turn stopped")
		} else {
			o.runner.setStatus(finishCtx, threadID, id, contracts.AgentFailed, err.Error())
		}
	}()

	// A PR interview reads its branch once per turn. Only the ingestion turn
	// fetches, so the base does not move under the questions that follow.
	var branch gitdiff.BranchView
	var reviews string
	var rules string
	if o.runner.settings != nil {
		rules = o.runner.settings.ReviewRules()
	}
	ingest := state.Interview && ingesting(state)
	if state.Interview {
		branch, err = gitdiff.Branch(ctx, o.runner.workdirFor(ctx, threadID), state.ReviewBase(), interviewDiffBudget, ingest)
		if err != nil {
			return fmt.Errorf("pr interview: %w", err)
		}
		// Several reviewers read the request before the solo agent does, once,
		// on ingestion. The solo agent merges their notes into its own review.
		if ingest && state.ReviewAgents >= 2 {
			reviews, err = o.runInterviewReviewers(ctx, threadID, id, rt, branch, state.ReviewAgents, rules)
			if err != nil {
				return err
			}
		}
	}

	// A thread a team worked before keeps that team's context. state predates
	// this turn's seed, and nothing adds to a team's record during a solo turn.
	handoff := o.runner.teamHandoff(state)

	var finalText, previous string
	for pass := 0; ; pass++ {
		// Steering is drained once per pass, the moment the pass takes it:
		// recorded in the transcript so the client can retire its pending
		// style. Images steering carries join the turn's on the pass that
		// weighs them.
		entries := o.runner.DrainSteering(threadID)
		steering := make([]string, len(entries))
		var steerImages []providers.ImageInput
		for i, entry := range entries {
			steering[i] = entry.Text
			steerImages = append(steerImages, entry.Images...)
		}
		if err := o.runner.recordSteeringTaken(ctx, threadID, entries); err != nil {
			return err
		}
		state, err := o.runner.engine.State(ctx, threadID)
		if err != nil {
			return err
		}
		history := renderHistory(priorMessages(state, userMessage))
		prompt := BuildSoloPrompt(handoff, history, userMessage, steering, subthreadsOffered(state), stackedBase(state))
		if state.Interview {
			prompt = BuildInterviewPrompt(branch, ingest, history, userMessage, steering, subthreadsOffered(state) && state.Worktree != nil, rules, reviews)
		}
		if o.runner.fluidUI() {
			prompt += "\n\n## Fluid UI\n" + fluidUIHelp
		}
		// An interview waits on the user between turns, so it never loops.
		ralph := state.Ralph && !state.Interview
		if ralph {
			prompt += ralphNote(pass, previous)
		}
		// The turn's attachments, plus any steering images, reach the agent
		// every pass: each pass is a fresh one-shot process. A harness that
		// cannot take images natively gets them as a path note instead.
		passImages := append(append([]providers.ImageInput(nil), images...), steerImages...)
		if o.runner.registry != nil && o.runner.registry.ImageSupport(rt.Harness) != providers.ImagesSupported {
			prompt += imagesNote(passImages)
		}
		// Autopilot may move the agent after a failure; rt keeps the move, so it
		// lasts the turn.
		var text string
		rt, err = o.runner.recovering(ctx, threadID, id, userMessage, rt, func(rt contracts.LeadRuntime, note string) (err error) {
			text, err = o.runner.runSoloPass(ctx, threadID, id, rt, prompt+note, passImages, pass)
			return err
		})
		if err != nil {
			return err
		}
		previous = text
		if ralph && ralphDone(text) {
			text = ralphStrip(text)
		}
		if strings.TrimSpace(text) != "" {
			finalText = text
		}
		// Queued steering always gets its pass. Otherwise a ralph turn runs
		// again until it reports done, is stopped by a flag flip, or hits the cap.
		if o.runner.HasSteering(threadID) {
			continue
		}
		if !ralph || ralphDone(previous) || pass+1 >= ralphMaxPasses {
			break
		}
		state, err = o.runner.engine.State(ctx, threadID)
		if err != nil {
			return err
		}
		if ralphWaitsOnUser(*state) {
			break
		}
	}

	o.runner.setStatus(ctx, threadID, id, contracts.AgentSucceeded, "")
	if strings.TrimSpace(finalText) != "" {
		if err := o.runner.engine.Dispatch(ctx, contracts.Command{
			ID:       o.runner.nextID(),
			Type:     contracts.CmdMessageAppend,
			ThreadID: threadID,
			Message:  &contracts.MessageSent{MessageID: o.runner.nextID(), Author: soloName, Text: finalText},
		}); err != nil {
			return err
		}
	}

	retitle(finalText)
	return nil
}

// startTitle is the title preamble RunTurn shares with the solo and plan
// turns: a thread that still carries its placeholder name is titled from the
// first prompt alone, off the turn, and the returned func refines the title
// from the turn's summary once it lands. The two generations are ordered so
// the summary-informed title is the one that stays. The role feeds only the
// fallback in generateTitle's runtime resolution; solo and plan threads
// resolve their own runtime.
func (o *Orchestrator) startTitle(threadID contracts.ThreadID, title, userMessage string) (retitle func(summary string)) {
	if !isDefaultTitle(title) {
		return func(string) {}
	}
	role, _ := o.runner.roles.Get(contracts.RoleOrchestrator)
	titleDone := make(chan struct{})
	go func() {
		defer close(titleDone)
		o.runner.generateTitle(context.Background(), threadID, role, userMessage, "")
	}()
	return func(summary string) {
		go func() {
			<-titleDone
			o.runner.generateTitle(context.Background(), threadID, role, userMessage, summary)
		}()
	}
}

// soloHeader tells the solo agent what it is: the only agent on the thread,
// with no orchestrator machinery behind it.
const soloHeader = "You are the only agent on this thread. Work the request yourself directly: there is no orchestrator, no team, and nothing to dispatch."

// BuildSoloPrompt assembles the solo agent's pass prompt: the handoff from a
// team that worked the thread before ("" when none did), the thread's earlier
// conversation, the request, and any steering the user sent while a pass was
// running. There is no orchestrator protocol to document — no roster, no
// dispatch, or peer machinery — the agent works the request itself. Subthreads
// are the one exception: the solo agent may hand off a part that could ship as
// its own pull request, when the thread still has a slot for it.
func BuildSoloPrompt(handoff, history, userMessage string, steering []string, subthreads bool, prBase string) string {
	var b strings.Builder
	b.WriteString(soloHeader)
	b.WriteString("\n")
	if handoff != "" {
		b.WriteString("\n")
		b.WriteString(handoff)
		b.WriteString("\n")
	}
	if strings.TrimSpace(history) != "" {
		b.WriteString("\n## Conversation so far\n")
		b.WriteString(history)
		b.WriteString("\nThis is the thread's earlier conversation, oldest first. Use it to resolve references like 'that', 'the steering', or 'the last result'. Act on the request below.")
	}
	b.WriteString("\n\n## Request\n")
	b.WriteString(userMessage)
	b.WriteString("\n\n## Plan stage\n")
	b.WriteString(planStageHelp)
	if subthreads {
		b.WriteString(subthreadPlanHelp)
	}
	if len(steering) > 0 {
		b.WriteString("\n\n")
		b.WriteString(soloSteeringSection(steering))
	}
	b.WriteString("\n\n## Pull requests\n")
	b.WriteString("When you open a pull or merge request for this work, attach it to this thread so it shows in the thread's Pull Requests panel. Attach each one you open:\n\n")
	b.WriteString("  \"$AT_TOOL\" tool pr-attach --url <pull or merge request link>\n")
	if prBase != "" {
		b.WriteString("\n")
		b.WriteString(prBaseHelp(prBase))
	}
	if subthreads {
		b.WriteString("\n\n## Subthreads\n")
		b.WriteString(subthreadRule)
		b.WriteString("A subthread runs as a separate thread with its own orchestrator, and its summary is posted to this thread's transcript when it finishes. ")
		b.WriteString("A thread starts at most " + strconv.Itoa(contracts.MaxSubthreads) + " subthreads, and a subthread cannot start its own:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool subthread --task \"<self-contained brief for the part>\"\n")
	}
	b.WriteString("\n\n## Improvements to this harness\n")
	b.WriteString(improveHelp)
	return b.String()
}

// soloSteeringSection renders the steering the user sent while the solo agent
// was working. The pass prompt and the between-tool-calls hook share it.
func soloSteeringSection(steering []string) string {
	var b strings.Builder
	b.WriteString("## Steering (sent by the user while you were working)\n")
	for _, s := range steering {
		b.WriteString("- ")
		b.WriteString(s)
		b.WriteString("\n")
	}
	b.WriteString("\nWeigh this now and adjust what you do next.")
	return b.String()
}

// TakeSoloSteering hands a solo thread's pending steering to its agent between
// two of its tool calls, the way the tool-call hook asks for it. The drain is
// recorded like a pass's, so the next pass does not weigh it again. It returns
// the context block for the model, or "" when nothing is pending.
func (r *Runner) TakeSoloSteering(ctx context.Context, threadID contracts.ThreadID) (string, error) {
	state, err := r.engine.State(ctx, threadID)
	if err != nil {
		return "", err
	}
	if !state.Solo() {
		return "", fmt.Errorf("thread %q is not a solo thread; its steering waits for the lead's next pass", threadID)
	}
	entries := r.DrainSteering(threadID)
	if len(entries) == 0 {
		return "", nil
	}
	if err := r.recordSteeringTaken(ctx, threadID, entries); err != nil {
		return "", err
	}
	steering := make([]string, len(entries))
	var images []providers.ImageInput
	for i, entry := range entries {
		steering[i] = entry.Text
		images = append(images, entry.Images...)
	}
	return soloSteeringSection(steering) + imagesNote(images), nil
}
