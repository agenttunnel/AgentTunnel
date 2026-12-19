package orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

// babysitterScript accepts a prompt only when it carries the pairing section
// for the agent's own side of the pair: the babysitter names the executor it
// watches and polls its log; the executor names its babysitter and is told to
// ask it and read answers with the inbox tool. A prompt missing its section
// fails the run, so a broken appendix cannot pass silently.
const babysitterScript = `case "$AT_ROLE:$AT_TASK" in
  babysitter:*)
    case "$1" in
      *"## Babysitter pair"*"babysitting agent implementer"*"tool agent-logs --to implementer"*"git diff"*) ;;
      *) printf '{"type":"error","text":"babysitter prompt lacked its pair section"}\n'; exit 1 ;;
    esac ;;
  executor:*)
    case "$AT_TASK" in
      *"implement the feature"*)
        case "$1" in
          *"## Babysitter pair"*"Agent watcher is your babysitter"*"tool message --to watcher"*"tool inbox"*) ;;
          *) printf '{"type":"error","text":"executor prompt lacked its pair section"}\n'; exit 1 ;;
        esac ;;
    esac ;;
esac
printf '{"type":"text","text":"done-%s"}\n' "$AT_ROLE"`

func babysitterTasks() []contracts.DispatchTask {
	return []contracts.DispatchTask{
		{AgentID: "agent-implementer", Name: "implementer", Role: contracts.RoleExecutor, Task: "implement the feature"},
		{AgentID: "agent-watcher", Name: "watcher", Role: contracts.RoleBabysitter, Babysit: "implementer", Task: "watch the implementer"},
	}
}

// A paired babysitter dispatch turns the thread's peer mailbox on (durable,
// so it survives a restart), adds no dependency between the pair, and gives
// each side a prompt naming the other.
func TestBabysitterDispatchEnablesMailboxWithoutDependency(t *testing.T) {
	r, eng, ctx := newPromptHarness(t, babysitterScript)
	disablePeerMailbox(t, r, ctx)

	tasks := babysitterTasks()
	if err := r.Dispatch(ctx, "t1", tasks); err != nil {
		t.Fatalf("dispatch pair: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if !state.PeerMailbox {
		t.Fatal("paired babysitter dispatch must turn the thread's peer mailbox on")
	}
	for _, task := range tasks {
		if len(task.DependsOn) != 0 {
			t.Fatalf("%s depended on %v; pairing must never become scheduling", task.Name, task.DependsOn)
		}
	}
	// The pairing itself is not recorded as a dependency on the agents.
	for _, id := range []contracts.AgentID{"agent-implementer", "agent-watcher"} {
		if deps := state.Agents[id].DependsOn; len(deps) != 0 {
			t.Fatalf("%s recorded dependsOn %v", id, deps)
		}
	}

	if err := r.Run(ctx, "t1", tasks); err != nil {
		t.Fatalf("run pair: %v", err)
	}
	state, _ = eng.State(ctx, "t1")
	for _, id := range []contracts.AgentID{"agent-implementer", "agent-watcher"} {
		if state.Agents[id].Status != contracts.AgentSucceeded {
			t.Fatalf("%s status = %s (%+v); a pair section missing from its prompt fails the run", id, state.Agents[id].Status, r.Logs().Entries("t1"))
		}
	}
}

// SafeName caveat: the babysitter appendix names the babysitter by its roster
// name (here "watcher"), which is what an executor's tool message --to takes.
// The --babysit value itself ("implementer") is the executor's roster name.
func TestBabysitterAppendixShapes(t *testing.T) {
	roster := map[string]contracts.DispatchTask{
		"implementer": {Name: "watcher", Role: contracts.RoleBabysitter, Babysit: "implementer"},
	}
	babysitter := babysitterAppendix(contracts.DispatchTask{Role: contracts.RoleBabysitter, Babysit: "implementer"}, roster)
	for _, want := range []string{"babysitting agent implementer", "tool agent-logs --to implementer", "git diff", "tool message --to implementer"} {
		if !strings.Contains(babysitter, want) {
			t.Fatalf("babysitter appendix missing %q:\n%s", want, babysitter)
		}
	}
	executor := babysitterAppendix(contracts.DispatchTask{Name: "implementer", Role: contracts.RoleExecutor}, roster)
	for _, want := range []string{"Agent watcher is your babysitter", "tool message --to watcher", "tool inbox"} {
		if !strings.Contains(executor, want) {
			t.Fatalf("executor appendix missing %q:\n%s", want, executor)
		}
	}
	// Pairing never becomes a dependency, and an unpaired dispatch is bare.
	if got := babysitterAppendix(contracts.DispatchTask{Name: "other", Role: contracts.RoleExecutor}, roster); got != "" {
		t.Fatalf("unpaired executor got an appendix: %q", got)
	}
}

// A running agent reads what its babysitter posted without draining its
// inbox, needs the thread's mailbox gate on, and still has the messages for
// its next prompt.
func TestInboxMessagesReadWithoutDraining(t *testing.T) {
	r, eng, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	tasks := babysitterTasks()
	if err := r.Dispatch(ctx, "t1", tasks); err != nil {
		t.Fatalf("dispatch pair: %v", err)
	}
	// The pair dispatch turned the durable gate on; the runtime box matches
	// production, which keeps it enabled and gates on the durable flag.
	r.Mailbox().SetEnabled(true)

	if err := r.PostMessage(ctx, "t1", "agent-watcher", "implementer", "use the config loader, not a new parser"); err != nil {
		t.Fatalf("post tip: %v", err)
	}
	msgs, err := r.InboxMessages(ctx, "t1", "agent-implementer")
	if err != nil {
		t.Fatalf("read inbox: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Body != "use the config loader, not a new parser" || msgs[0].From != "agent-watcher" {
		t.Fatalf("inbox = %+v", msgs)
	}
	// Reading does not drain: the next run's prompt still carries the tip.
	if msgs := r.Mailbox().Inbox("t1", "agent-implementer"); len(msgs) != 1 {
		t.Fatalf("inbox drained by a read: %+v", msgs)
	}
	// A sibling agent reads only its own inbox.
	if msgs, _ := r.InboxMessages(ctx, "t1", "agent-watcher"); len(msgs) != 0 {
		t.Fatalf("watcher read the executor's mail: %+v", msgs)
	}

	// With the thread's gate off, reading is refused like posting.
	disablePeerMailbox(t, r, ctx)
	if _, err := r.InboxMessages(ctx, "t1", "agent-implementer"); !errors.Is(err, ErrPeerMailboxDisabled) {
		t.Fatalf("want ErrPeerMailboxDisabled, got %v", err)
	}
	// The durable record survives regardless.
	state, _ := eng.State(ctx, "t1")
	if len(state.Mailbox) != 1 {
		t.Fatalf("mailbox = %+v", state.Mailbox)
	}
}

// A lead's babysitter dispatch through the tool inbox carries the pairing
// onto the task without inventing a dependency.
func TestLeadBabysitterDispatchCarriesPairing(t *testing.T) {
	r, _, _ := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
		Role: contracts.RoleBabysitter, Name: "watcher", Babysit: "implementer", Task: "watch it",
	})

	tasks := New(r).toolTasks(context.Background(), "t1", "agent-orchestrator", nil, nil)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v", tasks)
	}
	task := tasks[0]
	if task.Role != contracts.RoleBabysitter || task.Babysit != "implementer" || len(task.DependsOn) != 0 {
		t.Fatalf("task = %+v", task)
	}
}
