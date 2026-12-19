package orchestrator

import (
	"context"
	"errors"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

const (
	// designName is the roster name of a design thread's anchor agent, the same
	// role planName plays for a plan turn.
	designName = "design"
	// designAuthor is the transcript author of a design the designer returned.
	designAuthor = "design"
	// designKey is the shared-context key holding the thread's current design:
	// the document the next turn revises and the design tab renders.
	designKey = "design"
	// designMessageClip is how much of a design the conversation history keeps
	// when a later turn reads it back.
	designMessageClip = 12000
)

// runDesignTurn executes one user turn on a design thread. One designer reads
// the repository and answers with a design: markdown whose diagrams are the
// artifact. The design is kept in shared context so the next turn revises it,
// and posted to the transcript. The designer is confined to read-only git, and
// steering earns another round that revises the design it just wrote.
//
// A thread that asks for more designers gets a panel instead: Autopilot
// elects the designers for this turn, each proposes a design, they debate
// until they converge, and a facilitator synthesizes the one agreed design.
// Whenever no panel seats — Autopilot off, in shadow, errored, or short of
// models — the turn is exactly the singular one above.
func (o *Orchestrator) runDesignTurn(ctx context.Context, threadID contracts.ThreadID, userMessage string, images []providers.ImageInput, rt contracts.LeadRuntime, designers int) (err error) {
	defer o.runner.curator.wait(threadID)

	state, err := o.runner.engine.State(ctx, threadID)
	if err != nil {
		return err
	}
	retitle := o.startTitle(threadID, state.Title, userMessage)

	// The anchor rides the lead-seed shape (see runPlanTurn); the designer is
	// its only child.
	anchor := leadAgentID(0)
	seed := []contracts.DispatchTask{{
		AgentID: anchor,
		Name:    designName,
		Role:    contracts.RoleOrchestrator,
		Task:    userMessage,
		Harness: rt.Harness,
		Model:   rt.Model,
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

	// A panel is seated once per turn; its identities are not persisted, so
	// every turn elects afresh. A nil panel is the singular designer.
	var seats []contracts.LeadRuntime
	if designers > 1 {
		seats = o.runner.electDesigners(ctx, threadID, userMessage, designers)
	}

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
		in := designInput{
			History:  renderHistory(withoutDesigns(priorMessages(state, userMessage))),
			Request:  userMessage,
			Steering: steering,
			Current:  state.Shared[designKey],
		}
		var design, note string
		if len(seats) >= 2 {
			design, note, err = o.collaborativeDesignRound(ctx, threadID, anchor, in, seats, passImages)
		} else {
			design, err = o.designRound(ctx, threadID, anchor, in, rt, passImages)
		}
		if err != nil {
			return err
		}
		o.runner.setSharedContext(ctx, threadID, designKey, design, "")
		final = design + note
	}

	o.runner.setStatus(ctx, threadID, anchor, contracts.AgentSucceeded, "")
	if err := o.runner.engine.Dispatch(ctx, contracts.Command{
		ID:       o.runner.nextID(),
		Type:     contracts.CmdMessageAppend,
		ThreadID: threadID,
		Message:  &contracts.MessageSent{MessageID: o.runner.nextID(), Author: designAuthor, Text: final},
	}); err != nil {
		return err
	}
	o.runner.fileTurnCard(ctx, threadID, userMessage, final)
	retitle(final)
	return nil
}

// designRound has the designer draw one design for this pass.
func (o *Orchestrator) designRound(ctx context.Context, threadID contracts.ThreadID, anchor contracts.AgentID, in designInput, rt contracts.LeadRuntime, images []providers.ImageInput) (string, error) {
	task := contracts.DispatchTask{
		AgentID:       "agent-design-1",
		ParentAgentID: anchor,
		Name:          "designer",
		Role:          contracts.RoleDesigner,
		Task:          in.Request,
		Harness:       rt.Harness,
		Model:         rt.Model,
	}
	if err := o.runner.Dispatch(ctx, threadID, []contracts.DispatchTask{task}); err != nil {
		return "", err
	}
	o.runner.setStatus(ctx, threadID, task.AgentID, contracts.AgentRunning, "")

	prompt := buildDesignPrompt(in) + o.imagesFor(rt.Harness, images)
	var text string
	_, err := o.runner.recovering(ctx, threadID, task.AgentID, task.Task, rt, func(rt contracts.LeadRuntime, note string) (err error) {
		text, err = o.runner.runSession(ctx, threadID, task.AgentID, contracts.RoleDesigner, "designer", rt, prompt+note, images, 0, new(sessionRun))
		return err
	})
	finishCtx := context.WithoutCancel(ctx)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.Canceled):
		o.runner.setStatus(finishCtx, threadID, task.AgentID, contracts.AgentCancelled, "turn stopped")
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	case err != nil:
		o.runner.setStatus(finishCtx, threadID, task.AgentID, contracts.AgentFailed, err.Error())
		return "", err
	case strings.TrimSpace(text) == "":
		o.runner.setStatus(finishCtx, threadID, task.AgentID, contracts.AgentFailed, "no design returned")
		return "", errors.New("designer returned no design")
	}
	o.runner.setStatus(finishCtx, threadID, task.AgentID, contracts.AgentSucceeded, "")
	return strings.TrimSpace(text), nil
}

// withoutDesigns drops posted designs from a history the designer reads: the
// current design travels in its own section, and older revisions are noise.
func withoutDesigns(messages []domain.Message) []domain.Message {
	out := make([]domain.Message, 0, len(messages))
	for _, m := range messages {
		if m.Author != designAuthor {
			out = append(out, m)
		}
	}
	return out
}

// designInput is what the designer needs to know about the turn.
type designInput struct {
	History  string
	Request  string
	Steering []string
	// Current is the design this turn revises; empty for the first design.
	Current string
	// Lens gives a collaborative seat its angle; empty for the singular
	// designer, whose prompt is unchanged.
	Lens string
}

const designHeader = "You are the designer on an AgentTunnel design thread. Your only output is a design: a short piece of prose and the diagrams that show the system the user describes. " +
	"Read the repository to ground the diagrams in real packages, files and types. Do not edit files, do not implement any of it, and do not run commands that change state; a guard refuses state-changing git."

const designFormat = "## Design format\n" +
	"Reply with the design and nothing else, in Markdown: one sentence saying what the design is for, then one or more diagrams. " +
	"Each diagram sits under a \"### <diagram name>\" heading with one line on what it shows, and is a fenced ```mermaid block.\n" +
	"- Use a `flowchart` for the parts and how they connect, a `sequenceDiagram` for a flow across parts, and a `stateDiagram-v2` for a lifecycle.\n" +
	"- Quote every node label and give each node a short id: `api[\"API\"] --> q[\"Queue\"]`. Use plain `-->` arrows, with a quoted label as `a -->|\"label\"| b`.\n" +
	"- Mark new parts `:::added` and changed parts `:::changed`, declared with `classDef added stroke-width:3px` and `classDef changed stroke-dasharray:4 3`.\n" +
	"- At most five diagrams and sixteen nodes each. Keep each one small enough to read at a glance.\n" +
	"- Every diagram must parse as mermaid. Check the syntax before you reply.\n" +
	"- If a sketch image is attached, redraw its structure as the diagrams and say in the prose what you read from it."

const designRevisionFormat = "When you revise a design, keep the user's hand edits to the diagrams: treat the current design as their intent, and change only what the request changes."

// buildDesignPrompt assembles the designer's prompt: the header, the
// conversation, the design being revised, the request and steering, then the
// format.
func buildDesignPrompt(in designInput) string {
	var b strings.Builder
	b.WriteString(designHeader)
	if strings.TrimSpace(in.Lens) != "" {
		b.WriteString("\n\n")
		b.WriteString(in.Lens)
	}
	if strings.TrimSpace(in.History) != "" {
		b.WriteString("\n\n## Conversation so far\n")
		b.WriteString(in.History)
	}
	if strings.TrimSpace(in.Current) != "" {
		b.WriteString("\n\n## Current design\n")
		b.WriteString(in.Current)
		b.WriteString("\n\nThe request below changes this design. Revise it; do not start over unless the request overturns it.")
	}
	b.WriteString("\n\n## Request\n")
	b.WriteString(in.Request)
	if len(in.Steering) > 0 {
		b.WriteString("\n\n")
		b.WriteString(soloSteeringSection(in.Steering))
	}
	b.WriteString("\n\n")
	b.WriteString(designFormat)
	if strings.TrimSpace(in.Current) != "" {
		b.WriteString("\n\n")
		b.WriteString(designRevisionFormat)
	}
	return b.String()
}
