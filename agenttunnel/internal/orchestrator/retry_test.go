package orchestrator

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// latestNamed is the newest agent recorded under name.
func latestNamed(state *domain.ThreadState, name string) contracts.Agent {
	var found contracts.Agent
	for _, id := range state.AgentOrder {
		if a := state.Agents[id]; a.Name == name {
			found = a
		}
	}
	return found
}

func orchestratorReport(state *domain.ThreadState) string {
	for i := len(state.Messages) - 1; i >= 0; i-- {
		if m := state.Messages[i]; m.Author == "orchestrator" {
			return m.Text
		}
	}
	return ""
}

// counterScript fails the first `fails` runs of an executor with no output,
// then succeeds; the lead runs lead.
func counterScript(t *testing.T, fails int, lead string) string {
	counter := filepath.Join(t.TempDir(), "runs")
	return fmt.Sprintf(`if [ "$AT_ROLE" = "orchestrator" ]; then
%s
exit 0
fi
if [ "$AT_ROLE" != "executor" ]; then printf '{"type":"text","text":"Title"}\n'; exit 0; fi
n=$(cat %[2]q 2>/dev/null || echo 0); n=$((n+1)); echo $n > %[2]q
if [ $n -le %[3]d ]; then exit 1; fi
printf '{"type":"text","text":"impl done"}\n'`, lead, counter, fails)
}

const dispatchImplOnFirstPass = `if [ "$AT_PASS" = "0" ]; then
  printf '%s\n' '__AGENTTUNNEL_TOOL__ {"name":"dispatch_task","taskId":"impl","task":"implement","role":"executor"}'
fi
printf '{"type":"text","text":"report-%s"}\n' "$AT_PASS"`

func TestSubagentSilentFailureIsRetriedFresh(t *testing.T) {
	r, eng, ctx := newHarness(t, counterScript(t, 1, dispatchImplOnFirstPass))
	if err := New(r).RunTurn(ctx, "t1", "build it"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if a := latestNamed(state, "impl"); a.Status != contracts.AgentSucceeded {
		t.Fatalf("impl = %s (%s), want succeeded after one fresh retry", a.Status, a.Reason)
	}
	if got := state.Shared[resultKeyPrefix+"impl"]; !strings.Contains(got, "impl done") {
		t.Fatalf("result = %q", got)
	}
}

func TestSubagentStderrOnlyRunFailsAndReplacesStaleResult(t *testing.T) {
	r, eng, ctx := newHarness(t, `echo "quota exceeded" >&2`)
	r.notebookFor("t1").Set(resultKeyPrefix+"impl", "old success", "agent-old")
	task := contracts.DispatchTask{AgentID: "agent-impl", Name: "impl", Role: contracts.RoleExecutor, Task: "implement"}
	if err := r.Dispatch(ctx, "t1", []contracts.DispatchTask{task}); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, "t1", []contracts.DispatchTask{task}); err != nil {
		t.Fatalf("run: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if a := state.Agents["agent-impl"]; a.Status != contracts.AgentFailed {
		t.Fatalf("impl = %s, want failed: stderr alone is no result", a.Status)
	}
	got := state.Shared[resultKeyPrefix+"impl"]
	if !strings.HasPrefix(got, "[failed: ") {
		t.Fatalf("result = %q, want the failure to replace the stale success", got)
	}
}

func TestFailedLastWaveEarnsARecoveryRound(t *testing.T) {
	// The only budgeted pass dispatches impl, which fails on both attempts.
	// The recovery round re-dispatches it, and the third run succeeds.
	lead := `if [ "$AT_PASS" = "0" ] || [ "$1" = "retry" ]; then
  printf '%s\n' '__AGENTTUNNEL_TOOL__ {"name":"dispatch_task","taskId":"impl","task":"implement","role":"executor"}'
fi
printf '{"type":"text","text":"report-%s"}\n' "$AT_PASS"`
	script := counterScript(t, 2, lead)
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		flag := ""
		if strings.Contains(spec.Prompt, "failed or were cancelled: impl") {
			flag = "retry"
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script, "sh", flag}, PromptVia: "stdin"}, nil
	})
	r.cfg.MaxPasses = 1
	if err := New(r).RunTurn(ctx, "t1", "build it"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if a := latestNamed(state, "impl"); a.Status != contracts.AgentSucceeded {
		t.Fatalf("impl = %s (%s), want the recovery round's retry to succeed", a.Status, a.Reason)
	}
	report := orchestratorReport(state)
	if strings.Contains(report, "failed or were cancelled") || !strings.HasPrefix(report, "report-2") {
		t.Fatalf("report = %q, want the closing pass after a clean recovery", report)
	}
}

func TestLeadPassThatCrashesAfterDispatchKeepsItsWork(t *testing.T) {
	lead := `if [ "$AT_PASS" = "0" ]; then
  printf '%s\n' '__AGENTTUNNEL_TOOL__ {"name":"dispatch_task","taskId":"impl","task":"implement","role":"executor"}'
  exit 1
fi
printf '{"type":"text","text":"report-%s"}\n' "$AT_PASS"`
	r, eng, ctx := newHarness(t, counterScript(t, 0, lead))
	if err := New(r).RunTurn(ctx, "t1", "build it"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	state, _ := eng.State(ctx, "t1")
	if a := latestNamed(state, "impl"); a.Status != contracts.AgentSucceeded {
		t.Fatalf("impl = %s (%s), want the crashed pass's dispatch to run", a.Status, a.Reason)
	}
}

func TestLeadPassSilentFailureIsRetriedFresh(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "lead")
	lead := fmt.Sprintf(`n=$(cat %[1]q 2>/dev/null || echo 0); n=$((n+1)); echo $n > %[1]q
if [ $n -eq 1 ]; then exit 1; fi
printf '{"type":"text","text":"report-%%s"}\n' "$AT_PASS"`, counter)
	r, eng, ctx := newHarness(t, counterScript(t, 0, lead))
	if err := New(r).RunTurn(ctx, "t1", "hello"); err != nil {
		t.Fatalf("run turn: %v, want the failed pass retried", err)
	}
	state, _ := eng.State(ctx, "t1")
	if report := orchestratorReport(state); report != "report-0" {
		t.Fatalf("report = %q", report)
	}
}

func TestFailedClosingPassDoesNotFailTheTurn(t *testing.T) {
	lead := `if [ "$AT_PASS" = "1" ]; then exit 1; fi
` + dispatchImplOnFirstPass
	r, eng, ctx := newHarness(t, counterScript(t, 0, lead))
	r.cfg.MaxPasses = 1
	if err := New(r).RunTurn(ctx, "t1", "build it"); err != nil {
		t.Fatalf("run turn: %v, want the finished work to stand", err)
	}
	state, _ := eng.State(ctx, "t1")
	if a := latestNamed(state, "impl"); a.Status != contracts.AgentSucceeded {
		t.Fatalf("impl = %s", a.Status)
	}
	report := orchestratorReport(state)
	if !strings.HasPrefix(report, "report-0") || !strings.Contains(report, "closing report failed") {
		t.Fatalf("report = %q, want the earlier report and a note", report)
	}
	if lead := state.Agents["agent-orchestrator"]; lead.Status != contracts.AgentSucceeded {
		t.Fatalf("lead = %s", lead.Status)
	}
}
