package orchestrator

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// A thread a team worked, then switched to solo, hands the solo agent the
// orchestrator's context and each subagent's result, on every later turn.
func TestSoloAfterTeamGetsHandoff(t *testing.T) {
	var mu sync.Mutex
	var prompts []string
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		script := `case "$AT_TASK" in
map*) printf '{"type":"text","text":"the lexer lives in lex.go"}\n' ;;
*) printf '{"type":"text","text":"ok"}\n' ;;
esac`
		if strings.Contains(spec.Prompt, soloHeader) {
			mu.Lock()
			prompts = append(prompts, spec.Prompt)
			mu.Unlock()
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
	})
	tasks := []contracts.DispatchTask{{AgentID: "agent-mapper", Name: "mapper", Role: contracts.RoleExecutor, Task: "map the parser"}}
	if err := r.Dispatch(ctx, "t1", tasks); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, "t1", tasks); err != nil {
		t.Fatal(err)
	}
	r.Notebook("t1").Append(notesKey, "keep the old grammar", string(orchestratorAgentID))
	report := strings.Repeat("a", historyMessageClip) + " MIDDLE " + strings.Repeat("b", historyMessageClip)
	seedMessage(t, eng, ctx, "m-report", "orchestrator", report)
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode, Model: "solo-model"})

	for i, msg := range []string{"finish it", "and again"} {
		beginTurn(t, eng, ctx, "turn-"+strconv.Itoa(i), msg)
		if err := New(r).RunTurn(ctx, "t1", msg); err != nil {
			t.Fatalf("run turn: %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 2 {
		t.Fatalf("solo passes = %d, want 2", len(prompts))
	}
	for i, prompt := range prompts {
		for _, want := range []string{
			"## Team handoff", "tool agent-logs --to",
			"## Orchestrator's last report", " MIDDLE ",
			"keep the old grammar",
			"### mapper (executor) [succeeded]", "Task: map the parser", "Result: the lexer lives in lex.go",
		} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("turn %d: solo prompt missing %q:\n%s", i, want, prompt)
			}
		}
	}
}

// The handoff rides with the solo instructions: the pass that starts a
// session carries it, and a later turn resumes that session without it being
// sent again.
func TestSoloSessionKeepsTheHandoffFromItsFirstPass(t *testing.T) {
	rec := &specRecorder{}
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		rec.add(spec)
		if spec.Role == contracts.RoleOrchestrator && !strings.Contains(spec.Prompt, "Name this coding session") {
			return shRun(`printf '{"type":"text","sessionID":"ses_solo","text":"ok"}\n'` + "\n"), nil
		}
		return shRun(`case "$AT_TASK" in
map*) printf '{"type":"text","text":"the lexer lives in lex.go"}\n' ;;
*) printf '{"type":"text","text":"ok"}\n' ;;
esac`), nil
	})
	tasks := []contracts.DispatchTask{{AgentID: "agent-mapper", Name: "mapper", Role: contracts.RoleExecutor, Task: "map the parser"}}
	if err := r.Dispatch(ctx, "t1", tasks); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, "t1", tasks); err != nil {
		t.Fatal(err)
	}
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode})

	for i, msg := range []string{"finish it", "and again"} {
		beginTurn(t, eng, ctx, fmt.Sprintf("turn-%d", i), msg)
		if err := New(r).RunTurn(ctx, "t1", msg); err != nil {
			t.Fatalf("run turn: %v", err)
		}
	}

	passes := rec.leads()
	if len(passes) != 2 {
		t.Fatalf("solo passes = %d, want 2", len(passes))
	}
	first, second := passes[0], passes[1]
	if first.Resume || !strings.Contains(first.Prompt, "## Team handoff") {
		t.Fatalf("the pass that starts the session should carry the handoff: resume=%v\n%s", first.Resume, first.Prompt)
	}
	if !second.Resume || second.SessionID != "ses_solo" {
		t.Fatalf("second turn should resume ses_solo: resume=%v id=%q", second.Resume, second.SessionID)
	}
	if strings.Contains(second.Prompt, "## Team handoff") || !strings.Contains(second.Prompt, "and again") {
		t.Fatalf("a resumed turn should send the request without repeating the handoff:\n%s", second.Prompt)
	}
}

// A thread no team worked gets no handoff, and plan mode's agents or a PR
// interview's reviewers alone do not count as a team.
func TestNoHandoffWithoutTeam(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	seedMessage(t, eng, ctx, "m1", soloName, "did it")
	if err := r.Dispatch(ctx, "t1", []contracts.DispatchTask{
		{AgentID: "agent-planner", Name: "planner", ParentAgentID: leadAgentID(0), Role: contracts.RolePlanner, Task: "plan"},
		{AgentID: reviewerIDPrefix + "1", Name: "reviewer-1", ParentAgentID: leadAgentID(0), Role: contracts.RoleReviewer, Task: "review"},
	}); err != nil {
		t.Fatal(err)
	}
	st, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.teamHandoff(st); got != "" {
		t.Fatalf("handoff = %q, want none", got)
	}
}

// Every subagent appears however many ran, within a bounded section, and a
// rerun under one name replaces the earlier run.
func TestHandoffListsEverySubagentWithinBounds(t *testing.T) {
	st := &domain.ThreadState{Agents: map[contracts.AgentID]contracts.Agent{}}
	add := func(id, name string) {
		st.AgentOrder = append(st.AgentOrder, contracts.AgentID(id))
		st.Agents[contracts.AgentID(id)] = contracts.Agent{Name: name, Role: contracts.RoleExecutor, Task: strings.Repeat("t", 4000), Status: contracts.AgentSucceeded}
	}
	add("agent-first", "w0")
	for i := range rosterMaxAgents + 40 {
		add("agent-"+strconv.Itoa(i), "w"+strconv.Itoa(i))
	}
	subs := handoffAgents(st, func(string) string { return strings.Repeat("r", resultNotebookBytes) })
	if len(subs) != rosterMaxAgents+40 {
		t.Fatalf("subagents = %d, want %d", len(subs), rosterMaxAgents+40)
	}
	var b strings.Builder
	writeHandoffAgents(&b, subs)
	out := b.String()
	if !strings.Contains(out, "w0, w1,") || !strings.Contains(out, "### w99 ") {
		t.Fatalf("agents missing:\n%s", out[:500])
	}
	if limit := rosterMaxAgents * (handoffResultFloor + handoffTaskBytes + 200); len(out) > limit {
		t.Fatalf("section = %d bytes, over %d", len(out), limit)
	}
}
