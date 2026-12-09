package orchestrator

import (
	"context"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/knowledge"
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
func (r *Runner) fileTurnCard(ctx context.Context, threadID contracts.ThreadID, userMessage, output string) {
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
