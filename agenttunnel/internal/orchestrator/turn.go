package orchestrator

import (
	"context"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// The four turn modes (team, solo, plan, design) own their policy, prompts and
// loop shape. The effects every mode performs the same way live here, so a
// turn reads: seedAnchors, defer failAnchors, a loop that calls drainSteering
// each pass, then finishTurn before the anchors are marked succeeded.

// seedAnchors records a turn's anchor agents in one Dispatch, then marks each
// running. Anchors are parentless orchestrator-role agents: the thread reads
// their status as the turn's.
func (o *Orchestrator) seedAnchors(ctx context.Context, threadID contracts.ThreadID, anchors []contracts.DispatchTask) error {
	if err := o.runner.Dispatch(ctx, threadID, anchors); err != nil {
		return err
	}
	for _, a := range anchors {
		o.runner.setStatus(ctx, threadID, a.AgentID, contracts.AgentRunning, "")
	}
	return nil
}

// failAnchors gives every anchor a terminal status when the turn returns err.
// Call it deferred, so failures, engine errors and a stop landing between
// passes all reach it. It detaches from the turn context so a cancelled turn
// can still record "turn stopped".
func (o *Orchestrator) failAnchors(ctx context.Context, threadID contracts.ThreadID, err error, anchors ...contracts.AgentID) {
	if err == nil {
		return
	}
	finishCtx := context.WithoutCancel(ctx)
	for _, id := range anchors {
		if ctx.Err() != nil {
			o.runner.setStatus(finishCtx, threadID, id, contracts.AgentCancelled, "turn stopped")
		} else {
			o.runner.setStatus(finishCtx, threadID, id, contracts.AgentFailed, err.Error())
		}
	}
}

// drainSteering takes the thread's queued steering for this pass. Draining is
// the moment the pass takes it: the transcript records that so the client can
// retire its pending style. Images steering carries join the turn's on the
// pass that weighs them.
func (o *Orchestrator) drainSteering(ctx context.Context, threadID contracts.ThreadID) ([]string, []providers.ImageInput, error) {
	entries := o.runner.DrainSteering(threadID)
	steering := make([]string, len(entries))
	var images []providers.ImageInput
	for i, entry := range entries {
		steering[i] = entry.Text
		images = append(images, entry.Images...)
	}
	if err := o.runner.recordSteeringTaken(ctx, threadID, entries); err != nil {
		return nil, nil, err
	}
	return steering, images, nil
}

// finishTurn makes a turn's result durable: the final message (skipped when
// blank), its knowledge card, and its deliverable. It runs before the anchors
// are marked succeeded, because a terminal anchor is the thread scheduler's
// "this turn is finished" signal and a dependent schedule must not compile the
// turn's results a beat too early.
func (o *Orchestrator) finishTurn(ctx context.Context, threadID contracts.ThreadID, author, userMessage, finalText string, turnStart time.Time) error {
	if strings.TrimSpace(finalText) != "" {
		if err := o.runner.engine.Dispatch(ctx, contracts.Command{
			ID:       o.runner.nextID(),
			Type:     contracts.CmdMessageAppend,
			ThreadID: threadID,
			Message:  &contracts.MessageSent{MessageID: o.runner.nextID(), Author: author, Text: finalText},
		}); err != nil {
			return err
		}
	}
	o.runner.fileTurnCard(ctx, threadID, userMessage, finalText, turnStart)
	o.runner.fileTurnDeliverable(ctx, threadID, turnStart, finalText)
	return nil
}
