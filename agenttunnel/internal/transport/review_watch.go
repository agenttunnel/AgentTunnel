package transport

import (
	"context"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// A review's checkout changes outside the agent too: a commit in a terminal, an
// edit in an editor, a rebase. No durable event records those, so the daemon
// watches each open review and pushes `review.changed` when its fingerprint
// moves. A client beats for each review it shows; a review nobody beats for
// stops costing git calls within one TTL, so a closed window costs nothing.
const (
	reviewWatchBeat = 20 * time.Second
	reviewWatchTTL  = 60 * time.Second
	reviewWatchTick = 2 * time.Second
)

type watchedReview struct {
	beat        time.Time
	fingerprint string
}

// reviewWatch is the set of reviews clients are showing. Its zero value is ready.
type reviewWatch struct {
	mu      sync.Mutex
	watched map[contracts.ThreadID]*watchedReview
}

// beat records that a client is showing a review. The first beat stores the
// fingerprint the client is about to read; later beats only renew the lease, so
// a change between two beats is still reported.
func (w *reviewWatch) beat(id contracts.ThreadID, fingerprint string, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watched == nil {
		w.watched = map[contracts.ThreadID]*watchedReview{}
	}
	if r := w.watched[id]; r != nil {
		r.beat = now
		return
	}
	w.watched[id] = &watchedReview{beat: now, fingerprint: fingerprint}
}

// live returns the watched reviews whose lease has not run out, and drops the rest.
func (w *reviewWatch) live(now time.Time) []contracts.ThreadID {
	w.mu.Lock()
	defer w.mu.Unlock()
	var ids []contracts.ThreadID
	for id, r := range w.watched {
		if now.Sub(r.beat) > reviewWatchTTL {
			delete(w.watched, id)
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// observe stores a review's new fingerprint and reports whether it moved.
func (w *reviewWatch) observe(id contracts.ThreadID, fingerprint string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.watched[id]
	if r == nil || r.fingerprint == fingerprint {
		return false
	}
	r.fingerprint = fingerprint
	return true
}

// reviewFingerprint is the checkout fingerprint of a review thread.
func (d *Dispatcher) reviewFingerprint(ctx context.Context, id contracts.ThreadID) (string, error) {
	st, err := d.reviewThread(ctx, id)
	if err != nil {
		return "", err
	}
	return gitdiff.CheckoutFingerprint(ctx, d.threadWorkdir(ctx, id), st.ReviewBase())
}

// reviewWatchBeat is the review.watch RPC: a client shows this review, so keep
// its checkout under watch.
func (d *Dispatcher) reviewWatchBeat(ctx context.Context, id contracts.ThreadID) (any, error) {
	fp, err := d.reviewFingerprint(ctx, id)
	if err != nil {
		return nil, err
	}
	d.watch.beat(id, fp, time.Now())
	return map[string]any{"threadId": id}, nil
}

// changedReviews re-fingerprints every watched review and returns the ones
// that moved since the last look.
func (d *Dispatcher) changedReviews(ctx context.Context, now time.Time) []contracts.ThreadID {
	var moved []contracts.ThreadID
	for _, id := range d.watch.live(now) {
		fp, err := d.reviewFingerprint(ctx, id)
		if err != nil {
			continue
		}
		if d.watch.observe(id, fp) {
			moved = append(moved, id)
		}
	}
	return moved
}

// FollowReviews pushes `review.changed` to every client when a watched
// review's checkout moves, until ctx ends.
func (s *Server) FollowReviews(ctx context.Context) {
	go func() {
		t := time.NewTicker(reviewWatchTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				for _, id := range s.disp.changedReviews(ctx, now) {
					s.NotifyAll("review.changed", map[string]any{"threadId": id})
				}
			}
		}
	}()
}

// registerReviewWatchHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerReviewWatchHandlers(m map[string]handler) {
	addHandler(m, "review.watch", d.rpcReviewWatch)
}

func (d *Dispatcher) rpcReviewWatch(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return d.reviewWatchBeat(ctx, p.ThreadID)
}
