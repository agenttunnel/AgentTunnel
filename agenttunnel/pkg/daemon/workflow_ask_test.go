package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// The workflow run's monitor over the real daemon surface: a workflow.ask call
// mid-run spawns a fresh question agent with the run snapshot as its prompt,
// so the tests below go through the WS JSON-RPC wire, not Runner.WorkflowAsk
// directly. The scripted harness logs the prompt it was handed and answers
// from the question the prompt ends with, and the run — waiting at its human
// gate — must come out of the question untouched.
func TestWorkflowAskAnswersWhileRunInFlight(t *testing.T) {
	promptLog := filepath.Join(t.TempDir(), "wf-ask-prompts.log")
	t.Setenv("QA_WF_ASK_PROMPT_LOG", promptLog)

	script := `case "$1" in
*"You are the orchestrator of a workflow run:"*)
  printf '<<<wf-prompt>>>\n%s\n' "$1" >> "$QA_WF_ASK_PROMPT_LOG"
  q=$(printf '%s\n' "$1" | awk '/^Question:$/{getline; print; exit}')
  case "$q" in
  *ZAQ1*) printf '{"type":"text","text":"wf-answer-one"}\n' ;;
  *ZAQ2*) printf '{"type":"text","text":"wf-answer-two"}\n' ;;
  *)      printf '{"type":"text","text":"unexpected question: %s"}\n' "$q" ;;
  esac
  ;;
*)
  printf '{"type":"text","text":"not a run question"}\n'
  ;;
esac`
	driver := providers.NewGenericDriver(contracts.HarnessOpenCode, "sh", func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", titleAwareScript(spec.Prompt, "Auto title", script), "sh", spec.Prompt}, PromptVia: "arg"}, nil
	}, providers.JSONLineTranslator{})
	d, err := New(context.Background(), Options{
		StateDir: t.TempDir(),
		Token:    "secret",
		Registry: providers.NewRegistry(driver),
		Roles:    contracts.NewRoleRegistry(contracts.BuiltinRoles()...),
		Config:   orchestrator.Config{MaxPasses: 2, MaxConcurrency: 2},
	})
	if err != nil {
		t.Fatalf("daemon: %v", err)
	}
	t.Cleanup(d.Close)

	conn, _ := dialWS(t, d)
	in := &wsInbox{t: t, c: conn}

	in.call("s", "settings.set", map[string]any{"workflows": true})
	var saved struct {
		ID string `json:"id"`
	}
	json.Unmarshal(in.call("w", "workflow.save", gatedWorkflow()).Result, &saved)
	if saved.ID == "" {
		t.Fatal("a saved workflow has no id")
	}

	var run struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.Unmarshal(in.call("r", "workflow.run", map[string]any{
		"workflowId": saved.ID, "general": true, "task": "make the tokens tiny",
	}).Result, &run)
	if run.ID == "" {
		t.Fatal("the run has no id")
	}

	ask := func(id, question string) string {
		t.Helper()
		var reply struct {
			Answer string `json:"answer"`
		}
		json.Unmarshal(in.call(id, "workflow.ask", map[string]any{
			"runId": run.ID, "question": question,
		}).Result, &reply)
		return reply.Answer
	}

	const (
		q1 = "What is stacked behind ZAQ1 the gate?"
		q2 = "Who reviews ZAQ2 when it lands?"
	)
	if a := ask("1", q1); a != "wf-answer-one" {
		t.Fatalf("first workflow.ask answer = %q, want wf-answer-one", a)
	}
	if a := ask("2", q2); a != "wf-answer-two" {
		t.Fatalf("second workflow.ask answer = %q, want wf-answer-two", a)
	}

	// A question about an unknown run is refused, and a blank one is refused
	// before any agent runs.
	if resp := in.call("3", "workflow.ask", map[string]any{"runId": "run-none", "question": "hi"}); resp.Error == nil ||
		!strings.Contains(resp.Error.Message, "not found") {
		t.Fatalf("unknown run error = %v, want not found", resp.Error)
	}
	if resp := in.call("4", "workflow.ask", map[string]any{"runId": run.ID, "question": "  "}); resp.Error == nil ||
		!strings.Contains(resp.Error.Message, "question is required") {
		t.Fatalf("blank question error = %v, want question is required", resp.Error)
	}

	blob, err := os.ReadFile(promptLog)
	if err != nil {
		t.Fatal(err)
	}
	// Each prompt follows a <<<wf-prompt>>> marker; the two asks are strictly
	// sequential, so the log order is the call order.
	var prompts []string
	for _, section := range strings.Split(string(blob), "<<<wf-prompt>>>\n") {
		if section != "" {
			prompts = append(prompts, strings.TrimSuffix(section, "\n"))
		}
	}
	if len(prompts) != 2 {
		t.Fatalf("captured %d prompts, want 2:\n%s", len(prompts), blob)
	}
	for _, want := range []string{"make the tokens tiny", "Gate (human): waiting", q1} {
		if !strings.Contains(prompts[0], want) {
			t.Fatalf("first prompt missing %q:\n%s", want, prompts[0])
		}
	}
	for _, want := range []string{"Previous questions about this run:", "Q: " + q1, "A: wf-answer-one", q2} {
		if !strings.Contains(prompts[1], want) {
			t.Fatalf("second prompt missing %q:\n%s", want, prompts[1])
		}
	}

	// The run was never touched: it still waits at its gate.
	var after struct {
		Status string `json:"status"`
		Nodes  map[string]struct {
			Status string `json:"status"`
		} `json:"nodes"`
	}
	json.Unmarshal(in.call("5", "workflow.runGet", map[string]any{"runId": run.ID}).Result, &after)
	if after.Status != "active" || after.Nodes["h"].Status != "waiting" {
		t.Fatalf("run after questions = %s/%s, want active and the gate still waiting", after.Status, after.Nodes["h"].Status)
	}
}
