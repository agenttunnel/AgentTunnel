package orchestrator

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// prRepo returns a clone on branch "feature" holding one commit that origin's
// main lacks. The clone is the thread's working directory.
func prRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	clone := filepath.Join(root, "clone")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(root, "init", "-q", "--bare", "-b", "main", origin)
	git(root, "clone", "-q", origin, clone)
	git(clone, "checkout", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(clone, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(clone, "add", "a.txt")
	git(clone, "commit", "-q", "-m", "base")
	git(clone, "push", "-q", "-u", "origin", "main")
	git(clone, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(clone, "parser.go"), []byte("package parser // the PR's change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(clone, "add", "parser.go")
	git(clone, "commit", "-q", "-m", "add the parser")
	return clone
}

// The first interview turn ingests the PR: its prompt carries the branch, the
// commits and the diff, and asks for the summary and diagrams. The next turn
// is a question: the same PR context plus the conversation, no ingestion.
func TestInterviewIngestsThenAnswers(t *testing.T) {
	var mu sync.Mutex
	var prompts []string
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		// Title generation spawns the harness too; only interview passes count.
		if strings.Contains(spec.Prompt, interviewHeader) {
			mu.Lock()
			prompts = append(prompts, spec.Prompt)
			mu.Unlock()
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"I added a parser."}\n'`}, PromptVia: "stdin"}, nil
	})
	r.settings.SetWorkdir(prRepo(t))
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode})
	if err := eng.Dispatch(ctx, contracts.Command{ID: "iv", Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: ptr(true)}); err != nil {
		t.Fatal(err)
	}

	beginTurn(t, eng, ctx, "turn-1", "Walk me through this PR.")
	if err := New(r).RunTurn(ctx, "t1", "Walk me through this PR."); err != nil {
		t.Fatalf("ingestion turn: %v", err)
	}
	beginTurn(t, eng, ctx, "turn-2", "Why a new file?")
	if err := New(r).RunTurn(ctx, "t1", "Why a new file?"); err != nil {
		t.Fatalf("question turn: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 2 {
		t.Fatalf("passes = %d, want 2", len(prompts))
	}
	for i, p := range prompts {
		for _, want := range []string{"you are this pull request", "Branch feature, compared with origin/main", "add the parser", "+package parser // the PR's change", "parser.go"} {
			if !strings.Contains(p, want) {
				t.Fatalf("prompt %d missing %q:\n%s", i, want, p)
			}
		}
		if strings.Contains(p, soloHeader) {
			t.Fatalf("prompt %d is the plain solo prompt", i)
		}
	}
	if !strings.Contains(prompts[0], "## Ingestion") || !strings.Contains(prompts[0], "```mermaid") {
		t.Fatalf("first turn should ingest and ask for diagrams:\n%s", prompts[0])
	}
	if !strings.Contains(prompts[0], "```findings") || !strings.Contains(prompts[1], "```findings") {
		t.Fatalf("every interview pass should say how to report findings:\n%s", prompts[1])
	}
	if strings.Contains(prompts[0], `tool subthread --task`) {
		t.Fatalf("an interview on the project checkout has no worktree of its own to hand to a subthread:\n%s", prompts[0])
	}
	if strings.Contains(prompts[1], "## Ingestion") {
		t.Fatalf("second turn should not ingest again:\n%s", prompts[1])
	}
	for _, want := range []string{"## Conversation so far", "I added a parser.", "Why a new file?"} {
		if !strings.Contains(prompts[1], want) {
			t.Fatalf("question prompt missing %q:\n%s", want, prompts[1])
		}
	}
}

// A branch with nothing to review fails the turn before any model runs, and
// since it left no reply, the next turn ingests again.
func TestInterviewWithNoChangesFailsTheTurn(t *testing.T) {
	ran := false
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		if strings.Contains(spec.Prompt, interviewHeader) {
			ran = true
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"x"}\n'`}, PromptVia: "stdin"}, nil
	})
	repo := prRepo(t)
	if out, err := exec.Command("git", "-C", repo, "checkout", "-q", "main").CombinedOutput(); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	r.settings.SetWorkdir(repo)
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode})
	if err := eng.Dispatch(ctx, contracts.Command{ID: "iv", Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	beginTurn(t, eng, ctx, "turn-1", "Walk me through this PR.")
	err := New(r).RunTurn(ctx, "t1", "Walk me through this PR.")
	if err == nil || !strings.Contains(err.Error(), "no changes against origin/main") {
		t.Fatalf("turn error = %v", err)
	}
	if ran {
		t.Fatal("no harness should run when there is nothing to review")
	}
	st, _ := eng.State(ctx, "t1")
	if !ingesting(st) {
		t.Fatal("a failed ingestion should leave the thread ready to ingest again")
	}
}

func ptr[T any](v T) *T { return &v }

// An interview offers the subthread tool only while the thread may use it.
func TestInterviewSubthreadOffer(t *testing.T) {
	view := gitdiff.BranchView{Branch: "pr", Base: "origin/release", Diff: "+x\n", Stat: "a | 1 +"}
	with := BuildInterviewPrompt(one(view), false, "", "q", nil, true, "", "")
	without := BuildInterviewPrompt(one(view), false, "", "q", nil, false, "", "")
	if !strings.Contains(with, "tool subthread --task") || !strings.Contains(with, "Never start one unasked") {
		t.Fatalf("subthreads offered, prompt:\n%s", with)
	}
	if strings.Contains(without, "subthread") {
		t.Fatalf("subthreads not offered, prompt:\n%s", without)
	}
}

// The user's review rules reach every pass, ingestion and questions alike.
func TestInterviewCarriesReviewRules(t *testing.T) {
	view := gitdiff.BranchView{Branch: "pr", Base: "main", Diff: "+x\n", Stat: "a | 1 +"}
	for _, ingest := range []bool{true, false} {
		got := BuildInterviewPrompt(one(view), ingest, "", "q", nil, false, "  - Every exported func has a doc comment.\n", "")
		if !strings.Contains(got, "## Review rules") || !strings.Contains(got, "- Every exported func has a doc comment.") {
			t.Fatalf("ingest=%v: rules missing:\n%s", ingest, got)
		}
	}
	if strings.Contains(BuildInterviewPrompt(one(view), true, "", "q", nil, false, " ", ""), "Review rules") {
		t.Fatal("blank rules add no section")
	}
}
