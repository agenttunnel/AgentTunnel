package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// A solo agent's session is what "Resume in harness" continues in the
// harness CLI: after a turn the thread's only agent has a resume line.
func TestSoloAgentHasAResumeCommandAfterATurn(t *testing.T) {
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		return shRun(`printf '{"type":"text","sessionID":"ses_solo","text":"hello"}\n'`), nil
	})
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode})
	if _, err := r.ResumeCommand(ctx, "t1", leadAgentID(0)); err == nil {
		t.Fatal("a solo agent that has not run has nothing to resume")
	}
	beginTurn(t, eng, ctx, "turn", "do the thing")
	if err := New(r).RunTurn(ctx, "t1", "do the thing"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	line, err := r.ResumeCommand(ctx, "t1", leadAgentID(0))
	if err != nil {
		t.Fatalf("resume command: %v", err)
	}
	if !strings.HasSuffix(line, "opencode --session ses_solo") {
		t.Fatalf("resume command = %q, want it to continue ses_solo in opencode", line)
	}
}
