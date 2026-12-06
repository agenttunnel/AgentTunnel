package contextstore

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestNotebookSetReplacesAndAppendAccumulates(t *testing.T) {
	n := NewNotebook()
	n.Set("decisions", "use Go", "orchestrator")
	n.Set("decisions", "use Go 1.26", "orchestrator")
	if got := n.Get("decisions"); len(got) != 1 || got[0].Value != "use Go 1.26" {
		t.Fatalf("set did not replace: %+v", got)
	}
	n.Append("findings", "x is slow", "executor")
	n.Append("findings", "y is fine", "tester")
	if got := n.Get("findings"); len(got) != 2 {
		t.Fatalf("append did not accumulate: %+v", got)
	}
}

func TestNotebookRenderIncludesAuthors(t *testing.T) {
	n := NewNotebook()
	n.Set("decisions", "use Go", "orchestrator")
	n.Append("findings", "x is slow", "executor")
	out := n.Render()
	if !strings.Contains(out, "Shared context") || !strings.Contains(out, "[executor] x is slow") {
		t.Fatalf("render missing content:\n%s", out)
	}
}

func TestInheritedContextEnsureRenderRecord(t *testing.T) {
	dir := t.TempDir()
	c := NewInheritedContext(dir)
	if err := c.Ensure(); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if err := c.Record("prefer table-driven tests"); err != nil {
		t.Fatalf("record: %v", err)
	}
	out, err := c.Render()
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(out, "prefer table-driven tests") {
		t.Fatalf("render missing recorded learning:\n%s", out)
	}
}

// The improvements ledger is seeded for orchestrators to append to, keeps
// entries in order, is editable, and stays out of the prompt render: it is a
// backlog for the maintainer, not guidance every agent must carry.
func TestInheritedContextImprovements(t *testing.T) {
	c := NewInheritedContext(t.TempDir())
	if err := c.Ensure(); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if got, err := c.Improvements(); err != nil || !strings.Contains(got, "Suggested improvements to the AgentTunnel harness") {
		t.Fatalf("seed = %q, err = %v", got, err)
	}
	if err := c.SuggestImprovement("give the lead a way to read a PR diff"); err != nil {
		t.Fatalf("suggest: %v", err)
	}
	if err := c.SuggestImprovement("one merged PR per turn"); err != nil {
		t.Fatalf("suggest: %v", err)
	}
	got, err := c.Improvements()
	if err != nil {
		t.Fatalf("improvements: %v", err)
	}
	first, second := strings.Index(got, "read a PR diff"), strings.Index(got, "one merged PR per turn")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("entries missing or out of order:\n%s", got)
	}
	if err := c.SetImprovements("# cleaned\n"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got, _ := c.Improvements(); got != "# cleaned\n" {
		t.Fatalf("set did not replace: %q", got)
	}
	rendered, _ := c.Render()
	if strings.Contains(rendered, "one merged PR per turn") {
		t.Fatalf("the improvements ledger must stay out of the prompt render:\n%s", rendered)
	}
}

func TestMailboxDisabledByDefault(t *testing.T) {
	m := NewMailbox()
	if m.Enabled() {
		t.Fatal("mailbox must start disabled")
	}
	if err := m.Post("t1", contracts.MailboxPosted{From: "a", To: "b", Body: "hi"}); err != ErrMailboxDisabled {
		t.Fatalf("want ErrMailboxDisabled, got %v", err)
	}
	m.SetEnabled(true)
	if err := m.Post("t1", contracts.MailboxPosted{From: "a", To: "b", Body: "hi"}); err != nil {
		t.Fatalf("post after enable: %v", err)
	}
	if inbox := m.Inbox("t1", "b"); len(inbox) != 1 || inbox[0].Body != "hi" {
		t.Fatalf("inbox = %+v", inbox)
	}
}

func TestMailboxDrainReturnsOnceAndClears(t *testing.T) {
	m := NewMailbox()
	m.SetEnabled(true)
	for _, body := range []string{"one", "two"} {
		if err := m.Post("t1", contracts.MailboxPosted{From: "a", To: "b", Body: body}); err != nil {
			t.Fatalf("post %q: %v", body, err)
		}
	}

	got := m.Drain("t1", "b")
	if len(got) != 2 || got[0].Body != "one" || got[1].Body != "two" {
		t.Fatalf("drain = %+v", got)
	}
	if again := m.Drain("t1", "b"); len(again) != 0 {
		t.Fatalf("drain should clear the inbox: %+v", again)
	}
	if inbox := m.Inbox("t1", "b"); len(inbox) != 0 {
		t.Fatalf("inbox should be empty after a drain: %+v", inbox)
	}
}

func TestMailboxPartitionsInboxesByThread(t *testing.T) {
	m := NewMailbox()
	m.SetEnabled(true)
	if err := m.Post("t1", contracts.MailboxPosted{From: "a", To: "agent-orchestrator", Body: "for t1"}); err != nil {
		t.Fatalf("post t1: %v", err)
	}
	if err := m.Post("t2", contracts.MailboxPosted{From: "a", To: "agent-orchestrator", Body: "for t2"}); err != nil {
		t.Fatalf("post t2: %v", err)
	}

	// Draining one thread's lead must not touch another thread's lead, whose
	// agent id is the same fixed agent-orchestrator.
	got := m.Drain("t1", "agent-orchestrator")
	if len(got) != 1 || got[0].Body != "for t1" {
		t.Fatalf("t1 drain = %+v", got)
	}
	if inbox := m.Inbox("t2", "agent-orchestrator"); len(inbox) != 1 || inbox[0].Body != "for t2" {
		t.Fatalf("t2 inbox after t1 drain = %+v", inbox)
	}
}
