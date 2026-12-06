package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// A harness diagnostic on stderr is not the agent's answer: it must never be
// folded into the reply. Command Code prints its turn-cap warning there, and
// absorbing it put the CLI's words in the agent's mouth.
func TestReplyTextKeepsStderrOut(t *testing.T) {
	var text replyText
	text.add(providers.Event{Kind: contracts.LogText, Text: "Warning: Reached maximum conversation turns (100).\n", Stderr: true})
	text.add(providers.Event{Kind: contracts.LogText, Text: "Now add the textarea."})
	if got, want := text.String(), "Now add the textarea."; got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}
}

// A stderr line does not open a paragraph either: a warning between two chunks
// of one block must not split it.
func TestReplyTextStderrDoesNotBreakTheBlock(t *testing.T) {
	var text replyText
	text.add(providers.Event{Kind: contracts.LogText, Text: "Done, "})
	text.add(providers.Event{Kind: contracts.LogText, Text: "warning: falling back\n", Stderr: true})
	text.add(providers.Event{Kind: contracts.LogText, Text: "all good."})
	if got, want := text.String(), "Done, all good."; got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}
}

// Stderr text is logged as raw, so no client renders it as the reply being
// written, while the store still keeps the line for the activity log.
func TestRecordEventLogsStderrAsRaw(t *testing.T) {
	r, _, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	r.recordEvent(ctx, "t1", "agent-x", providers.Event{
		Kind: contracts.LogText, Text: "Warning: Reached maximum conversation turns (100).", Stderr: true,
	})
	entries := r.Logs().Entries("t1")
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want one", entries)
	}
	if entries[0].Kind != contracts.LogRaw {
		t.Fatalf("stderr logged as %q, want raw", entries[0].Kind)
	}
	if !strings.Contains(entries[0].Text, "Reached maximum conversation turns") {
		t.Fatalf("the diagnostic was dropped: %q", entries[0].Text)
	}
}
