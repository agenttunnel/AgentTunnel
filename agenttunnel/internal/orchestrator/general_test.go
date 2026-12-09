package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

func TestGeneralWorkdirIsHomeWithFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := GeneralWorkdir("/fallback"); got != home {
		t.Fatalf("GeneralWorkdir = %q, want home %q", got, home)
	}

	t.Setenv("HOME", "")
	if got := GeneralWorkdir("/fallback"); got != "/fallback" {
		t.Fatalf("GeneralWorkdir with no HOME = %q, want the fallback", got)
	}
}

// newGeneralRunner is the harness fixture with one project, a General thread
// g1 and a project thread p2 on it. Every harness spawn is recorded.
func newGeneralRunner(t *testing.T) (*Runner, *[]providers.SessionSpec, context.Context) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	var specs []providers.SessionSpec
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		specs = append(specs, spec)
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"DONE"}\n'`}, PromptVia: "stdin"}, nil
	})
	r.settings.AddProject(settings.Project{ID: "p1", Name: "Tunnel", Path: t.TempDir()})
	mustCreate(t, eng, ctx, contracts.Command{ID: "cg", Type: contracts.CmdThreadCreate, ThreadID: "g1", Title: "Ideas", General: true})
	mustCreate(t, eng, ctx, contracts.Command{ID: "cp", Type: contracts.CmdThreadCreate, ThreadID: "p2", Title: "Fix login", ProjectID: "p1"})
	// The listing skips provisional threads, which have never been used, so
	// the fixtures each get a message to become durable.
	mustMessage(t, eng, ctx, "p2", "m-p2")
	return r, &specs, ctx
}

func mustCreate(t *testing.T, eng *domain.Engine, ctx context.Context, cmd contracts.Command) {
	t.Helper()
	if err := eng.Dispatch(ctx, cmd); err != nil {
		t.Fatalf("dispatch %s: %v", cmd.ID, err)
	}
}

func mustMessage(t *testing.T, eng *domain.Engine, ctx context.Context, thread contracts.ThreadID, id string) {
	t.Helper()
	msg := contracts.MessageSent{MessageID: id, Author: "user", Text: "hello"}
	mustCreate(t, eng, ctx, contracts.Command{ID: "a-" + id, Type: contracts.CmdMessageAppend, ThreadID: thread, Message: &msg})
}

// Every kind of agent on a General thread is told the rules, and sees the
// projects and the other threads. A lead's rules sit in the cached system
// prompt and its listing in the dynamic prompt.
func TestGeneralThreadAgentsGetRulesProjectsAndThreads(t *testing.T) {
	r, specs, ctx := newGeneralRunner(t)

	// Lead pass.
	orchestratorRole, _ := r.roles.Get(contracts.RoleOrchestrator)
	if _, _, err := r.runOrchestratorPass(ctx, "g1", 0, "agent-orch", orchestratorRole,
		SplitPrompt{Static: "STATIC", Dynamic: "DYNAMIC"}, 0, nil); err != nil {
		t.Fatalf("lead pass: %v", err)
	}
	lead := (*specs)[len(*specs)-1]
	if !strings.Contains(lead.SystemPrompt, "## General thread") || !strings.Contains(lead.SystemPrompt, `tool subthread --project`) {
		t.Fatalf("lead system prompt lacks the General rules and subthread route:\n%s", lead.SystemPrompt)
	}
	if !strings.HasPrefix(lead.SystemPrompt, "STATIC") {
		t.Fatalf("lead system prompt should open with the static part:\n%s", lead.SystemPrompt)
	}
	if !strings.Contains(lead.Prompt, "p1 | Tunnel") || !strings.Contains(lead.Prompt, "p2 | Fix login | Tunnel") {
		t.Fatalf("lead prompt lacks the projects and the other thread:\n%s", lead.Prompt)
	}
	if strings.Contains(lead.Prompt, "g1 |") {
		t.Fatalf("the thread lists itself:\n%s", lead.Prompt)
	}

	// Solo session.
	if _, err := r.runSoloPass(ctx, "g1", "agent-solo", contracts.LeadRuntime{Harness: contracts.HarnessOpenCode}, "SOLO", nil, 0, new(sessionRun)); err != nil {
		t.Fatalf("solo pass: %v", err)
	}
	solo := (*specs)[len(*specs)-1]
	if !strings.Contains(solo.Prompt, "## General thread") || !strings.Contains(solo.Prompt, "p2 | Fix login | Tunnel") {
		t.Fatalf("solo prompt lacks the General context:\n%s", solo.Prompt)
	}

	// Subagent: no subthread route, the change goes to the lead or the user.
	tasks := []contracts.DispatchTask{{AgentID: "agent-u", Name: "u", Role: contracts.RoleExecutor, Task: "look around"}}
	if err := r.Dispatch(ctx, "g1", tasks); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, "g1", tasks); err != nil {
		t.Fatal(err)
	}
	sub := (*specs)[len(*specs)-1]
	if !strings.Contains(sub.Prompt, "## General thread") || !strings.Contains(sub.Prompt, "tool thread-read --id") {
		t.Fatalf("subagent prompt lacks the General rules:\n%s", sub.Prompt)
	}
	if strings.Contains(sub.Prompt, "tool subthread") || !strings.Contains(sub.Prompt, "report the change you need to your lead") {
		t.Fatalf("subagent may not start a subthread:\n%s", sub.Prompt)
	}
}

// A project thread's agents get none of the General context, so their prompts
// are unchanged.
func TestProjectThreadPromptsCarryNoGeneralContext(t *testing.T) {
	r, specs, ctx := newGeneralRunner(t)

	orchestratorRole, _ := r.roles.Get(contracts.RoleOrchestrator)
	if _, _, err := r.runOrchestratorPass(ctx, "p2", 0, "agent-orch", orchestratorRole,
		SplitPrompt{Static: "STATIC", Dynamic: "DYNAMIC"}, 0, nil); err != nil {
		t.Fatalf("lead pass: %v", err)
	}
	lead := (*specs)[len(*specs)-1]
	if strings.Contains(lead.SystemPrompt+lead.Prompt, "General thread") || strings.Contains(lead.Prompt, "## Projects") {
		t.Fatalf("project lead got General context:\n%s\n%s", lead.SystemPrompt, lead.Prompt)
	}

	tasks := []contracts.DispatchTask{{AgentID: "agent-p", Name: "p", Role: contracts.RoleExecutor, Task: "fix it"}}
	if err := r.Dispatch(ctx, "p2", tasks); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, "p2", tasks); err != nil {
		t.Fatal(err)
	}
	sub := (*specs)[len(*specs)-1]
	if strings.Contains(sub.Prompt, "General thread") || strings.Contains(sub.Prompt, "thread-read") {
		t.Fatalf("project subagent got General context:\n%s", sub.Prompt)
	}
}

// The thread listing stays within its budget however many threads exist, and
// it leaves out master conversations.
func TestGeneralListingRespectsCapAndSkipsMasterThreads(t *testing.T) {
	r, _, ctx := newGeneralRunner(t)
	long := strings.Repeat("a long title ", 20)
	for i := range 400 {
		id := contracts.ThreadID(fmt.Sprintf("x%03d", i))
		mustCreate(t, r.engine, ctx, contracts.Command{
			ID: fmt.Sprintf("cx%d", i), Type: contracts.CmdThreadCreate, ThreadID: id,
			Title: fmt.Sprintf("%s%d", long, i),
		})
		mustMessage(t, r.engine, ctx, id, "m-"+string(id))
	}
	mustCreate(t, r.engine, ctx, contracts.Command{ID: "cm", Type: contracts.CmdThreadCreate, ThreadID: "master-1", Title: "Home chat", Owner: contracts.ThreadOwnerMaster})
	mustMessage(t, r.engine, ctx, "master-1", "m-master")

	listing := r.generalListing(ctx, "g1")
	_, threads, ok := strings.Cut(listing, "## Threads\n")
	if !ok {
		t.Fatalf("listing has no threads section:\n%s", listing[:200])
	}
	if len(threads) > generalListBudget+200 {
		t.Fatalf("thread listing is %d bytes, over the %d budget", len(threads), generalListBudget)
	}
	if !strings.Contains(threads, "more threads omitted") {
		t.Fatal("a capped listing should say how many threads it left out")
	}
	if strings.Contains(listing, "master-1") || strings.Contains(listing, "Home chat") {
		t.Fatal("the listing carries a master conversation")
	}
}

// The General workdir is home, so a turn on it starts there and not in a project.
func TestGeneralThreadWorkdirIsHome(t *testing.T) {
	r, _, ctx := newGeneralRunner(t)
	home := GeneralWorkdir("")
	if got := r.workdirFor(ctx, "g1"); got != home {
		t.Fatalf("general workdir = %q, want home %q", got, home)
	}
	if got := r.workdirFor(ctx, "p2"); got == home {
		t.Fatal("a project thread must not run in home")
	}
}
