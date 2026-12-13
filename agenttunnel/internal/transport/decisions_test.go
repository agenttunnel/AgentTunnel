package transport

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
)

// reviewOn turns an existing thread into a review thread: solo runtime plus an
// open interview on a pull request, the durable shape the verdict leg reads.
func (f *seenFixture) reviewOn(id contracts.ThreadID) {
	f.t.Helper()
	on := true
	f.cmd(contracts.Command{
		Type:        contracts.CmdSoloRuntimeSet,
		ThreadID:    id,
		SoloRuntime: &contracts.SoloRuntimeSet{Runtime: contracts.LeadRuntime{Harness: contracts.HarnessClaude}},
	})
	f.cmd(contracts.Command{
		Type: contracts.CmdInterviewSet, ThreadID: id, Interview: &on,
		ReviewURL: "https://github.com/o/r/pull/7",
	})
}

// completeFinish ends the thread's only turn at the current clock, without
// creating the thread (finishTurn's create half).
func (f *seenFixture) completeFinish(id contracts.ThreadID) {
	f.t.Helper()
	f.cmd(contracts.Command{Type: contracts.CmdTurnStart, ThreadID: id, Text: "do work"})
	f.cmd(contracts.Command{
		Type: contracts.CmdTaskDispatch, ThreadID: id,
		Dispatch: &contracts.DispatchTask{AgentID: contracts.AgentID("agent-" + string(id)), Role: contracts.RoleOrchestrator},
	})
	f.cmd(contracts.Command{
		Type: contracts.CmdAgentStatusSet, ThreadID: id,
		Status: &contracts.AgentStatusChanged{AgentID: contracts.AgentID("agent-" + string(id)), Status: contracts.AgentSucceeded},
	})
}

// runningReview makes a review thread whose agent is mid-turn: the verdict is
// still being written, so nothing waits on the human yet.
func (f *seenFixture) runningReview(id contracts.ThreadID) {
	f.t.Helper()
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: id, Title: "Review in flight"})
	f.cmd(contracts.Command{Type: contracts.CmdTurnStart, ThreadID: id, Text: "review it"})
	f.cmd(contracts.Command{
		Type: contracts.CmdTaskDispatch, ThreadID: id,
		Dispatch: &contracts.DispatchTask{AgentID: contracts.AgentID("agent-" + string(id)), Role: contracts.RoleOrchestrator},
	})
	f.cmd(contracts.Command{
		Type: contracts.CmdAgentStatusSet, ThreadID: id,
		Status: &contracts.AgentStatusChanged{AgentID: contracts.AgentID("agent-" + string(id)), Status: contracts.AgentRunning},
	})
	f.reviewOn(id)
}

// listApprovals is f.list with the approvals leg opted in.
func (f *seenFixture) listApprovals() []ThreadSummary {
	f.t.Helper()
	res, err := f.disp.Handle(f.ctx, Request{ID: "list", Method: "thread.list", Params: json.RawMessage(`{"approvals":true}`)})
	if err != nil {
		f.t.Fatalf("thread.list: %v", err)
	}
	list, ok := res.([]ThreadSummary)
	if !ok {
		f.t.Fatalf("thread.list result = %T, want []ThreadSummary", res)
	}
	return list
}

// boardStub builds a forge cache whose every fetch answers instantly from a
// per-directory snapshot, and reports each directory it fetched.
func boardStub(snaps map[string]scm.Snapshot) (*scm.Board, chan string) {
	ran := make(chan string, 16)
	return scm.NewBoard(func(ctx context.Context, dir string) scm.Snapshot {
		select {
		case ran <- dir:
		default:
		}
		return snaps[dir]
	}, time.Hour), ran
}

// TestThreadListDecisions pins the pure decision legs on the thread.list row:
// a pending question waits on the human, and so does a finished review's
// unread verdict — but a review the user has seen, a review still reading the
// diff, and a plain finished-unseen thread's new output do not.
func TestThreadListDecisions(t *testing.T) {
	f := newSeenFixture(t)

	// A pending question: decisions counts questions.
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Asking"})
	f.cmd(contracts.Command{
		Type: contracts.CmdQuestionAsk, ThreadID: "t1",
		QuestionAsk: &contracts.QuestionAsked{QuestionID: "q1", Kind: contracts.QuestionText, Question: "Which db?"},
	})

	// A finished, never-viewed review thread: the verdict leg.
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t2", Title: "Verdict waiting"})
	f.reviewOn("t2")
	f.completeFinish("t2")

	// A finished review the user has read: no decision.
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t3", Title: "Verdict read"})
	f.reviewOn("t3")
	f.completeFinish("t3")

	// A review still running: the verdict is not written yet.
	f.runningReview("t4")

	// A plain finished-unseen thread: new output is unread, but it is not a
	// question for the human.
	f.finishTurn("t5", "Plain unseen")

	*f.clock = f.clock.Add(time.Hour)
	f.markSeen("t3")

	rows := f.byID(f.list())
	if got := rows["t1"]; got.Decisions != 1 || got.PendingQuestions != 1 {
		t.Fatalf("question thread decisions = %d pending = %d, want 1 and 1", got.Decisions, got.PendingQuestions)
	}
	if got := rows["t2"]; got.Decisions != 1 || got.PendingQuestions != 0 {
		t.Fatalf("unread verdict decisions = %d pending = %d, want 1 and 0", got.Decisions, got.PendingQuestions)
	}
	if got := rows["t2"]; !got.Unseen || got.ReviewURL == "" {
		t.Fatalf("unread verdict row unseen = %v reviewUrl = %q, want an unread review", got.Unseen, got.ReviewURL)
	}
	if got := rows["t3"]; got.Decisions != 0 {
		t.Fatalf("read verdict decisions = %d, want 0", got.Decisions)
	}
	if got := rows["t4"]; got.Decisions != 0 || got.RunningAgents == 0 {
		t.Fatalf("running review decisions = %d running = %d, want 0 and >0", got.Decisions, got.RunningAgents)
	}
	if got := rows["t5"]; got.Decisions != 0 || !got.Unseen {
		t.Fatalf("plain unseen decisions = %d unseen = %v, want 0 and true", got.Decisions, got.Unseen)
	}
}

// TestThreadListApprovals pins the opt-in PR leg: with {"approvals":true} a
// watched thread whose open PR is approved or changes-requested carries one
// more decision, stackable on a question, until the thread is viewed since the
// decision appeared; review_required, merged or PR-less worktrees and threads
// without a worktree never count; archived and orchestrator-owned rows never
// even ask the forge; and no fetch runs unless the caller asked for the leg.
func TestThreadListApprovals(t *testing.T) {
	f := newSeenFixture(t)
	// The approval marks and acks stamp the dispatcher's clock; driving both
	// clocks from one hand makes the seen-since rule observable.
	f.disp.clock = func() time.Time { return *f.clock }
	board, ran := boardStub(map[string]scm.Snapshot{
		"/wt-approved": {Status: scm.StatusReady, Request: &scm.Request{Number: 7, State: "open", Review: "approved"}},
		"/wt-changes":  {Status: scm.StatusReady, Request: &scm.Request{Number: 8, State: "open", Review: "changes_requested"}},
		"/wt-review":   {Status: scm.StatusReady, Request: &scm.Request{Number: 9, State: "open", Review: "review_required"}},
		"/wt-merged":   {Status: scm.StatusReady, Request: &scm.Request{Number: 10, State: "merged", Review: "approved"}},
		"/wt-none":     {Status: scm.StatusNone},
	})
	f.disp.decisionBoard = board

	wt := func(p string) *contracts.WorktreeRef {
		return &contracts.WorktreeRef{Path: p, Branch: "b", Base: "main"}
	}
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Approved", Worktree: wt("/wt-approved")})
	// The seen-since rule is only observable on a thread a view can stamp,
	// and markSeen records nothing without a completed turn.
	f.completeFinish("t1")
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t2", Title: "Changes requested", Worktree: wt("/wt-changes")})
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t3", Title: "Review required", Worktree: wt("/wt-review")})
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t4", Title: "Merged", Worktree: wt("/wt-merged")})
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t5", Title: "No PR", Worktree: wt("/wt-none")})
	// A worktree-less thread must never trigger a forge fetch for its
	// project checkout.
	f.finishTurn("t6", "No worktree")
	// The approval stacks on a question.
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t7", Title: "Question and approval", Worktree: wt("/wt-approved")})
	f.cmd(contracts.Command{
		Type: contracts.CmdQuestionAsk, ThreadID: "t7",
		QuestionAsk: &contracts.QuestionAsked{QuestionID: "q1", Kind: contracts.QuestionText, Question: "Which db?"},
	})
	// Rows the island does not show never ask the forge, even with PRs.
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t8", Title: "Archived", Worktree: wt("/wt-approved")})
	f.cmd(contracts.Command{Type: contracts.CmdArchiveSet, ThreadID: "t8", Archived: ptr(true)})
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t9", Title: "Orchestrator-owned", Owner: contracts.ThreadOwnerOrchestrator, Worktree: wt("/wt-changes")})
	// Viewed before the approval is ever sighted: the ack stamps the frozen
	// clock, the sighting comes at the same reading, and a decision we have
	// not seen cannot be pre-acked — so this one keeps counting (conservatively)
	// until it is opened again after the sighting.
	f.cmd(contracts.Command{Type: contracts.CmdThreadCreate, ThreadID: "t10", Title: "Read before the approval", Worktree: wt("/wt-approved")})
	f.completeFinish("t10")
	f.markSeen("t10")

	// Without the param the leg is off: nothing fetched, question only.
	rows := f.byID(f.list())
	if got := rows["t1"]; got.Decisions != 0 {
		t.Fatalf("approved PR counted without the approvals param: %d", got.Decisions)
	}
	if got := rows["t7"]; got.Decisions != 1 {
		t.Fatalf("question-only decisions = %d, want 1", got.Decisions)
	}
	select {
	case dir := <-ran:
		t.Fatalf("thread.list without approvals fetched %q", dir)
	default:
	}

	// With the param: the first peek fires one fetch per watched worktree,
	// and the values land once each refresh finishes. Each pass waits for the
	// next fetch to report — the typed signal — instead of a clock cadence.
	// The deadline is created once, outside the loop: a per-pass timer would
	// be reset every iteration and could never fire, letting a failing run
	// spin to the go test timeout. A passing run returns as soon as the cache
	// answers.
	f.listApprovals()
	fetched := map[string]bool{}
	pollDeadline := time.After(10 * time.Second)
	for {
		for {
			select {
			case dir := <-ran:
				fetched[dir] = true
				continue
			default:
			}
			break
		}
		rows = f.byID(f.listApprovals())
		if rows["t1"].Decisions == 1 && rows["t2"].Decisions == 1 && rows["t7"].Decisions == 2 {
			break
		}
		if len(fetched) == 5 {
			t.Fatalf("every fetch landed but decisions = t1:%d t2:%d t7:%d",
				rows["t1"].Decisions, rows["t2"].Decisions, rows["t7"].Decisions)
		}
		select {
		case dir := <-ran:
			fetched[dir] = true
		case <-pollDeadline:
			t.Fatalf("approvals never landed after %v", mapKeys(fetched))
		}
	}

	if got := rows["t3"]; got.Decisions != 0 {
		t.Fatalf("review_required counted as a decision: %d", got.Decisions)
	}
	if got := rows["t4"]; got.Decisions != 0 {
		t.Fatalf("merged PR counted as a decision: %d", got.Decisions)
	}
	if got := rows["t5"]; got.Decisions != 0 {
		t.Fatalf("PR-less worktree counted as a decision: %d", got.Decisions)
	}
	if got := rows["t6"]; got.Decisions != 0 {
		t.Fatalf("worktree-less thread counted as a decision: %d", got.Decisions)
	}
	if got := rows["t8"]; got.Decisions != 0 {
		t.Fatalf("archived thread counted as a decision: %d", got.Decisions)
	}
	if got := rows["t9"]; got.Decisions != 0 {
		t.Fatalf("orchestrator-owned thread counted as a decision: %d", got.Decisions)
	}
	// Exactly the watched worktrees were fetched — once each, and nothing
	// for the project checkout or the hidden rows.
	want := map[string]bool{"/wt-approved": true, "/wt-changes": true, "/wt-review": true, "/wt-merged": true, "/wt-none": true}
	deadline := time.After(10 * time.Second)
	for len(fetched) < len(want) {
		select {
		case dir := <-ran:
			if fetched[dir] {
				t.Fatalf("dir %q fetched twice", dir)
			}
			fetched[dir] = true
		case <-deadline:
			t.Fatalf("only %v reported a fetch", mapKeys(fetched))
		}
	}
	for dir := range want {
		if !fetched[dir] {
			t.Fatalf("dir %q never fetched; got %v", dir, mapKeys(fetched))
		}
	}

	// Viewing a thread after its decision was observed takes the approval
	// off the row: t1's PR was seen at the current clock, so a later view
	// clears it, while t7 (not opened) and t10 (opened before the sighting)
	// keep counting.
	*f.clock = f.clock.Add(time.Hour)
	f.markSeen("t1")
	rows = f.byID(f.listApprovals())
	if got := rows["t1"]; got.Decisions != 0 {
		t.Fatalf("approved PR kept counting after the thread was viewed: %d", got.Decisions)
	}
	if got := rows["t2"]; got.Decisions != 1 {
		t.Fatalf("unviewed thread lost its approval decision: %d", got.Decisions)
	}
	if got := rows["t7"]; got.Decisions != 2 {
		t.Fatalf("question+approval thread changed after an unrelated view: %d", got.Decisions)
	}
	if got := rows["t10"]; got.Decisions != 1 {
		t.Fatalf("thread opened before the sighting should keep its decision: %d", got.Decisions)
	}

	// The case markSeen's turn rule cannot handle: t2 has no completed turn,
	// so the engine records no view at all — the approval ack alone must
	// still take the decision off, exactly as the reviewer proved with a
	// thread whose turn was read before the approval arrived.
	f.markSeen("t2")
	rows = f.byID(f.listApprovals())
	if got := rows["t2"]; got.Decisions != 0 {
		t.Fatalf("changes-requested PR kept counting after a view the turn rule ignored: %d", got.Decisions)
	}
}

// ptr returns a pointer to b, for command fields that take one.
func ptr(b bool) *bool { return &b }

func mapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
