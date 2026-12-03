package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// The plan a lead recorded with task-create lives in the thread, not in the
// lead's process, so it has to come back through the prompt.
func TestLeadPromptCarriesTaskList(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleOrchestrator)
	state := &domain.ThreadState{Tasks: []domain.TaskItem{
		{Name: "api", Title: "build the API", Status: contracts.TaskDoing},
		{Name: "docs", Title: "write docs", Status: contracts.TaskTodo},
	}}
	prompt := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "go", Tasks: renderTasks(state)})
	if !strings.Contains(prompt, "## Task list\n- [doing] api: build the API\n- [todo] docs: write docs\n") {
		t.Fatalf("task list missing from the prompt:\n%s", prompt)
	}
	if bare := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "go"}); strings.Contains(bare, "## Task list") {
		t.Fatalf("empty task list rendered a section:\n%s", bare)
	}
}

// The first pass has no results to summarise, so it is not asked for an
// outcome it cannot have read.
func TestFirstPassDoesNotAskForOutcome(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleOrchestrator)
	first := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "go", Pass: 0})
	if strings.Contains(first, "then summarise the outcome") || !strings.Contains(first, "do not report outcomes you have not read") {
		t.Fatalf("pass 0 prompt asks for an outcome:\n%s", first)
	}
	later := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "go", Pass: 1})
	if !strings.Contains(later, "then summarise the outcome") {
		t.Fatalf("later pass prompt no longer asks for the outcome:\n%s", later)
	}
}

// A note the last wave wrote is in the closing pass's prompt; without the drain
// it sat in the tool inbox until it was dropped.
func TestClosingPassReadsLastWaveNotes(t *testing.T) {
	script := `if [ "$AT_ROLE" = "orchestrator" ]; then
  printf '%s\n' "__AGENTTUNNEL_TOOL__ {\"name\":\"dispatch_task\",\"taskId\":\"impl$AT_PASS\",\"task\":\"work $AT_PASS\",\"role\":\"executor\"}"
  printf '{"type":"text","text":"report-%s"}\n' "$AT_PASS"
else
  printf '%s\n' "__AGENTTUNNEL_TOOL__ {\"name\":\"note\",\"text\":\"LASTWAVE-NOTE\"}"
  printf '{"type":"text","text":"done"}\n'
fi`
	_, prompts := runRecorded(t, script, 1)
	closing, ok := prompts[2]
	if !ok {
		t.Fatalf("no closing pass ran; passes seen: %v", prompts)
	}
	if !strings.Contains(closing, "LASTWAVE-NOTE") {
		t.Fatalf("closing pass prompt lacks the last wave's note:\n%s", closing)
	}
}
