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
      *"## Babysitter pair"*agent-logs*--to*implementer*"git diff"*) ;;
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
	for _, want := range []string{"babysitting agent implementer", "tool agent-logs --to implementer", "git diff", "tool message --to implementer", "Check on changes, not on a timer", "status is not terminal", "unknown or missing"} {
		if !strings.Contains(babysitter, want) {
			t.Fatalf("babysitter appendix missing %q:\n%s", want, babysitter)
		}
	}
	executor := babysitterAppendix(contracts.DispatchTask{Name: "implementer", Role: contracts.RoleExecutor}, roster)
	for _, want := range []string{"Agent watcher is your babysitter", "tool message --to watcher", "tool inbox", "turned peer messaging on for the thread", "turns peer messaging off mid-run"} {
		if !strings.Contains(executor, want) {
			t.Fatalf("executor appendix missing %q:\n%s", want, executor)
		}
	}
	if strings.Contains(executor, "If this thread has no peer mailbox") {
		t.Fatalf("executor appendix still claims an unreachable off state:\n%s", executor)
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
	r, _, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	if err := r.Dispatch(ctx, "t1", []contracts.DispatchTask{
		{AgentID: "agent-implementer", Name: "implementer", Role: contracts.RoleExecutor, Task: "implement it"},
	}); err != nil {
		t.Fatal(err)
	}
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

// A babysitter dispatch whose ref cannot be resolved — an unnamed executor
// the lead could not know, or a name nobody holds — is refused in the lead's
// log and mints no task; the executor tasks themselves still dispatch, and
// no mailbox is enabled on an unpaired babysitter's behalf.
func TestBabysitterUnresolvableRefIsRefused(t *testing.T) {
	r, _, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	disablePeerMailbox(t, r, ctx)

	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
		Role: contracts.RoleExecutor, Task: "unnamed work",
	})
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
		Role: contracts.RoleBabysitter, Name: "watcher", Babysit: "ghost", Task: "watch it",
	})

	tasks := New(r).toolTasks(context.Background(), "t1", "agent-orchestrator", nil, nil)
	if len(tasks) != 1 || tasks[0].Role != contracts.RoleExecutor {
		t.Fatalf("tasks = %+v, want only the executor", tasks)
	}
	var refusal string
	for _, e := range r.logs.Entries("t1") {
		if e.Kind == contracts.LogError && strings.Contains(e.Text, "ghost") {
			refusal = e.Text
		}
	}
	if refusal == "" {
		t.Fatalf("lead log has no refusal naming the ref: %+v", r.logs.Entries("t1"))
	}
	if err := r.Dispatch(ctx, "t1", tasks); err != nil {
		t.Fatalf("dispatch executor: %v", err)
	}
	state, _ := r.engine.State(ctx, "t1")
	if state.PeerMailbox {
		t.Fatal("an unpaired babysitter must not enable the peer mailbox")
	}
}

// A babysitter-role dispatch with no --babysit at all is refused the same way.
func TestBabysitterWithoutRefIsRefused(t *testing.T) {
	r, _, _ := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
		Role: contracts.RoleBabysitter, Name: "watcher", Task: "watch nothing",
	})

	if tasks := New(r).toolTasks(context.Background(), "t1", "agent-orchestrator", nil, nil); len(tasks) != 0 {
		t.Fatalf("an unpaired babysitter must not become a task: %+v", tasks)
	}
	var logged bool
	for _, e := range r.logs.Entries("t1") {
		if e.Kind == contracts.LogError && strings.Contains(e.Text, "--babysit") {
			logged = true
		}
	}
	if !logged {
		t.Fatalf("lead log has no --babysit refusal: %+v", r.logs.Entries("t1"))
	}
}

// A protocol-frame dispatch is minted before the tool drain, so a babysitter
// sent that way must get the same pairing validation a tool dispatch gets: a
// resolvable ref is canonicalized and reaches the roster, while an empty or
// unknown ref is refused in the lead's log and mints no task. A protocol
// babysitter can never run silently unpaired.
func TestProtocolBabysitterCannotRunUnpaired(t *testing.T) {
	dispatch := func(frames ...ToolCall) []contracts.DispatchTask {
		return ToDispatchTasks("agent-orchestrator", Dispatches(frames), func(string) bool { return false })
	}
	refused := func(r *Runner, want string) bool {
		for _, e := range r.logs.Entries("t1") {
			if e.Kind == contracts.LogError && strings.Contains(e.Text, want) {
				return true
			}
		}
		return false
	}

	t.Run("canonicalizes a resolvable ref", func(t *testing.T) {
		r, eng, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
		protocol := dispatch(
			ToolCall{Name: "dispatch_task", TaskID: "implementer", Role: "executor", Task: "implement the feature"},
			ToolCall{Name: "dispatch_task", TaskID: "watcher", Role: "babysitter", Task: "watch it", Babysit: "agent-implementer"},
		)
		tasks := New(r).toolTasks(ctx, "t1", "agent-orchestrator", protocol, nil)
		if len(tasks) != 2 {
			t.Fatalf("tasks = %+v, want the executor and the paired babysitter", tasks)
		}
		if tasks[1].Role != contracts.RoleBabysitter || tasks[1].Babysit != "implementer" {
			t.Fatalf("babysitter = %+v, want the id ref canonicalized to the roster name", tasks[1])
		}
		if err := r.Dispatch(ctx, "t1", tasks); err != nil {
			t.Fatalf("dispatch pair: %v", err)
		}
		state, _ := eng.State(ctx, "t1")
		if got := state.Agents["agent-watcher"].Babysit; got != "implementer" {
			t.Fatalf("projected babysit = %q, want implementer", got)
		}
		if !state.PeerMailbox {
			t.Fatal("a paired protocol dispatch must enable the peer mailbox")
		}
	})

	t.Run("refuses an empty ref", func(t *testing.T) {
		r, _, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
		protocol := dispatch(
			ToolCall{Name: "dispatch_task", TaskID: "watcher", Role: "babysitter", Task: "watch nothing"},
		)
		if tasks := New(r).toolTasks(ctx, "t1", "agent-orchestrator", protocol, nil); len(tasks) != 0 {
			t.Fatalf("an unpaired protocol babysitter must not become a task: %+v", tasks)
		}
		if !refused(r, "--babysit") {
			t.Fatalf("lead log has no --babysit refusal: %+v", r.logs.Entries("t1"))
		}
	})

	t.Run("refuses an unknown ref", func(t *testing.T) {
		r, _, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
		protocol := dispatch(
			ToolCall{Name: "dispatch_task", TaskID: "watcher", Role: "babysitter", Task: "watch it", Babysit: "ghost"},
		)
		if tasks := New(r).toolTasks(ctx, "t1", "agent-orchestrator", protocol, nil); len(tasks) != 0 {
			t.Fatalf("a protocol babysitter naming nobody must not become a task: %+v", tasks)
		}
		if !refused(r, "ghost") {
			t.Fatalf("lead log has no refusal naming the ref: %+v", r.logs.Entries("t1"))
		}
	})
}

// Pairing validation is keyed by agent id, not by the slice index captured
// when the dispatch was deferred, so a task appended later in the drain cannot
// shift which task gets validated.
func TestBabysitterValidationTracksAgentID(t *testing.T) {
	r, _, _ := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	tasks := []contracts.DispatchTask{
		{AgentID: "agent-watcher", Name: "watcher", Role: contracts.RoleBabysitter, Babysit: "agent-implementer", Task: "watch it"},
		{AgentID: "agent-extra", Name: "extra", Role: contracts.RoleExecutor, Task: "unrelated work"},
		{AgentID: "agent-implementer", Name: "implementer", Role: contracts.RoleExecutor, Task: "implement the feature"},
	}
	got := New(r).resolveBabysitPairings(context.Background(), "t1", "agent-orchestrator", tasks, []contracts.AgentID{"agent-watcher"})
	if len(got) != len(tasks) {
		t.Fatalf("resolution dropped tasks: %+v", got)
	}
	if got[0].Babysit != "implementer" {
		t.Fatalf("babysitter ref = %q, want canonical implementer", got[0].Babysit)
	}
}

// A collision-renamed executor still pairs when the babysitter names its
// final suffixed name: the ref is canonicalized to that name, so the
// projector pairing and both prompt appendices resolve against it. (A bare
// "implementer" ref in the same batch would pair with the first executor
// holding that name — canonicalization disambiguates ids, not intent.)
func TestBabysitterCollisionRenamedExecutorStillPairs(t *testing.T) {
	r, eng, ctx := newPromptHarness(t, babysitterScript)
	// The lead dispatches two executors named "implementer" in one batch:
	// the second is suffixed to "implementer-2", and the babysitter names
	// that final name.
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
		Name: "implementer", Role: contracts.RoleExecutor, Task: "earlier work",
	})
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
		Name: "implementer", Role: contracts.RoleExecutor, Task: "implement the feature",
	})
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
		Role: contracts.RoleBabysitter, Name: "watcher", Babysit: "implementer-2", Task: "watch the implementer",
	})

	tasks := New(r).toolTasks(context.Background(), "t1", "agent-orchestrator", nil, nil)
	if len(tasks) != 3 {
		t.Fatalf("tasks = %+v", tasks)
	}
	var executor, babysitter contracts.DispatchTask
	for _, task := range tasks {
		if task.Role == contracts.RoleBabysitter {
			babysitter = task
		}
		if task.Role == contracts.RoleExecutor && task.Name == "implementer-2" {
			executor = task
		}
	}
	if executor.AgentID == "" || executor.Name != "implementer-2" || executor.Task != "implement the feature" {
		t.Fatalf("executor = %+v, want the suffixed implementer-2 feature run", executor)
	}
	if babysitter.Babysit != "implementer-2" {
		t.Fatalf("babysitter ref = %q, want canonical implementer-2", babysitter.Babysit)
	}
	if err := r.Dispatch(ctx, "t1", tasks); err != nil {
		t.Fatalf("dispatch pair: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if got := state.Agents[babysitter.AgentID].Babysit; got != "implementer-2" {
		t.Fatalf("projected babysitter babysit = %q, want implementer-2", got)
	}
	if got := state.Agents[executor.AgentID].Babysit; got != "watcher" {
		t.Fatalf("projected executor babysit = %q, want watcher", got)
	}
	// The suffixed executor's prompt names its babysitter, so the appendix
	// reached the renamed agent, not just the first "implementer". (After
	// Dispatch there is no live batch roster — registerPairs is RunCollect's
	// — so resolve against the pairing the batch itself carried.)
	batch := map[string]contracts.DispatchTask{babysitter.Babysit: babysitter}
	if got := babysitterAppendix(executor, batch); !strings.Contains(got, "watcher") {
		t.Fatalf("suffixed executor appendix = %q, want its babysitter named", got)
	}
}

// A lead's dispatch may name an already-existing agent by name or id, and a
// subagent's spawn proposal may not carry a pairing at all: pairing is
// lead-dispatch only, so an approved spawn task never carries Babysit.
func TestBabysitterRefToExistingAgentStillPairs(t *testing.T) {
	r, _, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	if err := r.Dispatch(ctx, "t1", []contracts.DispatchTask{
		{AgentID: "agent-implementer", Name: "implementer", Role: contracts.RoleExecutor, Task: "implement it"},
	}); err != nil {
		t.Fatal(err)
	}
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
		Role: contracts.RoleBabysitter, Name: "watcher", Babysit: "agent-implementer", Task: "watch it",
	})

	tasks := New(r).toolTasks(context.Background(), "t1", "agent-orchestrator", nil, nil)
	if len(tasks) != 1 || tasks[0].Babysit != "implementer" {
		t.Fatalf("tasks = %+v, want the id ref canonicalized to the roster name", tasks)
	}

	// The spawn path drops Babysit: an approved subagent proposal carries no
	// pairing even when it asked for one.
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindSpawn, AgentID: "agent-outer-1",
		Role: contracts.RoleBabysitter, Name: "subwatcher", Babysit: "implementer", Task: "watch it",
	})
	New(r).toolTasks(context.Background(), "t1", "agent-orchestrator", nil, nil)
	r.tools.Post("t1", toolbox.Call{Kind: toolbox.KindApprove, AgentID: "agent-orchestrator", Name: "subwatcher"})
	approved := New(r).toolTasks(context.Background(), "t1", "agent-orchestrator", nil, nil)
	if len(approved) != 1 || approved[0].Babysit != "" {
		t.Fatalf("approved spawn task = %+v, want no pairing", approved)
	}
	// The dropped pairing must not force-enable the mailbox either.
	before, _ := r.engine.State(ctx, "t1")
	if err := r.Dispatch(ctx, "t1", approved); err != nil {
		t.Fatal(err)
	}
	after, _ := r.engine.State(ctx, "t1")
	if before.PeerMailbox != after.PeerMailbox {
		t.Fatalf("spawn dispatch flipped the mailbox: before %v after %v", before.PeerMailbox, after.PeerMailbox)
	}
}

// A harness that prints its `tool inbox` line instead of executing it gets a
// caller-visible refusal in its log: the printed form is ignored, and only
// the executed tool can read mid-run.
func TestPrintedInboxLineIsRefusedVisibly(t *testing.T) {
	script := `printf '%s\n' 'tool inbox'
printf '%s\n' 'summary line follows'`
	r, _, ctx := newHarness(t, script)
	tasks := []contracts.DispatchTask{{AgentID: "agent-worker", Name: "worker", Role: contracts.RoleExecutor, Task: "work"}}
	if err := r.Dispatch(ctx, "t1", tasks); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, "t1", tasks); err != nil {
		t.Fatal(err)
	}

	calls := r.DrainTools("t1")
	if len(calls) != 1 || calls[0].Kind != toolbox.KindInbox || calls[0].AgentID != "agent-worker" {
		t.Fatalf("inbox calls = %+v, want the printed line routed to the drain", calls)
	}
	// The tool line is not findings.
	if result := r.Notebook("t1").Get("result_worker"); len(result) != 1 || result[0].Value != "summary line follows" {
		t.Fatalf("worker result = %+v", result)
	}
	r.tools.Post("t1", calls[0])
	if tasks := New(r).toolTasks(ctx, "t1", "agent-orchestrator", nil, nil); len(tasks) != 0 {
		t.Fatalf("a refused inbox line is not a task: %+v", tasks)
	}
	var refused bool
	for _, e := range r.logs.Entries("t1") {
		if e.AgentID == "agent-worker" && e.Kind == contracts.LogError && strings.Contains(e.Text, "tool inbox refused") {
			refused = true
		}
	}
	if !refused {
		t.Fatalf("worker log has no inbox refusal: %+v", r.logs.Entries("t1"))
	}
}

// Two overlapping batches on one thread merge into one live roster, and each
// cleanup removes only its own entries — out-of-order completion keeps the
// other batch's pairing.
func TestRegisterPairsMergesOverlappingBatches(t *testing.T) {
	r, _, _ := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	first := r.registerPairs("t1", []contracts.DispatchTask{
		{AgentID: "agent-w1", Name: "w1", Role: contracts.RoleBabysitter, Babysit: "impl1", Task: "watch 1"},
	})
	second := r.registerPairs("t1", []contracts.DispatchTask{
		{AgentID: "agent-w2", Name: "w2", Role: contracts.RoleBabysitter, Babysit: "impl2", Task: "watch 2"},
	})
	roster := r.babysitterRoster("t1")
	if len(roster) != 2 || roster["impl1"].Name != "w1" || roster["impl2"].Name != "w2" {
		t.Fatalf("merged roster = %+v", roster)
	}
	// Out of order: the later batch ends first; the earlier pairing survives.
	second()
	if roster = r.babysitterRoster("t1"); len(roster) != 1 || roster["impl1"].Name != "w1" {
		t.Fatalf("roster after second cleanup = %+v", roster)
	}
	first()
	if roster = r.babysitterRoster("t1"); len(roster) != 0 {
		t.Fatalf("roster after first cleanup = %+v", roster)
	}
}
