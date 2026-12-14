package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

const (
	// planName is the roster name of a plan thread's anchor agent: the
	// parentless lead whose status is the turn's, so the board, usage rollups
	// and turn-end stamping read a plan turn like any other.
	planName = "plan"
	// planAuthor is the transcript author of a finished plan.
	planAuthor = "plan"
	// planKey is the shared-context key holding the thread's current plan: the
	// document a follow-up turn revises instead of starting over.
	planKey = "plan"
	// planMessageClip is how much of a plan the conversation history keeps when
	// a later turn (a build after plan mode is switched off) reads it back.
	planMessageClip = 12000
)

// planLenses give each planner on a multi-model panel a different angle, so
// drafts diverge where it is useful instead of converging on the first idea.
var planLenses = []string{
	"Favor the smallest change that fully solves the request. Cut every step that is not needed.",
	"Hunt for what could go wrong: edge cases, compatibility, concurrency, migrations, and how each step is verified.",
	"Favor fit with the codebase: reuse existing patterns and code before adding anything new.",
	"Question the premise: is there a simpler or different way to reach the goal than the obvious one?",
}

// runPlanTurn executes one user turn on a plan thread. The panel's planners
// read the repository and each draft a plan; with more than one planner the
// first merges the drafts into a single plan that records where they differed.
// The plan, never code, is the turn's result: it is kept in shared context so
// the next turn revises it, and posted to the transcript. Planners are
// confined to read-only git. Steering earns another round, which revises the
// plan it just wrote.
func (o *Orchestrator) runPlanTurn(ctx context.Context, threadID contracts.ThreadID, userMessage string, images []providers.ImageInput, rts []contracts.LeadRuntime) (err error) {
	defer o.runner.curator.wait(threadID)
	turnStart := time.Now()

	state, err := o.runner.engine.State(ctx, threadID)
	if err != nil {
		return err
	}
	retitle := o.startTitle(threadID, state.Title, userMessage)

	// The anchor rides the lead-seed shape (see runSoloTurn); the planners are
	// its children.
	anchor := leadAgentID(0)
	seed := []contracts.DispatchTask{{
		AgentID: anchor,
		Name:    planName,
		Role:    contracts.RoleOrchestrator,
		Task:    userMessage,
		Harness: rts[0].Harness,
		Model:   rts[0].Model,
	}}
	if err := o.runner.Dispatch(ctx, threadID, seed); err != nil {
		return err
	}
	o.runner.setStatus(ctx, threadID, anchor, contracts.AgentRunning, "")
	defer func() {
		if err == nil {
			return
		}
		finishCtx := context.WithoutCancel(ctx)
		if ctx.Err() != nil {
			o.runner.setStatus(finishCtx, threadID, anchor, contracts.AgentCancelled, "turn stopped")
		} else {
			o.runner.setStatus(finishCtx, threadID, anchor, contracts.AgentFailed, err.Error())
		}
	}()

	var final string
	for pass := 0; pass == 0 || o.runner.HasSteering(threadID); pass++ {
		entries := o.runner.DrainSteering(threadID)
		steering := make([]string, len(entries))
		passImages := append([]providers.ImageInput(nil), images...)
		for i, entry := range entries {
			steering[i] = entry.Text
			passImages = append(passImages, entry.Images...)
		}
		if err := o.runner.recordSteeringTaken(ctx, threadID, entries); err != nil {
			return err
		}
		state, err := o.runner.engine.State(ctx, threadID)
		if err != nil {
			return err
		}
		plan, note, err := o.planRound(ctx, threadID, anchor, planInput{
			History:  renderHistory(withoutPlans(priorMessages(state, userMessage))),
			Request:  userMessage,
			Steering: steering,
			Current:  state.Shared[planKey],
			Revision: countPlans(state) + 1,
			Panel:    len(rts),
		}, rts, passImages)
		if err != nil {
			return err
		}
		o.runner.setSharedContext(ctx, threadID, planKey, plan, "")
		final = plan + note
	}

	o.runner.setStatus(ctx, threadID, anchor, contracts.AgentSucceeded, "")
	if err := o.runner.engine.Dispatch(ctx, contracts.Command{
		ID:       o.runner.nextID(),
		Type:     contracts.CmdMessageAppend,
		ThreadID: threadID,
		Message:  &contracts.MessageSent{MessageID: o.runner.nextID(), Author: planAuthor, Text: final},
	}); err != nil {
		return err
	}
	o.runner.fileTurnCard(ctx, threadID, userMessage, final)
	o.runner.fileTurnDeliverable(ctx, threadID, turnStart, final)
	retitle(final)
	return nil
}

// planDraft is one planner's independent draft.
type planDraft struct {
	Name    string
	Runtime string
	Text    string
}

// planRound drafts a plan on every planner of the panel at once, then merges.
// It returns the plan and, when the panel lost planners along the way, a note
// that says so: a multi-model plan that quietly came from one model would
// mislead. A planner that fails costs only its own draft.
func (o *Orchestrator) planRound(ctx context.Context, threadID contracts.ThreadID, anchor contracts.AgentID, in planInput, rts []contracts.LeadRuntime, images []providers.ImageInput) (plan, note string, err error) {
	drafts := make([]planDraft, len(rts))
	failures := make([]string, len(rts))
	tasks := make([]contracts.DispatchTask, len(rts))
	for i, rt := range rts {
		name := fmt.Sprintf("planner-%d", i+1)
		drafts[i] = planDraft{Name: name, Runtime: runtimeLabel(rt)}
		tasks[i] = contracts.DispatchTask{
			AgentID:       contracts.AgentID(fmt.Sprintf("agent-plan-%d", i+1)),
			ParentAgentID: anchor,
			Name:          name,
			Role:          contracts.RolePlanner,
			Task:          in.Request,
			Harness:       rt.Harness,
			Model:         rt.Model,
		}
	}
	if err := o.runner.Dispatch(ctx, threadID, tasks); err != nil {
		return "", "", err
	}

	// Each planner is its own one-shot session on the runtime the user chose.
	// None sees another's draft: independence is the point of a panel.
	var wg sync.WaitGroup
	sem := make(chan struct{}, o.runner.concurrency())
	for i := range rts {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			lens := ""
			if len(rts) > 1 {
				lens = planLenses[i%len(planLenses)]
			}
			prompt := buildPlanDraftPrompt(in, lens) + o.imagesFor(rts[i].Harness, images)
			drafts[i].Text, failures[i] = o.runDraftAgent(ctx, threadID, tasks[i], rts[i], contracts.RolePlanner, "plan", prompt, images)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}

	var ok []planDraft
	var lost []string
	for i, d := range drafts {
		if failures[i] == "" {
			ok = append(ok, d)
		} else {
			lost = append(lost, fmt.Sprintf("%s (%s): %s", d.Name, d.Runtime, failures[i]))
		}
	}
	if len(ok) == 0 {
		return "", "", fmt.Errorf("no planner returned a plan: %s", strings.Join(lost, "; "))
	}
	if len(rts) > 1 {
		for _, d := range ok {
			o.runner.setSharedContext(ctx, threadID, "plan_draft_"+d.Name, d.Text, "")
		}
	}
	if len(lost) > 0 {
		note = fmt.Sprintf("\n\n> %d of %d planners returned a draft; lost: %s.", len(ok), len(rts), strings.Join(lost, "; "))
	}
	if len(ok) == 1 {
		return ok[0].Text, note, nil
	}

	// The first planner merges: the panel's order is the user's, so the lead
	// planner is the one they put first.
	merge := contracts.DispatchTask{
		AgentID:       "agent-plan-merge",
		ParentAgentID: anchor,
		Name:          "plan-merge",
		Role:          contracts.RolePlanner,
		Task:          "Merge the planners' drafts into one plan",
		Harness:       rts[0].Harness,
		Model:         rts[0].Model,
	}
	if err := o.runner.Dispatch(ctx, threadID, []contracts.DispatchTask{merge}); err != nil {
		return "", "", err
	}
	merged, fail := o.runDraftAgent(ctx, threadID, merge, rts[0], contracts.RolePlanner, "plan", buildPlanMergePrompt(in, ok)+o.imagesFor(rts[0].Harness, images), images)
	if fail != "" {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", fmt.Errorf("merging the drafts: %s (the drafts are in shared context as plan_draft_*)", fail)
	}
	return merged, note, nil
}

// runDraftAgent runs one read-only agent (a planner, or a PR reviewer) to a
// terminal status and returns its text, or why it produced none. An empty reply
// is a failure, never a green, empty result; noun names the reply in that
// failure ("plan", "notes").
func (o *Orchestrator) runDraftAgent(ctx context.Context, threadID contracts.ThreadID, task contracts.DispatchTask, rt contracts.LeadRuntime, role contracts.RoleID, noun, prompt string, images []providers.ImageInput) (text, failure string) {
	o.runner.setStatus(ctx, threadID, task.AgentID, contracts.AgentRunning, "")
	_, err := o.runner.recovering(ctx, threadID, task.AgentID, task.Task, rt, func(rt contracts.LeadRuntime, note string) (err error) {
		text, err = o.runner.runSession(ctx, threadID, task.AgentID, role, string(role), rt, prompt+note, images, 0, new(sessionRun))
		return err
	})
	finishCtx := context.WithoutCancel(ctx)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.Canceled):
		o.runner.setStatus(finishCtx, threadID, task.AgentID, contracts.AgentCancelled, "turn stopped")
		return "", "stopped"
	case err != nil:
		o.runner.setStatus(finishCtx, threadID, task.AgentID, contracts.AgentFailed, err.Error())
		return "", err.Error()
	case strings.TrimSpace(text) == "":
		o.runner.setStatus(finishCtx, threadID, task.AgentID, contracts.AgentFailed, "no "+noun+" returned")
		return "", "no " + noun + " returned"
	}
	o.runner.setStatus(finishCtx, threadID, task.AgentID, contracts.AgentSucceeded, "")
	return strings.TrimSpace(text), ""
}

// imagesFor is the path note a harness without native image input gets.
func (o *Orchestrator) imagesFor(harness contracts.Harness, images []providers.ImageInput) string {
	if o.runner.registry != nil && o.runner.registry.ImageSupport(harness) != providers.ImagesSupported {
		return imagesNote(images)
	}
	return ""
}

func runtimeLabel(rt contracts.LeadRuntime) string {
	if rt.Model == "" {
		return string(rt.Harness)
	}
	return string(rt.Harness) + " " + rt.Model
}

// countPlans is how many plans the thread has already posted: the revision a
// new turn would add is one more.
func countPlans(state *domain.ThreadState) int {
	n := 0
	for _, m := range state.Messages {
		if m.Author == planAuthor {
			n++
		}
	}
	return n
}

// withoutPlans drops posted plans from a history a planner reads: the current
// plan travels in its own section, and older revisions are only noise.
func withoutPlans(messages []domain.Message) []domain.Message {
	out := make([]domain.Message, 0, len(messages))
	for _, m := range messages {
		if m.Author != planAuthor {
			out = append(out, m)
		}
	}
	return out
}

// planInput is what a planner needs to know about the turn.
type planInput struct {
	History  string
	Request  string
	Steering []string
	// Current is the plan this turn revises; empty for the first plan.
	Current  string
	Revision int
	// Panel is how many planners draft this turn.
	Panel int
}

const planHeader = "You are a planner on an AgentTunnel plan thread. Your only output is a plan: a document another engineer could pick up and implement without asking you anything. " +
	"Read the repository to ground it. Do not edit files, do not implement any of it, and do not run commands that change state; a guard refuses state-changing git."

const planFormat = `## Plan format
Reply with the plan and nothing else, in Markdown, using these sections in this order:

# <short plan title>
## Goal
One or two sentences: what is true when this is done.
## Findings
What you learned in the repository that shapes the plan, with file paths. Facts you checked, not guesses.
## Approach
The approach you chose, and the main alternative you rejected with the reason.
## Architecture
The design as diagrams, each a fenced ` + "```mermaid" + ` block under a "### <diagram name>" heading with one line on what it shows. Always draw the components: a ` + "`flowchart`" + ` of the parts this plan touches and how they connect, with new parts styled ` + "`:::added`" + ` and changed parts ` + "`:::changed`" + ` (declare ` + "`classDef added stroke-width:3px`" + ` and ` + "`classDef changed stroke-dasharray:4 3`" + `). Add a ` + "`sequenceDiagram`" + ` for any flow that crosses components, and a ` + "`classDiagram`" + `, ` + "`erDiagram`" + ` or ` + "`stateDiagram-v2`" + ` when the plan changes types, stored data or a lifecycle. Name nodes after real packages, files and types. Keep each diagram small enough to read at a glance, and keep the diagrams and the steps telling the same story.
## Steps
A numbered list. Each step names the files it touches, the change in a sentence or two, and how to verify it (a command or an observable result). Order the steps so each leaves the build working.
## Risks
What could go wrong, and what would tell you early.
## Open questions
Decisions only the user can make. Give your recommended answer to each, so the plan can proceed if they say nothing. Write "None" when there are none.
## Out of scope
What this plan deliberately does not do.

Be specific: name real files and functions. Keep it as short as it can be while a stranger could execute it. Write code only where a short signature or snippet says more than words.`

const planRevisionFormat = `When you revise a plan, add a "## Changes since last revision" section right after Goal that says what changed and why. Keep step numbers stable for steps that survive, and fold in the user's answers to the open questions. The user may have edited a diagram by hand: treat the current plan's diagrams as their intent, keep their edits, and update the steps to match.`

// planContext renders the conversation, the plan being revised, the request,
// and steering: the sections the draft and merge prompts share.
func planContext(in planInput) string {
	var b strings.Builder
	if strings.TrimSpace(in.History) != "" {
		b.WriteString("\n\n## Conversation so far\n")
		b.WriteString(in.History)
	}
	if strings.TrimSpace(in.Current) != "" {
		fmt.Fprintf(&b, "\n\n## Current plan (revision %d)\n", in.Revision-1)
		b.WriteString(in.Current)
		fmt.Fprintf(&b, "\n\nThe request below changes this plan. Revise it as revision %d; do not start over unless the request overturns it.", in.Revision)
	}
	b.WriteString("\n\n## Request\n")
	b.WriteString(in.Request)
	if len(in.Steering) > 0 {
		b.WriteString("\n\n")
		b.WriteString(soloSteeringSection(in.Steering))
	}
	return b.String()
}

// buildPlanDraftPrompt assembles one planner's prompt. With a panel the lens
// gives the planner its angle and tells it the others cannot see its draft.
func buildPlanDraftPrompt(in planInput, lens string) string {
	var b strings.Builder
	b.WriteString(planHeader)
	if in.Panel > 1 {
		fmt.Fprintf(&b, "\n\nYou are one of %d planners drafting independently from the same request; none of you sees the others' drafts, and a lead planner merges them afterwards. Do not hedge to be agreeable: commit to the plan you believe in. %s", in.Panel, lens)
	}
	b.WriteString(planContext(in))
	b.WriteString("\n\n")
	b.WriteString(planFormat)
	if strings.TrimSpace(in.Current) != "" {
		b.WriteString("\n\n")
		b.WriteString(planRevisionFormat)
	}
	return b.String()
}

// buildPlanMergePrompt assembles the lead planner's merge prompt: the drafts,
// the rules for reconciling them, and the plan format plus one extra section
// that records where the planners disagreed.
func buildPlanMergePrompt(in planInput, drafts []planDraft) string {
	var b strings.Builder
	b.WriteString(planHeader)
	fmt.Fprintf(&b, "\n\nYou are the lead planner. %d planners drafted independent plans for the same request. Merge them into the one plan the user will approve.", len(drafts))
	b.WriteString(planContext(in))
	b.WriteString("\n\n## Drafts\n")
	for _, d := range drafts {
		fmt.Fprintf(&b, "\n### %s (%s)\n%s\n", d.Name, d.Runtime, d.Text)
	}
	b.WriteString(`
## How to merge
- Keep what the drafts agree on: independent agreement is the strongest signal you have.
- Where they conflict on approach, steps, or risk, choose the better-grounded option and say why in a line. Do not average two approaches into a third that no planner proposed.
- Keep any risk or open question one draft raised unless another draft shows it does not apply.
- Check disputed claims against the repository before you rely on either side.
- Every step in the merged plan must still name its files and how to verify it.

`)
	b.WriteString(planFormat)
	b.WriteString("\n\nThe merged plan has one more section, right after Approach: \"## Where the planners differed\". For each disagreement give the options, who held each, and what you chose and why. Write \"The drafts agreed.\" when they did.")
	if strings.TrimSpace(in.Current) != "" {
		b.WriteString("\n\n")
		b.WriteString(planRevisionFormat)
	}
	return b.String()
}
