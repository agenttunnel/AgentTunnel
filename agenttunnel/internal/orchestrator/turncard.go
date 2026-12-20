package orchestrator

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/knowledge"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// minDeliverable is the shortest closing report filed as a deliverable card:
// below it a reply is chat ("done", "hi"), not output a later thread builds on.
const minDeliverable = 200

// turnCardKinds names the card a finished turn files, by the thread's mode:
// a design or plan thread's document, a review's findings, and any other
// turn's closing report as its deliverable.
var turnCardKinds = map[contracts.ThreadMode]string{
	contracts.ModeDesign:    knowledge.KindDesign,
	contracts.ModePlan:      knowledge.KindPlan,
	contracts.ModeImplement: knowledge.KindDeliverable,
	contracts.ModeReview:    knowledge.KindFinding,
}

// fileTurnCard files a finished turn's output in the knowledge graph as one
// card, summarized from the output and attributed to the thread. A General
// thread belongs to no project and files nothing; so does a short chat reply.
// A failed write is logged, never the turn's failure.
func (r *Runner) fileTurnCard(ctx context.Context, threadID contracts.ThreadID, userMessage, output string, turnStart time.Time) {
	output = strings.TrimSpace(output)
	if r.knowledge == nil || output == "" {
		return
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st.General {
		return
	}
	kind := turnCardKinds[st.Mode()]
	if kind == knowledge.KindDeliverable && len(output) < minDeliverable {
		return
	}
	if kind == knowledge.KindDeliverable || kind == knowledge.KindFinding {
		output = closingReport(output, turnSteps(r.logs.AllAgentEntries(threadID, leadAgentID(0)), turnStart, time.Time{}))
	}
	title := st.Title
	if isDefaultTitle(title) {
		title = userMessage
	}
	title = cardTitle(strings.Join(strings.Fields(title), " "))
	_, err = r.knowledge.Add(knowledge.Node{
		Kind: kind, Title: title, Body: clipNote(output, cardBodyRunes),
		ProjectID: st.ProjectID, ThreadID: string(threadID), Author: "orchestrator",
	})
	if err != nil && r.audit != nil {
		r.audit("knowledge.turn-card", map[string]any{"threadId": string(threadID), "error": err.Error()})
	}
}

// closingReport is what an agent said after its last tool call: a reply holds
// everything it said, and the running commentary before that point is no use to
// a later thread. A reply with no report of its own after it is kept whole.
func closingReport(output string, steps []providers.Step) string {
	for _, s := range slices.Backward(steps) {
		said := strings.TrimSpace(s.Text)
		if len(s.Calls) == 0 || said == "" {
			continue
		}
		if i := strings.LastIndex(output, said); i >= 0 {
			if report := strings.TrimSpace(output[i+len(said):]); len(report) >= minDeliverable {
				return report
			}
		}
		break
	}
	return output
}

// cardBodyRunes bounds a card's body so that, at four bytes a rune and with
// clipNote's marker, it stays under the graph's byte bound.
const cardBodyRunes = knowledge.MaxBody/4 - 64

// cardTitle cuts a card title to the graph's byte bound at a rune boundary.
func cardTitle(title string) string {
	if len(title) <= knowledge.MaxTitle {
		return title
	}
	return strings.ToValidUTF8(title[:knowledge.MaxTitle-len("…")], "") + "…"
}
