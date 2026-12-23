package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// fullLeadPrompt turns on every optional lead section so the static half is
// exercised at its largest; the volatile inputs vary between passes.
func fullLeadPrompt(shared, roster string, pass int, steering []string, peers string) OrchestratorPrompt {
	return OrchestratorPrompt{
		Role:              contracts.Role{SystemPrompt: "lead role"},
		UserMessage:       "USER-REQUEST",
		History:           "- user: earlier message",
		Inherited:         "INHERITED-CONTEXT",
		Shared:            shared,
		Roster:            roster,
		PendingSpawns:     "",
		PeerMessages:      peers,
		PeerMailbox:       true,
		Subthreads:        true,
		DependencyThreads: "- thread-abc: upstream\n",
		Team:              "TEAM-BRIEF",
		Pass:              pass,
		Steering:          steering,
		Steer:             true,
		AgentLogs:         true,
		Revive:            true,
		RuntimeChoices:    "- harness fake: model-x\n",
		RoleChoices:       "planner|executor|tester",
		DisabledRoles:     "reviewer",
		Wildcard:          true,
	}
}

// The lead's static half is byte-identical across passes whose notebook, roster,
// steering, peer messages and pass number differ.
func TestPromptSplitLeadStaticIsStableAcrossPasses(t *testing.T) {
	first := SplitOrchestratorPrompt(fullLeadPrompt("NOTEBOOK-ONE", "ROSTER-ONE", 0, nil, ""))
	later := SplitOrchestratorPrompt(fullLeadPrompt("NOTEBOOK-TWO", "ROSTER-TWO", 4, []string{"STEER-TWO"}, "PEER-TWO"))
	if first.Static != later.Static {
		t.Fatalf("static halves differ across passes:\n--- first\n%s\n--- later\n%s", first.Static, later.Static)
	}
	for _, volatile := range []string{"NOTEBOOK", "ROSTER", "STEER", "PEER", "This is pass", "USER-REQUEST", "INHERITED-CONTEXT", "TEAM-BRIEF"} {
		if strings.Contains(first.Static, volatile) {
			t.Fatalf("static half carries volatile text %q:\n%s", volatile, first.Static)
		}
	}
}

// Every dynamic section follows the whole static half, in order of increasing
// volatility: notebook, roster, then steering, peer messages and pass results,
// with the user request last.
func TestPromptSplitLeadDynamicFollowsStatic(t *testing.T) {
	split := SplitOrchestratorPrompt(fullLeadPrompt("NOTEBOOK-ONE", "ROSTER-ONE", 2, []string{"STEER-ONE"}, "PEER-ONE"))
	joined := split.String()
	if !strings.HasPrefix(joined, split.Static+"\n\n") {
		t.Fatalf("joined prompt does not start with the static half")
	}
	assertOrderedAfter(t, joined, len(split.Static), []string{
		"INHERITED-CONTEXT",
		"NOTEBOOK-ONE",
		"ROSTER-ONE",
		"TEAM-BRIEF",
		"## Available runtimes",
		"## Conversation so far",
		"## Steering (sent by the user while this run was in progress)",
		"PEER-ONE",
		"## Pass",
		"## User request",
		"USER-REQUEST",
	})
}

// The subagent's static half is byte-identical across tasks, notebooks, steers
// and teammate messages; the task, request and volatile context follow it.
// The mid-run inbox read is not in the static half: it ships only in the
// babysitter appendices, so ordinary mailbox agents keep the smaller prompt.
func TestPromptSplitSubagentStaticIsStableAcrossRuns(t *testing.T) {
	role := contracts.Role{SystemPrompt: "subagent role"}
	first := SplitSubagentPrompt(role, "TASK-ONE", "REQUEST-ONE", "INHERITED-ONE", "NOTEBOOK-ONE", "REVIEW-ONE", true,
		[]contracts.MailboxPosted{{From: "a", Body: "TEAMMATE-ONE"}}, []string{"STEER-ONE"})
	later := SplitSubagentPrompt(role, "TASK-TWO", "REQUEST-TWO", "INHERITED-TWO", "NOTEBOOK-TWO", "REVIEW-TWO", true,
		[]contracts.MailboxPosted{{From: "b", Body: "TEAMMATE-TWO"}}, nil)
	if first.Static != later.Static {
		t.Fatalf("subagent static halves differ:\n--- first\n%s\n--- later\n%s", first.Static, later.Static)
	}
	if strings.Contains(first.Static, "tool inbox") {
		t.Fatalf("subagent static half documents the paired-only inbox read:\n%s", first.Static)
	}
	for _, volatile := range []string{"TASK-", "REQUEST-", "NOTEBOOK", "REVIEW", "TEAMMATE", "STEER", "INHERITED"} {
		if strings.Contains(first.Static, volatile) {
			t.Fatalf("subagent static half carries volatile text %q:\n%s", volatile, first.Static)
		}
	}
	joined := first.String()
	assertOrderedAfter(t, joined, len(first.Static), []string{
		"INHERITED-ONE",
		"NOTEBOOK-ONE",
		"REVIEW-ONE",
		"## Messages from teammates",
		"## Steering from the team lead",
		"## Task",
		"TASK-ONE",
		"## User request",
		"REQUEST-ONE",
	})
}

// The babysitter paragraph in the lead's static half does not depend on
// the thread's peer mailbox: toggling the mailbox adds the message tool's
// own block but leaves the babysitter text byte-identical, and what is
// conditional about the mailbox lives in the dynamic half.
func TestPromptSplitLeadStaticStableAcrossPeerMailbox(t *testing.T) {
	withMailbox := fullLeadPrompt("NOTEBOOK-ONE", "ROSTER-ONE", 0, nil, "")
	withMailbox.BabysitterRoleUsable = true
	withoutMailbox := withMailbox
	withoutMailbox.PeerMailbox = false

	first := SplitOrchestratorPrompt(withMailbox)
	later := SplitOrchestratorPrompt(withoutMailbox)
	babysitterText := func(static string) string {
		at := strings.Index(static, "Babysitter mode pairs")
		if at < 0 {
			return ""
		}
		return static[at:]
	}
	if babysitterText(first.Static) == "" {
		t.Fatalf("static half lacks the babysitter paragraph:\n%s", first.Static)
	}
	if babysitterText(first.Static) != babysitterText(later.Static) {
		t.Fatalf("babysitter paragraph differs across the mailbox toggle:\n--- on\n%s\n--- off\n%s", babysitterText(first.Static), babysitterText(later.Static))
	}
	if !strings.Contains(first.Dynamic, "Peer messaging is on for this thread") {
		t.Fatalf("dynamic half lacks the mailbox sentence:\n%s", first.Dynamic)
	}
	if strings.Contains(later.Dynamic, "Peer messaging is on for this thread") {
		t.Fatalf("dynamic half carries the mailbox sentence with the mailbox off:\n%s", later.Dynamic)
	}
}

// With the babysitter role disabled, the lead's static half offers no
// babysitter paragraph at all.
func TestPromptSplitLeadOmitsBabysitterWhenRoleDisabled(t *testing.T) {
	disabled := SplitOrchestratorPrompt(fullLeadPrompt("NOTEBOOK-ONE", "ROSTER-ONE", 0, nil, ""))
	if strings.Contains(disabled.Static, "Babysitter mode pairs") {
		t.Fatalf("static half offers a disabled babysitter role:\n%s", disabled.Static)
	}
	if strings.Contains(disabled.Dynamic, "babysitter pairs talk") {
		t.Fatalf("dynamic half mentions babysitter pairs with the role disabled:\n%s", disabled.Dynamic)
	}
}

// The joined builders are the split halves concatenated, so existing callers
// keep receiving one prompt.
func TestPromptBuildersJoinTheSplit(t *testing.T) {
	in := fullLeadPrompt("NOTEBOOK-ONE", "ROSTER-ONE", 1, nil, "")
	if got, want := BuildOrchestratorPrompt(in), SplitOrchestratorPrompt(in).String(); got != want {
		t.Fatalf("BuildOrchestratorPrompt diverges from the split:\n%s", got)
	}
	role := contracts.Role{SystemPrompt: "subagent role"}
	if got, want := BuildSubagentPrompt(role, "task", "req", "", "", "", false, nil, nil), SplitSubagentPrompt(role, "task", "req", "", "", "", false, nil, nil).String(); got != want {
		t.Fatalf("BuildSubagentPrompt diverges from the split:\n%s", got)
	}
}

// assertOrderedAfter checks that each marker appears in the joined prompt, after
// offset (the end of the static half) and in the given order.
func assertOrderedAfter(t *testing.T, joined string, offset int, markers []string) {
	t.Helper()
	last := offset
	for _, m := range markers {
		at := strings.Index(joined, m)
		if at < 0 {
			t.Fatalf("prompt lacks %q:\n%s", m, joined)
		}
		if at < last {
			t.Fatalf("%q appears at %d, before the preceding section (ends %d):\n%s", m, at, last, joined)
		}
		last = at
	}
}
