package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// setRalph flips the ralph loop on a solo thread the way the transport does.
func setRalph(t *testing.T, eng *domain.Engine, ctx context.Context, on bool) {
	t.Helper()
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "ralph-set", Type: contracts.CmdRalphSet, ThreadID: "t1", Ralph: &on,
	}); err != nil {
		t.Fatal(err)
	}
}

// runRalphTurn runs one solo turn whose harness prints the done marker from
// pass donePass on (0 means never) and returns how many solo passes ran.
func runRalphTurn(t *testing.T, ralph bool, donePass int) (int32, domain.ThreadState) {
	t.Helper()
	var passes int32
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		if !strings.Contains(spec.Prompt, soloHeader) {
			return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"a title"}\n'`}, PromptVia: "stdin"}, nil
		}
		n := atomic.AddInt32(&passes, 1)
		reply := "still working"
		if donePass > 0 && int(n) >= donePass {
			reply = "finished <promise>DONE</promise>"
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", fmt.Sprintf(`printf '{"type":"text","text":%q}\n'`, reply)}, PromptVia: "stdin"}, nil
	})
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode})
	if ralph {
		setRalph(t, eng, ctx, true)
	}
	beginTurn(t, eng, ctx, "turn", "do the thing")
	if err := New(r).RunTurn(ctx, "t1", "do the thing"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	return atomic.LoadInt32(&passes), *state
}

// A ralph turn re-runs until a pass prints the done marker, and the marker
// stays out of the transcript.
func TestRalphLoopStopsWhenPassReportsDone(t *testing.T) {
	passes, state := runRalphTurn(t, true, 3)
	if passes != 3 {
		t.Fatalf("solo passes = %d, want 3", passes)
	}
	var reply string
	for _, m := range state.Messages {
		if m.Author == soloName {
			reply = m.Text
		}
	}
	if reply == "" || strings.Contains(reply, ralphDoneMarker) {
		t.Fatalf("final reply = %q, want the text without the done marker", reply)
	}
}

// A request that never reports done stops at the pass cap.
func TestRalphLoopStopsAtPassCap(t *testing.T) {
	passes, _ := runRalphTurn(t, true, 0)
	if passes != ralphMaxPasses {
		t.Fatalf("solo passes = %d, want the cap %d", passes, ralphMaxPasses)
	}
}

// With the loop off a turn is one pass, marker or not.
func TestRalphOffRunsOnePass(t *testing.T) {
	passes, _ := runRalphTurn(t, false, 0)
	if passes != 1 {
		t.Fatalf("solo passes = %d, want 1 with ralph off", passes)
	}
}

// runRalphPasses runs a ralph turn that finishes on its second pass and
// returns the solo passes' specs in order. With a session the harness names
// one, so the second pass resumes it; without one each pass is a fresh process.
func runRalphPasses(t *testing.T, session bool) []providers.SessionSpec {
	t.Helper()
	rec := &specRecorder{}
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		rec.add(spec)
		if spec.Role != contracts.RoleOrchestrator || strings.Contains(spec.Prompt, "Name this coding session") {
			return shRun(doneScript), nil
		}
		reply := "first pass reply"
		if len(rec.leads()) > 1 {
			reply = "finished " + ralphDoneMarker
		}
		frame := `printf '{"type":"text","text":%q}\n'` + "\n"
		if session {
			frame = `printf '{"type":"text","sessionID":"ses_solo","text":%q}\n'` + "\n"
		}
		return shRun(fmt.Sprintf(frame, reply)), nil
	})
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode})
	setRalph(t, eng, ctx, true)
	beginTurn(t, eng, ctx, "turn", "do the thing")
	if err := New(r).RunTurn(ctx, "t1", "do the thing"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	passes := rec.leads()
	if len(passes) != 2 {
		t.Fatalf("solo passes = %d, want 2", len(passes))
	}
	return passes
}

// A fresh pass knows nothing about the one before, so it is handed that reply.
func TestRalphFreshPassCarriesThePreviousReply(t *testing.T) {
	passes := runRalphPasses(t, false)
	first, second := passes[0], passes[1]
	if first.Resume || strings.Contains(first.Prompt, "The previous pass ended with") {
		t.Fatalf("first pass should start fresh: resume=%v\n%s", first.Resume, first.Prompt)
	}
	if !strings.Contains(second.Prompt, "first pass reply") || !strings.Contains(second.Prompt, "This is pass 2") {
		t.Fatalf("fresh second pass should carry the previous reply:\n%s", second.Prompt)
	}
}

// A pass that resumes a session is not shown the previous reply again: the
// session it resumes already holds it.
func TestRalphResumedPassIsNotRepeatedThePreviousReply(t *testing.T) {
	passes := runRalphPasses(t, true)
	first, second := passes[0], passes[1]
	if first.Resume || !strings.Contains(first.Prompt, ralphDoneMarker) {
		t.Fatalf("first pass should start fresh and state the loop: resume=%v\n%s", first.Resume, first.Prompt)
	}
	if !second.Resume || second.SessionID != "ses_solo" {
		t.Fatalf("second pass should resume ses_solo: resume=%v id=%q", second.Resume, second.SessionID)
	}
	if !strings.Contains(second.Prompt, "This is pass 2") || strings.Contains(second.Prompt, "first pass reply") {
		t.Fatalf("resumed second pass should state the loop without the previous reply:\n%s", second.Prompt)
	}
}

func TestRalphDoneAndStrip(t *testing.T) {
	if ralphDone("still going") || !ralphDone("ok "+ralphDoneMarker) {
		t.Fatal("ralphDone misreads the marker")
	}
	if got := ralphStrip("  all good\n" + ralphDoneMarker + "\n"); got != "all good" {
		t.Fatalf("ralphStrip = %q, want %q", got, "all good")
	}
}

// A pending agent question stops the loop: no pass can answer it for the user.
func TestRalphWaitsOnPendingQuestion(t *testing.T) {
	var s domain.ThreadState
	if ralphWaitsOnUser(s) {
		t.Fatal("a thread with no questions waits on the user")
	}
	s.Questions = []domain.Question{{Status: domain.QuestionAnswered}}
	if ralphWaitsOnUser(s) {
		t.Fatal("an answered question still stops the loop")
	}
	s.Questions = append(s.Questions, domain.Question{Status: domain.QuestionPending})
	if !ralphWaitsOnUser(s) {
		t.Fatal("a pending question did not stop the loop")
	}
}
