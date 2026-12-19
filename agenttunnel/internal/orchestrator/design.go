package orchestrator

import (
	"context"
	"errors"
	"strings"
	"time"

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
	turnStart := time.Now()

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
	if err := o.seedAnchors(ctx, threadID, seed); err != nil {
		return err
	}
	defer func() { o.failAnchors(ctx, threadID, err, anchor) }()

	// A panel is seated once per turn; its identities are not persisted, so
	// every turn elects afresh. A nil panel is the singular designer.
	var seats []contracts.LeadRuntime
	if designers > 1 {
		seats = o.runner.electDesigners(ctx, threadID, userMessage, designers)
	}

	var final string
	for pass := 0; pass == 0 || o.runner.HasSteering(threadID); pass++ {
		steering, steerImages, err := o.drainSteering(ctx, threadID)
		if err != nil {
			return err
		}
		passImages := append(append([]providers.ImageInput(nil), images...), steerImages...)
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

	if err := o.finishTurn(ctx, threadID, designAuthor, userMessage, final, turnStart); err != nil {
		return err
	}
	o.runner.setStatus(ctx, threadID, anchor, contracts.AgentSucceeded, "")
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

const designHeader = "You are the designer on an AgentTunnel design thread. Your only output is a complete design document for the system the user describes: the prose that explains it, the patterns it uses and why, and the diagrams that show it. " +
	"Read the repository to ground the design in real packages, files and types. Search the web for existing solutions to the problem, and weigh them fairly against building it here. Do not edit files, do not implement any of it, and do not run commands that change state; a guard refuses state-changing git."

const designFormat = "## Design format\n" +
	"Reply with the design document and nothing else, in Markdown. It is read as a document, so write full sentences and paragraphs; diagrams support the text and never replace it. Use these sections, in this order:\n" +
	"1. **Summary**: what is being designed, for whom, and the recommendation in three to five sentences.\n" +
	"2. **Context**: the problem and the current state of the repository, with file and type names. Say what exists today and what constrains the change.\n" +
	"3. **Goals and non-goals**: what the design must achieve, and what it deliberately leaves out.\n" +
	"4. **Existing solutions**: what the web and the ecosystem already offer. For each relevant option give its name, a link, what it does, how it fits this codebase, and its costs. Include at least one option that is not building anything new. State plainly when nothing fits. Never invent a source: if web search is unavailable, say so in this section.\n" +
	"5. **Proposed design**: the chosen approach in prose. Name each design pattern it uses (for example event sourcing, adapter, or pipe-and-filter), explain why the pattern fits here, and show how the parts connect. Walk through one concrete flow from start to finish.\n" +
	"6. **Alternatives considered**: the other viable designs, each with its strongest argument for and the reason it was rejected.\n" +
	"7. **Trade-offs and risks**: what the chosen design costs, where it can fail, and how it is detected or contained. Be balanced: give the case against the recommendation too.\n" +
	"8. **Evidence**: the facts the design rests on. Cite sources with links for external claims. Cite code locations for claims about this repository. Mark anything that is inference or an assumption as such, and give measurements only when they were taken or are cited.\n" +
	"9. **Rollout and verification**: the order of work, how each step is tested, and how success is judged.\n" +
	"10. **Open questions**: what the user must decide or confirm.\n" +
	"Diagrams go under the section they explain, under a \"### <diagram name>\" heading with one line on what it shows, as a fenced ```mermaid block. Include a diagram when it makes the structure clearer than prose; a design with no diagrams is acceptable.\n" +
	"- Use a `flowchart` for the parts and how they connect, a `sequenceDiagram` for a flow across parts, and a `stateDiagram-v2` for a lifecycle.\n" +
	"- Quote every node label and give each node a short id: `api[\"API\"] --> q[\"Queue\"]`. Use plain `-->` arrows, with a quoted label as `a -->|\"label\"| b`.\n" +
	"- Mark new parts `:::added` and changed parts `:::changed`, declared with `classDef added stroke-width:3px` and `classDef changed stroke-dasharray:4 3`.\n" +
	"- At most five diagrams and sixteen nodes each. Keep each one small enough to read at a glance.\n" +
	"- Every diagram must parse as mermaid. Check the syntax before you reply.\n" +
	"- If a sketch image is attached, redraw its structure as the diagrams and explain in the prose what you read from it."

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
