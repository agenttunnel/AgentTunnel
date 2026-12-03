package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A context card is one entry of the thread's shared context: the key is its
// title, the value its text, and the author its owner. Cards are small on
// purpose; a long result belongs in a result_* entry, not on a card.
const (
	maxCardTitle = 80
	maxCardText  = 2000
	// maxCards bounds the hub the desktop ships whole with the thread.
	maxCards = 200
)

// ErrInvalidCard is a refused card: the agent sees why and can retry.
var ErrInvalidCard = errors.New("invalid context card")

// SaveContext saves a card for the calling agent, replacing an earlier card with
// the same title. It writes the notebook, so every agent's next prompt carries
// the card, and the shared-context event, so the thread's context view shows it
// at once. An empty author is the orchestrator.
func (r *Runner) SaveContext(ctx context.Context, threadID contracts.ThreadID, author contracts.AgentID, title, text string) error {
	title = strings.Join(strings.Fields(title), " ")
	text = strings.TrimSpace(text)
	if title == "" || text == "" {
		return fmt.Errorf("%w: a card needs a --name (its title) and --text", ErrInvalidCard)
	}
	if len([]rune(title)) > maxCardTitle {
		return fmt.Errorf("%w: the title is over %d characters", ErrInvalidCard, maxCardTitle)
	}
	if len([]rune(text)) > maxCardText {
		return fmt.Errorf("%w: the text is over %d characters; keep a card to one small piece of context", ErrInvalidCard, maxCardText)
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return err
	}
	if _, exists := st.Shared[title]; !exists && len(st.SharedOrder) >= maxCards {
		return fmt.Errorf("%w: the thread already holds %d cards", ErrInvalidCard, maxCards)
	}
	if author == "" {
		author = orchestratorAgentID
	}
	r.notebookFor(threadID).Set(title, text, string(author))
	return r.engine.Dispatch(ctx, contracts.Command{
		ID:            r.nextID(),
		Type:          contracts.CmdSharedContextSet,
		ThreadID:      threadID,
		SharedContext: &contracts.SharedContextSet{Key: title, Value: text, AuthorID: author},
	})
}
