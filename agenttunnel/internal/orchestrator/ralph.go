package orchestrator

import (
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// The ralph loop re-runs a solo turn's request in fresh passes until the agent
// reports it complete. Each pass is already a fresh one-shot process, so the
// only state a pass carries forward is the previous pass's reply and what the
// agent left in the worktree.

// ralphDoneMarker is the line a ralph pass prints once its request is complete.
const ralphDoneMarker = "<promise>DONE</promise>"

// ralphMaxPasses caps one ralph turn. Hitting the cap ends the turn with the
// last pass's reply; it is the safety net for a request that never finishes.
const ralphMaxPasses = 10

// ralphDone reports whether a pass's reply declares the request complete.
func ralphDone(text string) bool { return strings.Contains(text, ralphDoneMarker) }

// ralphWaitsOnUser reports whether the thread holds an agent question no pass
// can answer. The loop stops there and leaves the question to the user.
func ralphWaitsOnUser(state domain.ThreadState) bool {
	for _, q := range state.Questions {
		if q.Status == domain.QuestionPending {
			return true
		}
	}
	return false
}

// ralphStrip removes the done marker so it never reaches the transcript.
func ralphStrip(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, ralphDoneMarker, ""))
}

// ralphNote is appended to every pass of a ralph turn. It states the loop and
// the done marker, and on later passes hands over the previous reply.
func ralphNote(pass int, previous string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n## Ralph loop\nThis request runs as a loop of up to %d passes. Work on it until it is fully complete; the worktree keeps what earlier passes did. When it is complete, end your reply with %s. Print that marker only when it is true.", ralphMaxPasses, ralphDoneMarker)
	if pass > 0 {
		fmt.Fprintf(&b, "\nThis is pass %d. The previous pass ended with:\n%s", pass+1, previous)
	}
	return b.String()
}
