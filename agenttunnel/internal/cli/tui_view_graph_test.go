package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// The graph view: the roster renders the spawn tree with runtime, task and
// waits, the mailbox arcs fold to pairs with counts, and the snapshot only
// re-reads when a graph-relevant event bumped the seq.

func graphRosterScript() []map[string]any {
	return []map[string]any{
		{
			"agent": map[string]any{
				"id": "agent-orchestrator", "parentAgentId": "", "role": "orchestrator",
				"status": "running", "harness": "claude", "model": "opus", "task": "Run the release pass",
			},
		},
		{
			"agent": map[string]any{
				"id": "agent-exec-1", "parentAgentId": "agent-orchestrator", "role": "executor",
				"status": "succeeded", "harness": "codex", "model": "gpt-5",
				"task":      "Fix the parser",
				"dependsOn": []string{"agent-exec-2"},
			},
		},
		{
			"agent": map[string]any{
				"id": "agent-exec-2", "parentAgentId": "agent-orchestrator", "role": "executor",
				"status": "pending", "harness": "codex", "model": "",
			},
		},
	}
}

func graphMailboxScript() []tuiMailboxRow {
	return []tuiMailboxRow{
		{From: "agent-exec-2", To: "agent-exec-1", Body: "first ping", At: time.Unix(1, 0)},
		{From: "agent-exec-2", To: "agent-exec-1", Body: "done, over to you", At: time.Unix(2, 0)},
		{From: "agent-exec-1", To: "agent-orchestrator", Body: "parser fixed", At: time.Unix(3, 0)},
	}
}

// A fixture roster renders its tree — agents under their spawner, the task
// and waits — and the mailbox folds to arcs with counts and the newest body.
func TestTUIGraphRendersTreeAndArcs(t *testing.T) {
	view, ok := tuiViewByID(tuiViewGraph)
	if !ok {
		t.Fatal("the graph view is not registered")
	}
	tuiTestRegistry(t, view)
	var roster []tuiGraphRosterEntry
	raw, _ := json.Marshal(graphRosterScript())
	if err := json.Unmarshal(raw, &roster); err != nil {
		t.Fatal(err)
	}
	rows, nodeAt := tuiGraphTreeRows(roster)
	var tree strings.Builder
	for i, row := range rows {
		if row == nil {
			tree.WriteString("<blank>\n")
			continue
		}
		tree.WriteString(row.plain() + "  [" + nodeAt[i] + "]\n")
	}
	for _, want := range []string{
		"● agent-orchestrator  running",
		"orchestrator · claude/opus",
		"Run the release pass",
		"├ ● agent-exec-1  succeeded",
		"Fix the parser",
		"⇢ waits on agent-exec-2",
		"└ ● agent-exec-2  pending",
	} {
		if !strings.Contains(tree.String(), want) {
			t.Fatalf("tree missing %q:\n%s", want, tree.String())
		}
	}
	if len(nodeAt) == 0 || nodeAt[0] != "agent-orchestrator" {
		t.Fatalf("the rows do not name their agents: %v", nodeAt)
	}

	arcs := tuiGraphArcs(graphMailboxScript())
	if len(arcs) != 2 {
		t.Fatalf("arcs = %+v, want two pairs", arcs)
	}
	if arcs[0].from != "agent-exec-2" || arcs[0].to != "agent-exec-1" || arcs[0].count != 2 || arcs[0].last != "done, over to you" {
		t.Fatalf("first arc = %+v", arcs[0])
	}
	mailRows, _ := tuiGraphMailboxRows(arcs)
	var mailbox strings.Builder
	for _, row := range mailRows {
		if row != nil {
			mailbox.WriteString(row.plain() + "\n")
		}
	}
	if !strings.Contains(mailbox.String(), "agent-exec-2 → agent-exec-1  (2)") || !strings.Contains(mailbox.String(), "done, over to you") {
		t.Fatalf("mailbox rows:\n%s", mailbox.String())
	}
}

// waitRosterTick waits until the graph view's poll cadence has run at least
// one more roster read — the view's own clock, so a snapshot that should not
// happen can be observed without sleeping.
func waitRosterTick(t *testing.T, s *scriptedServer) int {
	t.Helper()
	before := tuiCallCount(s, "agents.list")
	waitMoreCalls(t, s, "agents.list", before)
	return tuiCallCount(s, "agents.list")
}

// A graph-relevant event bumps the seq and queues exactly one snapshot
// re-read; an output-only event queues none.
func TestTUIGraphSnapshotRefetch(t *testing.T) {
	view, ok := tuiViewByID(tuiViewGraph)
	if !ok {
		t.Fatal("the graph view is not registered")
	}
	tuiTestRegistry(t, view)
	s := tuiServer("th_1", "idle")
	s.results["agents.list"] = graphRosterScript()
	s.results["thread.get"] = map[string]any{"exists": true, "mailbox": graphMailboxScript()}
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	run.keys <- tuiKey{Kind: keyTab}
	frame := run.term.waitNextDraw(t, containsLine("● agent-orchestrator"))
	for _, want := range []string{"Graph · the tui job", "agent-exec-2 → agent-exec-1  (2)", "⇢ waits on agent-exec-2"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("graph frame missing %q:\n%s", want, frame)
		}
	}
	threadReads := tuiCallCount(s, "thread.get")

	// A dispatched task bumps the seq; the poll tick that follows re-reads
	// the snapshot.
	s.queue(threadFrame{threadID: "th_1", typ: contracts.EvtTaskDispatched, payload: contracts.TaskDispatched{
		AgentID: "agent-exec-2", Role: "executor", Task: "one more thing",
	}})
	s.push(t)
	waitMoreCalls(t, s, "thread.get", threadReads)
	after := tuiCallCount(s, "thread.get")

	// A later poll tick must not read again: the read above consumed the
	// bump. The roster read is the view's clock.
	waitRosterTick(t, s)
	if got := tuiCallCount(s, "thread.get"); got != after {
		t.Fatalf("one seq bump caused %d snapshot reads, want exactly one", got-threadReads)
	}

	// An output-only event does not bump the seq, so the ticks that follow it
	// read nothing.
	s.queue(threadFrame{threadID: "th_1", typ: contracts.EvtAgentOutput, payload: contracts.AgentOutput{
		AgentID: "agent-exec-2", Kind: contracts.LogText, Text: "streaming a long answer",
	}})
	s.push(t)
	waitRosterTick(t, s)
	waitRosterTick(t, s)
	if got := tuiCallCount(s, "thread.get"); got != after {
		t.Fatalf("an output event caused %d snapshot reads, want none", got-after)
	}
}
