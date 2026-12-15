package transport

import (
	"context"
	"fmt"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// threadNotFoundError is the one refusal for an RPC naming a thread the engine
// has never seen. It matches domain.ErrThreadNotFound, so callers that map
// errors to status codes treat it as a bad request, not a server fault.
type threadNotFoundError struct{ id contracts.ThreadID }

func (e threadNotFoundError) Error() string { return fmt.Sprintf("thread %q does not exist", e.id) }

func (e threadNotFoundError) Is(target error) bool { return target == domain.ErrThreadNotFound }

// requireThread loads a thread an RPC acts on. engine.State returns an empty
// state rather than failing for an unknown id, so Exists is the test; state
// errors pass through unchanged.
func (d *Dispatcher) requireThread(ctx context.Context, id contracts.ThreadID) (*domain.ThreadState, error) {
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		return nil, threadNotFoundError{id}
	}
	return st, nil
}
