package orchestrator

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// A spawn request a last-wave subagent posts has no pass left to decide it. It
// is reported in the turn's outcome note and then gone: the next turn must not
// adopt it from the tool inbox.
func TestLastWaveSpawnRequestDoesNotOutliveTurn(t *testing.T) {
	var mu sync.Mutex
	var prompts []string
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		if spec.Role == contracts.RoleOrchestrator && !strings.Contains(spec.Prompt, "Name this coding session") {
			mu.Lock()
			prompts = append(prompts, spec.Prompt)
			mu.Unlock()
		}
		script := `if [ "$AT_ROLE" = "orchestrator" ]; then
  printf '%s\n' "__AGENTTUNNEL_TOOL__ {\"name\":\"dispatch_task\",\"taskId\":\"impl$AT_PASS\",\"task\":\"work\",\"role\":\"executor\"}"
  printf '{"type":"text","text":"report-%s"}\n' "$AT_PASS"
else
  printf '{"type":"text","text":"tool spawn --role executor --name child --task \\"later work\\"\\n"}\n'
fi`
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
	})
	orch := New(r)
	if err := orch.RunTurn(ctx, "t1", "first request"); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if left := r.DrainTools("t1"); len(left) != 0 {
		t.Fatalf("tool inbox kept %d call(s) past the turn: %+v", len(left), left)
	}
	state, _ := eng.State(ctx, "t1")
	if msgs := orchestratorMessages(state); len(msgs) != 1 || !strings.Contains(msgs[0], "spawn request(s) were not decided") {
		t.Fatalf("final messages = %q, want the undecided request reported", msgs)
	}

	mu.Lock()
	turnTwo := len(prompts)
	mu.Unlock()
	if err := orch.RunTurn(ctx, "t1", "second request"); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	mu.Lock()
	first := prompts[turnTwo]
	mu.Unlock()
	if strings.Contains(first, "Pending spawn requests") || strings.Contains(first, "later work") {
		t.Fatalf("turn 2 adopted turn 1's spawn request:\n%s", first)
	}
}

// A subagent is judged against this turn's request, not a steer the user sent
// since, and a relaunched thread's request comes from its controller.
func TestUserRequestForPrefersTheTurnsRequest(t *testing.T) {
	r, _, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	send := func(author, text string) {
		t.Helper()
		if err := r.engine.Dispatch(ctx, contracts.Command{
			ID: fmt.Sprintf("m-%s-%s", author, text), Type: contracts.CmdMessageAppend, ThreadID: "t1",
			Message: &contracts.MessageSent{MessageID: "id-" + text, Author: author, Text: text},
		}); err != nil {
			t.Fatal(err)
		}
	}
	send("user", "original request")
	send("user", "steer: also fix the tests")
	if got := r.userRequestFor(ctx, "t1"); got != "steer: also fix the tests" {
		t.Fatalf("without a turn the latest user message stands in, got %q", got)
	}
	r.setTurnRequest("t1", "original request")
	if got := r.userRequestFor(ctx, "t1"); got != "original request" {
		t.Fatalf("request = %q, want the turn's own", got)
	}
	r.clearTurnRequest("t1")

	if err := r.engine.Dispatch(ctx, contracts.Command{ID: "ctl", Type: contracts.CmdThreadControl, ThreadID: "t1", Controller: "t-lead"}); err != nil {
		t.Fatal(err)
	}
	send("t-lead", "relaunched prompt")
	if got := r.userRequestFor(ctx, "t1"); got != "relaunched prompt" {
		t.Fatalf("request = %q, want the controller's opener", got)
	}
}

// A rerun under the same name replaces the earlier result; both would put a
// stale or failed one in every later prompt.
func TestRerunReplacesNotebookResult(t *testing.T) {
	script := `if [ "$AT_TASK" = "first" ]; then printf '{"type":"text","text":"old result"}\n'; else printf '{"type":"text","text":"new result"}\n'; fi`
	r, _, _ := newHarness(t, script)
	runBatch(t, r, []contracts.DispatchTask{{AgentID: "agent-a1", Name: "impl", Role: contracts.RoleExecutor, Task: "first"}})
	runBatch(t, r, []contracts.DispatchTask{{AgentID: "agent-a2", Name: "impl", Role: contracts.RoleExecutor, Task: "second"}})
	entries := r.Notebook("t1").Get("result_impl")
	if len(entries) != 1 || entries[0].Value != "new result" {
		t.Fatalf("result_impl = %+v, want only the latest run", entries)
	}
}
