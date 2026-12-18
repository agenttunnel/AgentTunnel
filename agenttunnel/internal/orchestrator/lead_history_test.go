package orchestrator

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

const heading = "## Conversation so far"

// A lead that resumes the session holding the conversation is not sent it
// again; one whose session missed a message is.
func TestResumedLeadIsNotSentHistoryItHolds(t *testing.T) {
	rec := &specRecorder{}
	r, eng, ctx := newHarnessInvoking(t, func(s providers.SessionSpec) (providers.CommandSpec, error) {
		rec.add(s)
		if s.Role != contracts.RoleOrchestrator {
			return shRun(doneScript), nil
		}
		return shRun(leadDispatchPass(len(rec.all()))), nil
	})
	turn := func(id, text string) []providers.SessionSpec {
		t.Helper()
		before := len(rec.leads())
		beginTurn(t, eng, ctx, id, text)
		if err := New(r).RunTurn(ctx, "t1", text); err != nil {
			t.Fatal(err)
		}
		return rec.leads()[before:]
	}
	turn("m1", "FIRST-REQUEST")
	for i, s := range turn("m2", "second") {
		if !s.Resume || strings.Contains(s.Prompt, heading) {
			t.Fatalf("pass %d: resume=%v, history sent again", i, s.Resume)
		}
	}

	// Someone else spoke between the turns: the session does not hold it.
	if err := eng.Dispatch(ctx, contracts.Command{ID: "x", Type: contracts.CmdMessageAppend, ThreadID: "t1",
		Message: &contracts.MessageSent{MessageID: "x", Author: "subthread", Text: "MISSED"}}); err != nil {
		t.Fatal(err)
	}
	passes := turn("m3", "third")
	if !strings.Contains(passes[0].Prompt, "MISSED") {
		t.Fatal("the lead was not sent the message its session missed")
	}
	for i, s := range passes[1:] {
		if strings.Contains(s.Prompt, heading) {
			t.Fatalf("pass %d was sent the history its first pass already had", i+1)
		}
	}
}

// A resume that fails falls back to a fresh session, which needs the history.
func TestLeadFallbackCarriesHistory(t *testing.T) {
	split := SplitPrompt{Static: "S", Dynamic: "WITH-HISTORY", Resumed: "WITHOUT"}
	base := providers.SessionSpec{Harness: contracts.HarnessOpenCode, Model: "m"}
	held := &contracts.AgentSession{ID: "s", Harness: base.Harness, Model: "m"}
	if got := passSpec(base, held, split).Prompt; strings.Contains(got, "WITH-HISTORY") {
		t.Fatalf("resumed prompt = %q", got)
	}
	if got := passSpec(base, nil, split).Prompt; got != "WITH-HISTORY" {
		t.Fatalf("fresh prompt = %q", got)
	}
}

// Asking for the report's missing visual runs in a session of its own. The next
// turn must resume the one that did the work.
func TestFluidFollowUpKeepsTheLeadSession(t *testing.T) {
	r, eng, ctx := newHarnessInvoking(t, func(s providers.SessionSpec) (providers.CommandSpec, error) {
		if strings.Contains(s.Prompt, "has no ```fluid block") {
			return shRun("printf '{\"type\":\"text\",\"sessionID\":\"ses_fluid\",\"text\":\"```fluid\\\\n<b>ok</b>\\\\n```\"}\\n'"), nil
		}
		return shRun(`printf '{"type":"text","sessionID":"ses_lead","text":"report"}\n'`), nil
	})
	r.settings.SetFluidUI(true)
	beginTurn(t, eng, ctx, "m1", "go")
	if err := New(r).RunTurn(ctx, "t1", "go"); err != nil {
		t.Fatal(err)
	}
	st, _ := eng.State(ctx, "t1")
	if last := st.Messages[len(st.Messages)-1].Text; !hasFluidBlock(last) {
		t.Fatalf("test setup: the follow-up did not run: %q", last)
	}
	if a := st.Agents[leadAgentID(0)]; a.HarnessSession != "ses_lead" || !strings.HasPrefix(a.SessionCovers, leadCovers) {
		t.Fatalf("session = %q covering %q, want ses_lead", a.HarnessSession, a.SessionCovers)
	}
}

// With Autopilot off, size decides: tool output counts, the compacted turn runs
// from the digest, and the turn after it continues the new session.
func TestLargeConversationCompactsWithoutAutopilot(t *testing.T) {
	r, eng, ctx, log := compactHarness(t)
	var tick atomic.Int64
	clock := func() time.Time { return time.Unix(tick.Add(1), 0).UTC() }
	eng.SetClock(clock)
	r.clock = clock
	setSoloRuntime(t, eng, ctx, opencode("m"))
	turn := func(id string) providers.SessionSpec {
		t.Helper()
		before := len(dialogRuns(log.snapshot()))
		beginTurn(t, eng, ctx, id, "request "+id)
		if err := New(r).RunTurn(ctx, "t1", "request "+id); err != nil {
			t.Fatal(err)
		}
		return dialogRuns(log.snapshot())[before]
	}
	turn("m1")
	st, _ := eng.State(ctx, "t1")
	at := st.Messages[0].At
	for i := range compactRuleBytes/recordOutputClip + 1 {
		id := fmt.Sprintf("call%d", i)
		for _, e := range []contracts.LogEntry{
			{AgentID: leadAgentID(0), Kind: contracts.LogTool, Text: "cat", Tool: &contracts.ToolCall{ID: id, Name: "Bash"}, At: at},
			{AgentID: leadAgentID(0), Text: strings.Repeat("o", recordOutputClip), Tool: &contracts.ToolCall{ID: id, Name: "Bash"}, At: at},
		} {
			if err := r.logs.Append("t1", e); err != nil {
				t.Fatal(err)
			}
		}
	}
	if s := turn("m2"); s.Resume || !strings.Contains(s.Prompt, "request m1") {
		t.Fatalf("the turn was not run from the digest: resume=%v", s.Resume)
	}
	if st, _ = eng.State(ctx, "t1"); st.CompactedTurn != 2 {
		t.Fatalf("compacted turn = %d, want 2", st.CompactedTurn)
	}
	if s := turn("m3"); !s.Resume {
		t.Fatal("the turn after a compaction was compacted again instead of resuming")
	}
}
