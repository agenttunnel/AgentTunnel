package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// A pipeline is threads linked by PipelineFrom: a plan thread, the build that
// implements its plan, and the review that reads the build's branch. Each
// stage is an ordinary thread. Advancing hands a stage's output to the next
// stage, creating it the first time; returning sends text back to the stage
// before. Nothing else is stored: the chain is read off the threads.

// reviewOpener is a pipeline review's first turn when the caller gives none.
const reviewOpener = "Take in this branch, then walk me through it and file what you find."

type pipelineParams struct {
	ThreadID contracts.ThreadID `json:"threadId"`
	// Note is the user's word to the next stage, added to the handoff.
	Note string `json:"note,omitempty"`
	// Harness and Model pick the reviewer's runtime when a build first moves to
	// review. Empty falls back to the build's solo runtime, then the reviewer
	// and orchestrator roles.
	Harness contracts.Harness `json:"harness,omitempty"`
	Model   string            `json:"model,omitempty"`
	// Mode is where a design hands off: plan or implement. Empty means plan.
	Mode contracts.ThreadMode `json:"mode,omitempty"`
}

// pipelineNext is the newest live thread that carries on from id, or "".
func (d *Dispatcher) pipelineNext(ctx context.Context, id contracts.ThreadID) (contracts.ThreadID, error) {
	ids, err := d.engine.Threads(ctx)
	if err != nil {
		return "", err
	}
	var next contracts.ThreadID
	var newest *domain.ThreadState
	for _, tid := range ids {
		st, err := d.engine.State(ctx, tid)
		if err != nil || !st.Exists || st.Archived || st.PipelineFrom != id {
			continue
		}
		if newest == nil || st.CreatedAt.After(newest.CreatedAt) {
			next, newest = tid, st
		}
	}
	return next, nil
}

// pipelineAdvance hands a stage's output forward. A plan goes to a build
// thread, which implements it; a build goes to a review thread, which reads its
// checkout. When the next stage already exists it gets a new turn instead: a
// revised plan updates the build, and a changed build earns another review pass.
// The stage's output is recorded as an artifact first, so a handoff that cannot
// be recorded sends nothing.
func (d *Dispatcher) pipelineAdvance(ctx context.Context, p pipelineParams) (any, error) {
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		return nil, fmt.Errorf("%w: thread %q", domain.ErrThreadNotFound, p.ThreadID)
	}
	next, err := d.pipelineNext(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	note := strings.TrimSpace(p.Note)

	switch st.Mode() {
	case contracts.ModeDesign:
		return d.designAdvance(ctx, st, next, p, note)

	case contracts.ModePlan:
		plan := strings.TrimSpace(st.Shared[planContextKey])
		if plan == "" {
			return nil, fmt.Errorf("%w: this thread has no plan yet; run a plan turn first", domain.ErrInvalidCommand)
		}
		ho, err := d.recordStage(ctx, st, artifact.Artifact{Kind: artifact.KindPlan, Author: sharedAuthor(st, planContextKey), Body: plan})
		if err != nil {
			return nil, err
		}
		if next != "" {
			return d.sendHandoff(ctx, ho, next, revisedPlanTurn(ho.art.Body, note), false)
		}
		return d.pipelineCreate(ctx, st, "Build: ", ho, buildTurn(ho.art.Body, note), nil)

	case contracts.ModeImplement:
		if len(st.Messages) == 0 {
			return nil, fmt.Errorf("%w: this thread has not built anything yet", domain.ErrInvalidCommand)
		}
		build, err := d.buildArtifact(ctx, st)
		if err != nil {
			return nil, err
		}
		ho, err := d.recordStage(ctx, st, build)
		if err != nil {
			return nil, err
		}
		if next != "" {
			return d.sendHandoff(ctx, ho, next, withReport(rereviewTurn(note), ho.art.Body), false)
		}
		rt, err := d.reviewRuntime(st, p)
		if err != nil {
			return nil, err
		}
		// The review reads the build's own checkout, so it must be live.
		if err := d.ensureWorktree(ctx, st.ID, ""); err != nil {
			return nil, err
		}
		if st, err = d.engine.State(ctx, st.ID); err != nil {
			return nil, err
		}
		opener := reviewOpener
		if note != "" {
			opener += "\n\n" + note
		}
		return d.pipelineCreate(ctx, st, "Review: ", ho, withReport(opener, ho.art.Body), &rt)

	default:
		return nil, fmt.Errorf("%w: a review is the last stage; send its findings back to the build", domain.ErrInvalidCommand)
	}
}

// stageOutput is a stage's artifact on its way to the next stage, and the
// ledger that records it. Every turn a pipeline sends names the artifact it
// carries and is recorded as delivered to its thread.
type stageOutput struct {
	ledger string
	art    artifact.Artifact
	source contracts.ThreadID
}

// turn is text with the artifact it carries named ahead of it.
func (so stageOutput) turn(text string) string {
	return fmt.Sprintf("Artifact %s · %s · revision %d · sha256 %s\n\n%s", so.art.ID, so.art.Kind, so.art.Revision, so.art.Hash, text)
}

// recordStage writes what a stage hands on to its ledger and returns it as the
// output that carries it. The caller sets what the stage produced; the thread,
// turn and inputs are read here. A stage with nothing to hand on is an error.
func (d *Dispatcher) recordStage(ctx context.Context, st *domain.ThreadState, a artifact.Artifact) (stageOutput, error) {
	if d.artifacts == nil {
		return stageOutput{}, errors.New("artifacts are unavailable")
	}
	if strings.TrimSpace(a.Body) == "" && (a.Changes == nil || len(a.Changes.Files) == 0) {
		return stageOutput{}, fmt.Errorf("%w: this %s thread has no output to hand on", domain.ErrInvalidCommand, st.Mode())
	}
	ledger := d.pipelineLedger(st)
	inputs, err := d.artifacts.Delivered(ledger, string(st.ID))
	if err != nil {
		return stageOutput{}, err
	}
	a.ThreadID, a.Turn, a.Title, a.Inputs = string(st.ID), st.Turn, st.Title, inputs
	a.Runtimes = d.threadRuntimes(st)
	rec, err := d.recordArtifact(ctx, ledger, a)
	if err != nil {
		return stageOutput{}, err
	}
	if err := d.setLedgerHead(ctx, ledger, st.ID, rec.Hash); err != nil {
		return stageOutput{}, fmt.Errorf("the stage's artifact was recorded but its ledger head was not: %w", err)
	}
	return stageOutput{ledger: ledger, art: rec, source: st.ID}, nil
}

// pipelineLedger is the ledger a pipeline's artifacts share: the one the stage
// already records in, else the one its earlier stage does, else its own id.
func (d *Dispatcher) pipelineLedger(st *domain.ThreadState) string {
	if l, ok := d.artifacts.LedgerOf(string(st.ID)); ok {
		return l
	}
	if st.PipelineFrom != "" {
		if l, ok := d.artifacts.LedgerOf(string(st.PipelineFrom)); ok {
			return l
		}
	}
	return string(st.ID)
}

// buildArtifact is what a build hands on: its final reply and the files its
// checkout changed. Changes are read only from a declared worktree, so the
// project folder's own uncommitted work never enters an artifact.
func (d *Dispatcher) buildArtifact(ctx context.Context, st *domain.ThreadState) (artifact.Artifact, error) {
	a := artifact.Artifact{Kind: artifact.KindImplement, Author: "agent", Body: nodeOutcome(st).Report}
	if st.Worktree != nil {
		snap, err := worktree.Capture(ctx, d.stateWorkdir(st))
		if err != nil {
			return artifact.Artifact{}, fmt.Errorf("could not read the build's changes: %w", err)
		}
		a.Changes = artifactChanges(snap)
	}
	return a, nil
}

// sharedAuthor is who wrote a stage's kept text: the user when they edited it by
// hand, else the agent.
func sharedAuthor(st *domain.ThreadState, key string) string {
	if st.SharedAuthors[key] == planEditor {
		return "user"
	}
	return "agent"
}

// stageKind is the artifact kind a pipeline stage of mode produces.
func stageKind(mode contracts.ThreadMode) (artifact.Kind, bool) {
	switch mode {
	case contracts.ModeDesign:
		return artifact.KindDesign, true
	case contracts.ModePlan:
		return artifact.KindPlan, true
	case contracts.ModeImplement:
		return artifact.KindImplement, true
	case contracts.ModeReview:
		return artifact.KindReview, true
	}
	return "", false
}

// sendHandoff runs turn on target, naming the artifact it carries, and records
// that the artifact was delivered there. A delivery that cannot be recorded
// fails the call after the turn was sent.
func (d *Dispatcher) sendHandoff(ctx context.Context, so stageOutput, target contracts.ThreadID, text string, created bool) (any, error) {
	text = so.turn(text)
	out, err := d.pipelineSend(ctx, target, text, created)
	if err != nil {
		return nil, err
	}
	if err := d.recordDeliveryTurn(ctx, so, target, text); err != nil {
		return nil, err
	}
	return out, nil
}

// recordDeliveryTurn records the artifact delivery a handoff made and anchors
// the ledger head it produced.
func (d *Dispatcher) recordDeliveryTurn(ctx context.Context, so stageOutput, target contracts.ThreadID, text string) error {
	del, err := d.recordDelivery(ctx, so.ledger, string(target), text, []artifact.Artifact{so.art})
	if err != nil {
		return fmt.Errorf("thread %s was sent the artifact but its delivery was not recorded: %w", target, err)
	}
	if err := d.setLedgerHead(ctx, so.ledger, so.source, del.Hash); err != nil {
		return fmt.Errorf("thread %s was sent the artifact but the ledger head was not recorded: %w", target, err)
	}
	return nil
}

// designAdvance hands a design to a plan or an implement, whichever p.Mode names
// (plan by default). An existing handoff of the same mode gets the design as a
// new turn; one of the other mode blocks the advance, since its thread is the
// design's next stage now.
func (d *Dispatcher) designAdvance(ctx context.Context, st *domain.ThreadState, next contracts.ThreadID, p pipelineParams, note string) (any, error) {
	design := strings.TrimSpace(st.Shared[designContextKey])
	if design == "" {
		return nil, fmt.Errorf("%w: this thread has no design yet; run a design turn first", domain.ErrInvalidCommand)
	}
	target := p.Mode
	if target == "" {
		target = contracts.ModePlan
	}
	if target != contracts.ModePlan && target != contracts.ModeImplement {
		return nil, fmt.Errorf("%w: a design hands off to a plan or an implement, not %q", domain.ErrInvalidCommand, target)
	}
	if next != "" {
		nst, err := d.engine.State(ctx, next)
		if err != nil {
			return nil, err
		}
		if nst.Mode() != target {
			return nil, fmt.Errorf("%w: this design already opened %q as a %s thread; advance that thread to %s instead",
				domain.ErrInvalidCommand, nst.Title, nst.Mode(), nst.Mode())
		}
	}
	ho, err := d.recordStage(ctx, st, artifact.Artifact{Kind: artifact.KindDesign, Author: sharedAuthor(st, designContextKey), Body: design})
	if err != nil {
		return nil, err
	}
	text := designTurn(target, ho.art.Body, note)
	switch {
	case next != "":
		return d.sendHandoff(ctx, ho, next, text, false)
	case target == contracts.ModeImplement:
		return d.pipelineCreate(ctx, st, "Implement: ", ho, text, nil)
	default:
		return d.pipelinePlanCreate(ctx, st, ho, text)
	}
}

// designContextKey is the shared-context key a design thread keeps its design under.
const designContextKey = "design"

// designTurn is what a handoff from a design sends to its next stage.
func designTurn(target contracts.ThreadMode, design, note string) string {
	var b strings.Builder
	if target == contracts.ModeImplement {
		b.WriteString("Implement this design. It was agreed on a design thread; its diagrams describe the intended architecture. Build it, verify your work, and report what you changed. Where the code disagrees with the design, follow the code and say so.\n\n")
	} else {
		b.WriteString("Turn this design into a plan. It was agreed on a design thread; its diagrams describe the intended architecture. Keep the diagrams in the plan.\n\n")
	}
	b.WriteString(design)
	withNote(&b, note)
	return b.String()
}

// designSave replaces a design thread's design with the user's edit, typically
// a diagram redrawn on the canvas. It is refused while the designer runs, since
// that turn would overwrite the edit.
func (d *Dispatcher) designSave(ctx context.Context, id contracts.ThreadID, design string) (any, error) {
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return nil, err
	}
	if !st.Exists || !st.Designing() {
		return nil, fmt.Errorf("%w: thread %q is not a design thread", domain.ErrInvalidCommand, id)
	}
	if strings.TrimSpace(design) == "" {
		return nil, errors.New("design is required")
	}
	if d.threadRunning(id) {
		return nil, fmt.Errorf("%w: the designer is revising this design; edit it when the turn ends", domain.ErrInvalidCommand)
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdSharedContextSet, ThreadID: id,
		SharedContext: &contracts.SharedContextSet{Key: designContextKey, Value: design, AuthorID: planEditor},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// pipelineReturn sends text back to the stage before: a review's finding to the
// build that made the branch, or a build's question to the plan it follows.
func (d *Dispatcher) pipelineReturn(ctx context.Context, id contracts.ThreadID, text string) (any, error) {
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		return nil, fmt.Errorf("%w: thread %q", domain.ErrThreadNotFound, id)
	}
	if st.PipelineFrom == "" {
		return nil, fmt.Errorf("%w: thread %q has no earlier stage", domain.ErrInvalidCommand, id)
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("text is required")
	}
	prev, err := d.engine.State(ctx, st.PipelineFrom)
	if err != nil {
		return nil, err
	}
	if !prev.Exists {
		return nil, fmt.Errorf("%w: the earlier stage %q was deleted", domain.ErrThreadNotFound, st.PipelineFrom)
	}
	kind, ok := stageKind(st.Mode())
	if !ok {
		return nil, fmt.Errorf("%w: thread %q is not a pipeline stage", domain.ErrInvalidCommand, id)
	}
	// What the person sends back is this stage's output, authored by the user.
	ho, err := d.recordStage(ctx, st, artifact.Artifact{Kind: kind, Author: "user", Body: text})
	if err != nil {
		return nil, err
	}
	return d.sendHandoff(ctx, ho, st.PipelineFrom, returnTurn(st.Mode(), st.Title, ho.art.Body), false)
}

// pipelineCreate opens the next stage after from and starts its first turn with
// the stage's output. A review (solo set) shares the build's checkout the way a
// subthread shares its parent's; a build gets its own worktree on its first
// turn, like any thread.
func (d *Dispatcher) pipelineCreate(ctx context.Context, from *domain.ThreadState, prefix string, ho stageOutput, text string, solo *contracts.LeadRuntime) (any, error) {
	child, err := d.createStage(ctx, from, prefix, solo != nil)
	if err != nil {
		return nil, err
	}
	if solo != nil {
		on := true
		for _, cmd := range []contracts.Command{
			{ID: d.nextID(), Type: contracts.CmdSoloRuntimeSet, ThreadID: child, SoloRuntime: &contracts.SoloRuntimeSet{Runtime: *solo}},
			{ID: d.nextID(), Type: contracts.CmdInterviewSet, ThreadID: child, Interview: &on},
		} {
			if err := d.engine.Dispatch(ctx, cmd); err != nil {
				return nil, err
			}
		}
	}
	return d.sendHandoff(ctx, ho, child, text, true)
}

// pipelinePlanCreate opens a plan thread after a design. The designer's runtime
// drafts the plan, so the plan panel is that single runtime.
func (d *Dispatcher) pipelinePlanCreate(ctx context.Context, from *domain.ThreadState, ho stageOutput, text string) (any, error) {
	child, err := d.createStage(ctx, from, "Plan: ", false)
	if err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdPlanRuntimeSet, ThreadID: child,
		PlanRuntime: &contracts.PlanRuntimeSet{Runtimes: []contracts.LeadRuntime{*from.DesignRuntime}},
	}); err != nil {
		return nil, err
	}
	return d.sendHandoff(ctx, ho, child, text, true)
}

// createStage dispatches the thread a pipeline stage opens after from. Only a
// stage that shares from's checkout (a solo review) inherits its worktree.
func (d *Dispatcher) createStage(ctx context.Context, from *domain.ThreadState, prefix string, sharesCheckout bool) (contracts.ThreadID, error) {
	child := d.newThreadID()
	create := contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: child,
		Title: prefix + from.Title, ProjectID: from.ProjectID, General: from.General, PipelineFrom: from.ID,
		Owner: contracts.ThreadOwnerUser,
	}
	if sharesCheckout {
		create.Worktree = inheritWorktree(from.Worktree)
	}
	if err := d.engine.Dispatch(ctx, create); err != nil {
		return "", err
	}
	return child, nil
}

// pipelineSend runs text as a new turn on target, or steers the turn already
// running there, so a handoff never waits for the other stage to go idle.
func (d *Dispatcher) pipelineSend(ctx context.Context, target contracts.ThreadID, text string, created bool) (any, error) {
	out := map[string]any{"threadId": target, "created": created}
	if !created && d.threadRunning(target) {
		if err := d.steerThread(ctx, target, text, text, nil, nil); err != nil {
			return nil, err
		}
		out["steered"] = true
		return out, nil
	}
	turn := contracts.Command{ID: d.nextID(), Type: contracts.CmdTurnStart, ThreadID: target, Text: text}
	if _, err := d.startDetachedTurn(ctx, target, text, turn); err != nil {
		return nil, fmt.Errorf("thread %s did not start its turn: %w", target, err)
	}
	return out, nil
}

// reviewRuntime picks the reviewer's runtime: the caller's choice, else the
// build's solo runtime, else the reviewer role, else the orchestrator role.
func (d *Dispatcher) reviewRuntime(build *domain.ThreadState, p pipelineParams) (contracts.LeadRuntime, error) {
	if p.Harness != "" {
		return contracts.LeadRuntime{Harness: p.Harness, Model: p.Model}, nil
	}
	if build.SoloRuntime != nil && build.SoloRuntime.Harness != "" {
		return *build.SoloRuntime, nil
	}
	if d.settings != nil {
		for _, role := range []contracts.RoleID{contracts.RoleReviewer, contracts.RoleOrchestrator} {
			if cfg, ok := d.settings.RoleConfig(role); ok && cfg.Harness != "" {
				return contracts.LeadRuntime{Harness: cfg.Harness, Model: cfg.Model, Variant: cfg.Variant}, nil
			}
		}
	}
	return contracts.LeadRuntime{}, fmt.Errorf("%w: pick a harness for the reviewer", domain.ErrInvalidCommand)
}

// planContextKey is the shared-context key a plan thread keeps its plan under.
const planContextKey = "plan"

func withNote(b *strings.Builder, note string) {
	if note != "" {
		b.WriteString("\n\n## Note from the user\n")
		b.WriteString(note)
	}
}

// buildTurn is a build's first turn: the plan, whole, as the spec.
func buildTurn(plan, note string) string {
	var b strings.Builder
	b.WriteString("Implement this plan. It was approved on a plan thread; follow its steps in order and verify each one the way it says. ")
	b.WriteString("Where the code disagrees with the plan, follow the code and say so in your report. The plan's diagrams describe the intended architecture.\n\n")
	b.WriteString(plan)
	withNote(&b, note)
	return b.String()
}

// revisedPlanTurn updates an existing build after its plan was revised.
func revisedPlanTurn(plan, note string) string {
	var b strings.Builder
	b.WriteString("The plan this thread implements was revised. Read its \"Changes since last revision\" section, bring the implementation in line with the revised plan, and report what you changed.\n\n")
	b.WriteString(plan)
	withNote(&b, note)
	return b.String()
}

// rereviewTurn asks an existing review for another pass over the build.
func rereviewTurn(note string) string {
	var b strings.Builder
	b.WriteString("The build changed since your last pass. Read the branch again: confirm which earlier findings are fixed, and file anything new.")
	withNote(&b, note)
	return b.String()
}

// withReport adds the build's report to a review's turn, under its own heading,
// when the build left one.
func withReport(text, report string) string {
	if strings.TrimSpace(report) == "" {
		return text
	}
	return text + "\n\n## What the build reported\n" + report
}

// returnTurn is what an earlier stage receives from a later one.
func returnTurn(mode contracts.ThreadMode, title, text string) string {
	switch mode {
	case contracts.ModeReview:
		return fmt.Sprintf("The review %q sent this back to the build. Fix it in this checkout, then say what you changed:\n\n%s", title, text)
	default:
		return fmt.Sprintf("The build %q sent this back to the plan. Revise the plan to account for it:\n\n%s", title, text)
	}
}

// planSave replaces a plan thread's plan with the user's edit, typically a
// diagram redrawn by hand. The next plan turn revises this version. It is
// refused while a turn runs, since that turn would overwrite the edit.
func (d *Dispatcher) planSave(ctx context.Context, id contracts.ThreadID, plan string) (any, error) {
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return nil, err
	}
	if !st.Exists || !st.Planning() {
		return nil, fmt.Errorf("%w: thread %q is not a plan thread", domain.ErrInvalidCommand, id)
	}
	if strings.TrimSpace(plan) == "" {
		return nil, errors.New("plan is required")
	}
	if d.threadRunning(id) {
		return nil, fmt.Errorf("%w: the planner is revising this plan; edit it when the turn ends", domain.ErrInvalidCommand)
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdSharedContextSet, ThreadID: id,
		SharedContext: &contracts.SharedContextSet{Key: planContextKey, Value: plan, AuthorID: planEditor},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// planEditor is the shared-context author of a plan the user edited by hand.
const planEditor = contracts.AgentID("user")
