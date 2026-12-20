package transport

import (
	"context"
	"fmt"
	"sync"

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

// turnSlots gates one running turn per thread. A slot is held from Claim until
// Release; Cancel ends the turn's context but leaves the slot held, so a new
// turn cannot begin while a stopped one is still unwinding. The zero value is
// ready to use.
type turnSlots struct {
	mu   sync.Mutex
	runs map[contracts.ThreadID]turnRun
}

// turnRun is a thread's claimed turn slot: its context ends when the turn is
// stopped or finishes, and cancel ends it.
type turnRun struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// Claim takes the thread's slot for a turn running on ctx, and reports false
// when another turn already holds it.
func (s *turnSlots) Claim(id contracts.ThreadID, ctx context.Context, cancel context.CancelFunc) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, held := s.runs[id]; held {
		return false
	}
	if s.runs == nil {
		s.runs = map[contracts.ThreadID]turnRun{}
	}
	s.runs[id] = turnRun{ctx: ctx, cancel: cancel}
	return true
}

// Release frees the thread's slot once its turn has fully exited.
func (s *turnSlots) Release(id contracts.ThreadID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.runs, id)
}

// Cancel ends the running turn's context and reports whether one was held.
// The slot stays held until Release.
func (s *turnSlots) Cancel(id contracts.ThreadID) bool {
	s.mu.Lock()
	run, held := s.runs[id]
	s.mu.Unlock()
	if held {
		run.cancel()
	}
	return held
}

// Running reports whether a turn holds the thread's slot.
func (s *turnSlots) Running(id contracts.ThreadID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, held := s.runs[id]
	return held
}

// Context returns the running turn's context, if a turn holds the slot.
func (s *turnSlots) Context(id contracts.ThreadID) (context.Context, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, held := s.runs[id]
	return run.ctx, held
}
