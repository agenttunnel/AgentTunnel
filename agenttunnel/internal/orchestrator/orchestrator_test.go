package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

func TestOrchestratorRunTurnDispatchesAndReports(t *testing.T) {
	script := `if [ "$AT_PASS" = "0" ]; then
  printf '%s\n' '__AGENTTUNNEL_TOOL__ {"name":"dispatch_task","taskId":"impl","task":"implement the feature","role":"executor"}'
fi
printf '{"type":"text","text":"report-%s"}\n' "$AT_PASS"
printf '{"usage":{"input_tokens":1,"output_tokens":1}}\n'`

	r, eng, ctx := newHarness(t, script)
	orch := New(r)
	if err := orch.RunTurn(ctx, "t1", "please build the feature"); err != nil {
		t.Fatalf("run turn: %v", err)
	}

	state, _ := eng.State(ctx, "t1")
	if state.Agents["agent-orchestrator"].Status != contracts.AgentSucceeded {
		t.Fatalf("orchestrator status = %s", state.Agents["agent-orchestrator"].Status)
	}
	if state.Agents["agent-impl"].Status != contracts.AgentSucceeded {
		t.Fatalf("impl status = %s", state.Agents["agent-impl"].Status)
	}

	found := false
	for _, m := range state.Messages {
		if m.Author == "orchestrator" && strings.HasPrefix(m.Text, "report-1") {
			found = true
		}
	}
	if !found {
		t.Fatalf("orchestrator final message missing: %+v", state.Messages)
	}

	rollup := state.ThreadUsage()
	if rollup.Orchestrator.Total() == 0 {
		t.Fatal("orchestrator usage not recorded")
	}
	if rollup.Subagents.Total() == 0 {
		t.Fatal("subagent usage not recorded")
	}
}

func TestOrchestratorPromptCarriesContext(t *testing.T) {
	r, _, _ := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	role, _ := r.roles.Get(contracts.RoleOrchestrator)

	prompt := BuildOrchestratorPrompt(OrchestratorPrompt{
		Role:        role,
		UserMessage: "do the thing",
		Inherited:   "GUIDE-MARKER",
		Shared:      "## Shared context\n### k\n- [a] v\n",
		Roster:      "- explore (planner): x [succeeded]\n",
		Pass:        0,
	})
	for _, want := range []string{"GUIDE-MARKER", "Shared context", "Agents already dispatched", "do the thing", "$AT_TOOL"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestOrchestratorPromptWarnsOnLaterPasses(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleOrchestrator)
	prompt := BuildOrchestratorPrompt(OrchestratorPrompt{
		Role:        role,
		UserMessage: "do the thing",
		Roster:      "- explore (planner): x [succeeded]\n",
		Pass:        1,
	})
	if !strings.Contains(prompt, "pass 2") || !strings.Contains(prompt, "do not dispatch work that succeeded again") {
		t.Fatalf("later pass should warn against re-dispatching:\n%s", prompt)
	}
}

func TestOrchestratorPromptCarriesSteering(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleOrchestrator)
	prompt := BuildOrchestratorPrompt(OrchestratorPrompt{
		Role:        role,
		UserMessage: "do the thing",
		Pass:        1,
		Steering:    []string{"stop and fix the tests first"},
	})
	if !strings.Contains(prompt, "## Steering") || !strings.Contains(prompt, "stop and fix the tests first") {
		t.Fatalf("steering missing from the prompt:\n%s", prompt)
	}
}

func TestOrchestratorPromptCarriesHistory(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleOrchestrator)
	prompt := BuildOrchestratorPrompt(OrchestratorPrompt{
		Role:        role,
		UserMessage: "what is steering?",
		History:     "- user: plan the auth refactor\n- orchestrator: here is the plan",
	})
	const section = "## Conversation so far"
	at := strings.Index(prompt, section)
	if at < 0 || !strings.Contains(prompt, "plan the auth refactor") {
		t.Fatalf("history missing from the prompt:\n%s", prompt)
	}
	if request := strings.Index(prompt, "## User request"); at > request {
		t.Fatalf("history must precede the user request:\n%s", prompt)
	}

	bare := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "do the thing"})
	if strings.Contains(bare, section) {
		t.Fatalf("empty history should render no section:\n%s", bare)
	}
}

func TestPriorMessagesExcludesCurrentTurn(t *testing.T) {
	msg := func(author, text string) domain.Message { return domain.Message{Author: author, Text: text} }
	state := &domain.ThreadState{Messages: []domain.Message{
		msg("user", "A"),
		msg("orchestrator", "reply to A"),
		msg("user", "B"),
		msg("steering", "change course"),
	}}
	got := priorMessages(state, "B")
	if len(got) != 2 || got[0].Text != "A" || got[1].Text != "reply to A" {
		t.Fatalf("prior messages = %+v, want the messages before turn B", got)
	}

	// A subthread appends no user message, so nothing matches the brief.
	sub := &domain.ThreadState{Messages: []domain.Message{msg("user", "A"), msg("orchestrator", "reply")}}
	if got := priorMessages(sub, "brief"); len(got) != 2 {
		t.Fatalf("subthread prior messages = %+v, want all messages", got)
	}
}

func TestRenderHistoryKeepsNewestWithinBudget(t *testing.T) {
	if got := renderHistory(nil); got != "" {
		t.Fatalf("empty history rendered %q", got)
	}

	long := strings.Repeat("x", historyMessageClip*2)
	var messages []domain.Message
	for i := 0; i < 40; i++ {
		messages = append(messages, domain.Message{Author: "user", Text: fmt.Sprintf("m%02d %s", i, long)})
	}
	got := renderHistory(messages)
	if limit := historyBudget + outlineBudget + 200; len(got) > limit {
		t.Fatalf("history is %d chars, budget %d", len(got), limit)
	}
	if !strings.Contains(got, "m39 ") {
		t.Fatalf("newest message dropped")
	}
	// What the budget leaves out is outlined, and past that counted.
	if !strings.Contains(got, "- user: m20 ") || strings.Contains(got, strings.Repeat("x", 200)+"\n- user: m21") {
		t.Fatalf("an older message is missing or not shortened")
	}
	if line := got[strings.Index(got, "- user: m20 "):]; strings.Index(line, "\n") > outlineMessageClip+20 {
		t.Fatalf("outlined message is %d bytes", strings.Index(line, "\n"))
	}
	var many []domain.Message
	for i := 0; i < 200; i++ {
		many = append(many, domain.Message{Author: "user", Text: fmt.Sprintf("n%03d %s", i, long)})
	}
	if got := renderHistory(many); strings.Contains(got, "n000 ") || !strings.Contains(got, "older ones left out") {
		t.Fatalf("the outline ignored its budget")
	}
	// The newest message is clipped to its head and tail, not cut off.
	last := got[strings.LastIndex(got, "- user: m39 "):]
	if !strings.HasPrefix(last, "- user: m39 ") || !strings.Contains(last, "bytes clipped") || len(last) > historyMessageClip+100 {
		t.Fatalf("newest message not clipped to %d chars: %d bytes", historyMessageClip, len(last))
	}
}

func TestOrchestratorPromptListsPendingSpawnRequests(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleOrchestrator)
	pending := "## Pending spawn requests\n- inner — from outer (agent-outer-1): executor — \"inner work\"\n"
	prompt := BuildOrchestratorPrompt(OrchestratorPrompt{
		Role:          role,
		UserMessage:   "do the thing",
		PendingSpawns: pending,
	})
	if !strings.Contains(prompt, "## Pending spawn requests") || !strings.Contains(prompt, "inner") {
		t.Fatalf("pending requests missing from the prompt:\n%s", prompt)
	}

	bare := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "do the thing"})
	if strings.Contains(bare, "Pending spawn") {
		t.Fatalf("no requests should render no section:\n%s", bare)
	}
}

// The full loop, driven by printed `$AT_TOOL` lines: the executor's request
// (pre-seeded as if posted during wave 0 — the daemon tests exercise the real
// HTTP path) pends, surfaces in a later pass prompt, the lead approves it, and
// the child runs parented on the requester.
func TestRunTurnRunsApprovedSpawnProposal(t *testing.T) {
	script := `if [ "$AT_PASS" = "0" ]; then
  printf '%s\n' '{"type":"text","text":"$AT_TOOL tool dispatch --name outer --task \"outer work\"\n"}'
elif [ "$AT_PASS" = "1" ]; then
  printf '%s\n' '{"type":"text","text":"$AT_TOOL tool approve --name inner\n"}'
fi
printf '{"type":"text","text":"report-%s"}\n' "$AT_PASS"`
	r, eng, ctx := newHarness(t, script)
	r.tools.Post("t1", toolbox.Call{
		Kind: toolbox.KindSpawn, AgentID: "agent-outer-1",
		Name: "inner", Role: contracts.RoleTester, Task: "inner work",
	})

	if err := New(r).RunTurn(ctx, "t1", "please build the feature"); err != nil {
		t.Fatalf("run turn: %v", err)
	}

	state, _ := eng.State(ctx, "t1")
	inner := state.Agents["agent-inner-2"]
	if inner.Status != contracts.AgentSucceeded {
		t.Fatalf("inner status = %s, agents = %+v", inner.Status, state.Agents)
	}
	if inner.ParentAgentID != "agent-outer-1" {
		t.Fatalf("inner parent = %q, want the requester agent-outer-1", inner.ParentAgentID)
	}
	if inner.Role != contracts.RoleTester || inner.Task != "inner work" {
		t.Fatalf("approved request not preserved: %+v", inner)
	}
	if state.Agents["agent-outer-1"].Status != contracts.AgentSucceeded {
		t.Fatalf("outer status = %s", state.Agents["agent-outer-1"].Status)
	}
	if _, ok := state.Shared["result_inner"]; !ok {
		t.Fatalf("inner findings missing from shared context: %+v", state.Shared)
	}
	if got := r.spawns.list("t1"); len(got) != 0 {
		t.Fatalf("approved request left behind: %+v", got)
	}
}

// The subagent prompt offers gated spawn proposals instead of forbidding
// nesting outright: the proposal wording and the approval gate are both pinned.
func TestSubagentPromptOffersSpawnProposals(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleExecutor)
	prompt := BuildSubagentPrompt(role, "implement X", "", "", "", "", false, nil, nil)
	for _, want := range []string{
		`"$AT_TOOL" tool spawn --role executor --name <short-name>`,
		"only runs after the team lead approves",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("subagent prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "Do not spawn more agents") {
		t.Fatalf("subagent prompt should not forbid nesting outright:\n%s", prompt)
	}
}

// The executor role prompt carries the same gated-spawn instruction, since role
// prompts are what custom harnesses see first.
func TestExecutorRolePromptOffersSpawnProposals(t *testing.T) {
	role, ok := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleExecutor)
	if !ok {
		t.Fatal("executor role missing")
	}
	if !strings.Contains(role.SystemPrompt, "tool spawn") ||
		!strings.Contains(role.SystemPrompt, "team lead approves") {
		t.Fatalf("executor role prompt should offer gated spawns:\n%s", role.SystemPrompt)
	}
}

func TestSubagentPromptDocumentsMessageToolOnlyWhenEnabled(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleExecutor)
	if prompt := BuildSubagentPrompt(role, "implement X", "", "", "", "", false, nil, nil); strings.Contains(prompt, "tool message") {
		t.Fatalf("message tool must stay undocumented while the peer mailbox is off:\n%s", prompt)
	}
	prompt := BuildSubagentPrompt(role, "implement X", "", "", "", "", true, nil, nil)
	if !strings.Contains(prompt, `tool message --to <agent name or 'orchestrator'>`) {
		t.Fatalf("message tool missing from the prompt:\n%s", prompt)
	}
}

func TestSubagentPromptCarriesTeammateMessages(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleExecutor)
	prompt := BuildSubagentPrompt(role, "implement X", "", "", "", "", true, []contracts.MailboxPosted{
		{From: "agent-researcher", To: "agent-impl", Kind: "message", Body: "the flaky test is payment.e2e"},
	}, nil)
	if !strings.Contains(prompt, "## Messages from teammates") ||
		!strings.Contains(prompt, "from agent-researcher: the flaky test is payment.e2e") {
		t.Fatalf("teammate messages missing from the prompt:\n%s", prompt)
	}
	if plain := BuildSubagentPrompt(role, "implement X", "", "", "", "", true, nil, nil); strings.Contains(plain, "Messages from teammates") {
		t.Fatalf("no teammates should render no section:\n%s", plain)
	}
}

func TestOrchestratorPromptDocumentsMessageToolOnlyWhenEnabled(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleOrchestrator)
	if prompt := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "do the thing", Pass: 1}); strings.Contains(prompt, "tool message") {
		t.Fatalf("message tool must stay undocumented while the peer mailbox is off:\n%s", prompt)
	}
	prompt := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "do the thing", Pass: 1, PeerMailbox: true})
	if !strings.Contains(prompt, `tool message --to <agent name>`) {
		t.Fatalf("message tool missing from the prompt:\n%s", prompt)
	}
}

func TestOrchestratorPromptCarriesPeerMessages(t *testing.T) {
	role, _ := contracts.NewRoleRegistry(contracts.BuiltinRoles()...).Get(contracts.RoleOrchestrator)
	prompt := BuildOrchestratorPrompt(OrchestratorPrompt{
		Role:         role,
		UserMessage:  "do the thing",
		Pass:         1,
		PeerMessages: "- from agent-researcher: the flaky test is payment.e2e\n- for reviewer from agent-researcher: check the retry loop\n",
		PeerMailbox:  true,
	})
	if !strings.Contains(prompt, "## Peer messages") ||
		!strings.Contains(prompt, "- from agent-researcher: the flaky test is payment.e2e") ||
		!strings.Contains(prompt, "- for reviewer from agent-researcher: check the retry loop") {
		t.Fatalf("peer messages missing from the prompt:\n%s", prompt)
	}
	if plain := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "do the thing", Pass: 1}); strings.Contains(plain, "Peer messages") {
		t.Fatalf("empty peer messages should render no section:\n%s", plain)
	}
}

// A lead's wildcard dispatch mints a task that carries its brief. Calls that
// differ only in brief are distinct work, so both survive the pass's dedupe.
func TestWildcardDispatchMintsTaskWithBrief(t *testing.T) {
	r, _, _ := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	r.settings.SetExperimentalRoles(true)
	for _, brief := range []string{"Count the Go files.", "Count the Markdown files."} {
		r.tools.Post("t1", toolbox.Call{
			Kind: toolbox.KindDispatch, AgentID: "agent-orchestrator",
			Role: contracts.RoleWildcard, Name: "counter", Brief: brief, Task: "count",
		})
	}

	tasks := New(r).toolTasks(context.Background(), "t1", "agent-orchestrator", nil, nil)
	if len(tasks) != 2 {
		t.Fatalf("tasks = %+v, want two distinct wildcard tasks", tasks)
	}
	for i, want := range []string{"Count the Go files.", "Count the Markdown files."} {
		if tasks[i].Role != contracts.RoleWildcard || tasks[i].Brief != want || tasks[i].Task != "count" {
			t.Fatalf("task %d = %+v, want brief %q", i, tasks[i], want)
		}
	}
}
