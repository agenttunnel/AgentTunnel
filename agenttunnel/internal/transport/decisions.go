package transport

import (
	"fmt"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// decisionsWaiting counts what waits on the human in the event log alone:
// pending agent questions, plus a review thread whose finished verdict the
// user has not read (finished, no running agents, unseen). PR approvals are
// spliced on top by thread.list when the caller opts in; they live in the
// forge cache, not the log.
func decisionsWaiting(st *domain.ThreadState, running int, unseen bool) int {
	n := pendingQuestions(st)
	// A review thread's verdict is a decision the user must acknowledge, and
	// it only counts once it finished: a review still reading the diff is
	// work in progress, not a question.
	if st.ReviewURL != "" && running == 0 && unseen {
		n++
	}
	return n
}

// approvalMark remembers when a thread's current PR review decision was
// first observed, so the approval leg clears once the user has looked at the
// thread since: a decision that stays lit until the PR merges stops meaning
// anything. The mark lives in the dispatcher, not the event log — the forge
// cache is already outside the log's authority, and a daemon restart merely
// re-arms the badge until the thread is viewed once.
type approvalMark struct {
	key string    // PR number + state + review, so a changed decision re-arms
	at  time.Time // when this key was first observed
}

// approvalWaiting reports whether a thread's open PR has a review decision
// (approved or changes requested) the user has not looked at. It reads the
// island's own forge cache (a slower TTL than the thread board's, because the
// pill is always on) on the thread's declared worktree only — a thread without
// one runs in the project checkout and must never trigger a forge fetch, and
// rows the island does not show (archived, orchestrator-owned) never ask.
func (d *Dispatcher) approvalWaiting(st *domain.ThreadState) bool {
	if d.decisionBoard == nil || st.Worktree == nil || st.Archived ||
		st.Owner.Normalized() == contracts.ThreadOwnerOrchestrator {
		return false
	}
	wd := worktree.Resolve(st.Worktree, "")
	if wd == "" {
		return false
	}
	snap, ok := d.decisionBoard.Peek(wd)
	if !ok || snap.Request == nil {
		return false
	}
	r := snap.Request
	if r.State != "open" || (r.Review != "approved" && r.Review != "changes_requested") {
		return false
	}
	return d.approvalObserved(st, r)
}

// approvalObserved stamps the first sighting of this exact decision and
// reports whether the user has opened the thread since: the approval leg
// counts until a view lands after the sighting, whatever markSeen's own
// turn-based stamp did with it.
func (d *Dispatcher) approvalObserved(st *domain.ThreadState, r *scm.Request) bool {
	key := fmt.Sprintf("%d/%s/%s", r.Number, r.State, r.Review)
	d.approvalMu.Lock()
	if d.approvalSeen == nil {
		d.approvalSeen = map[contracts.ThreadID]approvalMark{}
	}
	if d.approvalOpened == nil {
		d.approvalOpened = map[contracts.ThreadID]time.Time{}
	}
	mark, ok := d.approvalSeen[st.ID]
	if !ok || mark.key != key {
		mark = approvalMark{key: key, at: d.clock()}
		d.approvalSeen[st.ID] = mark
	}
	opened := d.approvalOpened[st.ID]
	d.approvalMu.Unlock()
	// Cleared exactly when a view happened after this decision was first
	// seen; a zero view time (never opened, or a pre-change daemon) counts.
	return !opened.After(mark.at)
}

// ackApprovals records that the user opened the thread — the approval leg's
// own acknowledgement, deliberately independent of the turn-based
// LastSeenAt stamp: markSeen records nothing when the thread's turn finished
// before its last view, yet an approval that arrived since must still clear
// the moment the thread is opened again.
func (d *Dispatcher) ackApprovals(id contracts.ThreadID) {
	d.approvalMu.Lock()
	defer d.approvalMu.Unlock()
	if d.approvalOpened == nil {
		d.approvalOpened = map[contracts.ThreadID]time.Time{}
	}
	d.approvalOpened[id] = d.clock()
}
