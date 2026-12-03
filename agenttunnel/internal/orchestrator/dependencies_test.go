package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A dependency spelled the way the model spelled the task's name — before it
// became a safe agent name — still finds the task.
func TestDependsOnUsesTheNameAsWritten(t *testing.T) {
	script := `if [ "$AT_ROLE" = "orchestrator" ]; then
  if [ "$AT_PASS" = "0" ]; then
    printf '{"type":"text","text":"tool dispatch --role executor --name \\"Build API\\" --task \\"build\\"\\n"}\n'
    printf '{"type":"text","text":"tool dispatch --role executor --name docs --depends-on \\"Build API\\" --task \\"document\\"\\n"}\n'
  fi
else
  printf '{"type":"text","text":"done"}\n'
fi`
	r, eng, ctx := newPromptHarness(t, script)
	if err := New(r).RunTurn(ctx, "t1", "build it"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	for _, a := range state.Agents {
		if a.Name == "docs" && a.Status != contracts.AgentSucceeded {
			t.Fatalf("docs = %s (%q), want it to run after Build-API", a.Status, a.Reason)
		}
	}
}

// Two leads in one round dispatch into one batch: a task of one may depend on a
// task of the other.
func TestLeadTaskMayDependOnPeerLeadTask(t *testing.T) {
	script := `case "$AT_AGENT_ID:$AT_PASS" in
  agent-orchestrator:0) printf '{"type":"text","text":"tool dispatch --role executor --name base --task \\"lay the base\\"\\n"}\n' ;;
  agent-orchestrator-lead2:0) printf '{"type":"text","text":"tool dispatch --role executor --name top --depends-on base --task \\"build on it\\"\\n"}\n' ;;
  *) printf '{"type":"text","text":"done"}\n' ;;
esac`
	r, eng, ctx := newPromptHarness(t, script)
	startLead(t, r, ctx, 2)
	if err := New(r).RunTurn(ctx, "t1", "build with a team"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	got := map[string]contracts.Agent{}
	for _, a := range state.Agents {
		got[a.Name] = a
	}
	if got["base"].Status != contracts.AgentSucceeded || got["top"].Status != contracts.AgentSucceeded {
		t.Fatalf("base = %s, top = %s (%q), want both succeeded", got["base"].Status, got["top"].Status, got["top"].Reason)
	}
}

// Two tasks the lead names alike in one drain stay two tasks.
func TestDuplicateTaskNamesInOneBatchAreSuffixed(t *testing.T) {
	script := `if [ "$AT_ROLE" = "orchestrator" ]; then
  if [ "$AT_PASS" = "0" ]; then
    printf '{"type":"text","text":"tool dispatch --role executor --name check --task \\"one\\"\\n"}\n'
    printf '{"type":"text","text":"tool dispatch --role executor --name check --task \\"two\\"\\n"}\n'
  fi
else
  printf '{"type":"text","text":"done"}\n'
fi`
	r, eng, ctx := newPromptHarness(t, script)
	if err := New(r).RunTurn(ctx, "t1", "go"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	names := map[string]bool{}
	for _, a := range state.Agents {
		if !a.IsOrchestrator() {
			names[a.Name] = true
		}
	}
	if !names["check"] || !names["check-2"] || len(names) != 2 {
		t.Fatalf("agent names = %v, want check and check-2", names)
	}
}

// What a lead said in one pass reaches its next pass, and a task it recorded in

// A task starts as soon as its own dependencies succeed: it does not wait for
// the slowest sibling of its wave. Here b only finishes once c has started, and
// c depends on a alone.
func TestDependentStartsWithoutWaitingForSlowSibling(t *testing.T) {
	dir := t.TempDir()
	script := strings.ReplaceAll(`case "$AT_TASK" in
  b) n=0
     while [ ! -f "@DIR@/c-started" ]; do
       n=$((n+1)); [ $n -gt 1000 ] && { printf '{"type":"error","text":"c never started while b ran"}\n'; exit 1; }
       sleep 0.01
     done ;;
  c) touch "@DIR@/c-started" ;;
esac
printf '{"type":"text","text":"done-%s"}\n' "$AT_TASK"`, "@DIR@", dir)
	r, eng, ctx := newHarness(t, script)
	runBatch(t, r, []contracts.DispatchTask{
		{AgentID: "agent-a", Name: "a", Role: contracts.RoleExecutor, Task: "a"},
		{AgentID: "agent-b", Name: "b", Role: contracts.RoleExecutor, Task: "b"},
		{AgentID: "agent-c", Name: "c", Role: contracts.RoleExecutor, Task: "c", DependsOn: []string{"a"}},
	})
	state, _ := eng.State(ctx, "t1")
	for _, id := range []contracts.AgentID{"agent-a", "agent-b", "agent-c"} {
		if got := state.Agents[id]; got.Status != contracts.AgentSucceeded {
			t.Fatalf("%s = %s (%q)", id, got.Status, got.Reason)
		}
	}
}

// A task whose dependency failed is cancelled at once and says which one, and
// so is everything downstream of it.
func TestFailedDependencyCancelsDependentsWithReason(t *testing.T) {
	script := `case "$AT_TASK" in
  a) printf '{"type":"error","text":"boom"}\n'; exit 1 ;;
  *) printf '{"type":"text","text":"ok"}\n' ;;
esac`
	r, eng, ctx := newHarness(t, script)
	runBatch(t, r, []contracts.DispatchTask{
		{AgentID: "agent-a", Name: "a", Role: contracts.RoleExecutor, Task: "a"},
		{AgentID: "agent-b", Name: "b", Role: contracts.RoleExecutor, Task: "b", DependsOn: []string{"a"}},
		{AgentID: "agent-c", Name: "c", Role: contracts.RoleExecutor, Task: "c", DependsOn: []string{"b"}},
	})
	state, _ := eng.State(ctx, "t1")
	if got := state.Agents["agent-b"]; got.Status != contracts.AgentCancelled || got.Reason != "dependency a failed" {
		t.Fatalf("b = %s (%q)", got.Status, got.Reason)
	}
	if got := state.Agents["agent-c"]; got.Status != contracts.AgentCancelled || got.Reason != "dependency b cancelled" {
		t.Fatalf("c = %s (%q)", got.Status, got.Reason)
	}
}

// A dependency cycle cancels its members and names what they wait on.
func TestDependencyCycleIsCancelledWithReason(t *testing.T) {
	r, eng, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	runBatch(t, r, []contracts.DispatchTask{
		{AgentID: "agent-a", Name: "a", Role: contracts.RoleExecutor, Task: "a", DependsOn: []string{"b"}},
		{AgentID: "agent-b", Name: "b", Role: contracts.RoleExecutor, Task: "b", DependsOn: []string{"a"}},
	})
	state, _ := eng.State(ctx, "t1")
	got := state.Agents["agent-a"]
	if got.Status != contracts.AgentCancelled || !strings.Contains(got.Reason, "dependency b is pending") {
		t.Fatalf("a = %s (%q)", got.Status, got.Reason)
	}
}
