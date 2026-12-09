package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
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

// The notebook keys the runner writes itself. A card replaces its key, so it
// must not take one of these (or ContextKey).
const (
	notesKey        = "notes"
	resultKeyPrefix = "result_"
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
	if title == notesKey || title == ContextKey || strings.HasPrefix(title, resultKeyPrefix) {
		return fmt.Errorf("%w: the title %q is reserved for the thread's own notes and results", ErrInvalidCard, title)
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

// SyncCard brings a card up to date after the user edited or removed one of its
// notebook entries, so the context graph never offers text agents no longer
// read. The card keeps its owner through a user's edit, and goes when its last
// entry does. A key that is not in the shared context is left alone.
func (r *Runner) SyncCard(ctx context.Context, threadID contracts.ThreadID, key string) error {
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return err
	}
	current, ok := st.Shared[key]
	if !ok {
		return nil
	}
	set := contracts.SharedContextSet{Key: key, AuthorID: st.SharedAuthors[key]}
	if entries := r.notebookFor(threadID).Get(key); len(entries) == 0 {
		set.Removed = true
	} else {
		last := entries[len(entries)-1]
		if last.Value == current {
			return nil
		}
		set.Value = last.Value
		if last.Author != contextstore.UserAuthor {
			set.AuthorID = contracts.AgentID(last.Author)
		}
	}
	return r.engine.Dispatch(ctx, contracts.Command{
		ID:            r.nextID(),
		Type:          contracts.CmdSharedContextSet,
		ThreadID:      threadID,
		SharedContext: &set,
	})
}

// RestoreCard shares a card again after an undo put its notebook entries back.
// The card takes its text and owner from the notebook's last entry, as SyncCard
// does, and a card whose text already matches is left alone.
func (r *Runner) RestoreCard(ctx context.Context, threadID contracts.ThreadID, key string) error {
	entries := r.notebookFor(threadID).Get(key)
	if len(entries) == 0 {
		return nil
	}
	last := entries[len(entries)-1]
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return err
	}
	if current, ok := st.Shared[key]; ok && current == last.Value {
		return nil
	}
	author := contracts.AgentID(last.Author)
	if last.Author == contextstore.UserAuthor {
		author = orchestratorAgentID
	}
	return r.engine.Dispatch(ctx, contracts.Command{
		ID:            r.nextID(),
		Type:          contracts.CmdSharedContextSet,
		ThreadID:      threadID,
		SharedContext: &contracts.SharedContextSet{Key: key, Value: last.Value, AuthorID: author},
	})
}
