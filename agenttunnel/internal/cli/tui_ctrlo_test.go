package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// ctrl+o belongs to the thread's cards: a registered tab that owns its keys
// keeps it, so the hidden thread's card does not change under the tab.
func TestTUICtrlOLeavesTheCardAloneUnderATab(t *testing.T) {
	tuiTestRegistry(t, notesView())
	var out []string
	for i := range 30 {
		out = append(out, fmt.Sprintf("out %02d", i))
	}
	s := tuiServer("th_1", "succeeded")
	s.results["thread.logs"] = []contracts.LogEntry{
		tuiToolLine(tuiTestClock(), contracts.LogRaw, "c1", contracts.ToolDone, strings.Join(out, "\n"), contracts.ToolCall{}),
	}
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("ctrl+o expand"))

	run.keys <- tuiKey{Kind: keyTab}
	run.term.waitNextDraw(t, containsLine("notes body loaded"))
	run.keys <- tuiKey{Kind: keyCtrlO}
	// A key the tab owns is the barrier: ctrl+o was handled before it.
	run.keys <- tuiKey{Kind: keyRune, Rune: 'x'}
	frame := run.term.waitNextDraw(t, containsLine("notes body x-pressed"))
	if strings.Contains(frame, "no long tool output") {
		t.Fatalf("ctrl+o flashed over the tab:\n%s", frame)
	}

	run.keys <- tuiKey{Kind: keyEsc}
	frame = run.term.waitNextDraw(t, containsLine("✓ tool"))
	if !strings.Contains(frame, "ctrl+o expand") {
		t.Fatalf("ctrl+o toggled the hidden card while a tab was open:\n%s", frame)
	}
}
