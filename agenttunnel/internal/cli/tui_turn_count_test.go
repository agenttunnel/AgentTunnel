package cli

import (
	"strings"
	"testing"
)

// The footer's turn count moves as a start goes out, and a start the daemon
// refuses gives that bump back: the count still reads the turns that ran.
func TestTUITurnCountRollsBackWhenStartFails(t *testing.T) {
	s := tuiServer("th_1", "succeeded")
	tuiFailMethod(s, "thread.turn.start")
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	typeLine(run.keys, "start it")
	run.keys <- tuiKey{Kind: keyEnter}
	frame := run.term.waitNextDraw(t, containsLine("thread.turn.start: "))
	if strings.Contains(frame, "turn 1") {
		t.Fatalf("a refused start left the footer one turn ahead:\n%s", frame)
	}
}
