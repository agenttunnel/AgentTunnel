package transport

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/attachments"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return repo
}

func TestSwitchHarnessForksTheWholeThreadOntoTheNewHarness(t *testing.T) {
	ctx := context.Background()
	eng := domain.NewEngine(domain.NewMemoryStore(), nil)
	eng.Start(ctx)
	t.Cleanup(eng.Close)
	repo := gitRepo(t)
	st := settings.New(t.TempDir())
	st.AddProject(settings.Project{ID: "p1", Name: "proj", Path: repo})
	logs := logstore.New(t.TempDir())
	attach := attachments.New(t.TempDir())
	disp := NewDispatcher(DispatcherDeps{Engine: eng, Logs: logs, Settings: st, Attachments: attach})
	f := &draftFixture{t: t, ctx: ctx, eng: eng, disp: disp}

	src := f.mustCall("thread.create", map[string]any{"title": "Login", "projectId": "p1", "worktree": true}).(map[string]any)["threadId"].(contracts.ThreadID)
	srcState := f.threadState(src)
	if srcState.Worktree == nil {
		t.Fatal("source has no worktree")
	}
	if err := os.WriteFile(filepath.Join(srcState.Worktree.Path, "login.go"), []byte("package login\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	img, err := attach.Save(src, "shot.png", pngBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []contracts.MessageSent{
		{MessageID: "m1", Author: "user", Text: "fix login", Images: []contracts.ImageRef{img}},
		{MessageID: "m2", Author: "orchestrator", Text: "fixed"},
	} {
		msg := m
		if err := eng.Dispatch(ctx, contracts.Command{ID: "append-" + msg.MessageID, Type: contracts.CmdMessageAppend, ThreadID: src, Message: &msg}); err != nil {
			t.Fatal(err)
		}
	}
	call := contracts.LogEntry{AgentID: "agent-orchestrator", Kind: contracts.LogTool, Text: "write login.go", At: time.Now()}
	if err := logs.Append(src, call); err != nil {
		t.Fatal(err)
	}
	srcState = f.threadState(src)

	out := f.mustCall("thread.switchHarness", map[string]any{"threadId": src, "harness": "pi"})
	forkID := out.(map[string]any)["threadId"].(contracts.ThreadID)
	fork := f.threadState(forkID)
	if forkID == src || fork.ProjectID != "p1" || fork.ParentThreadID != "" {
		t.Fatalf("fork = %+v, want a new top-level thread in the project", fork)
	}
	if fork.SoloRuntime == nil || fork.SoloRuntime.Harness != "pi" {
		t.Fatalf("fork runtime = %+v, want solo on pi", fork.SoloRuntime)
	}
	if len(fork.Messages) != 2 || fork.Turn != srcState.Turn {
		t.Fatalf("fork messages = %+v turn %d, want the source's %d turns", fork.Messages, fork.Turn, srcState.Turn)
	}
	for i, m := range fork.Messages {
		if want := srcState.Messages[i]; m.ID != want.ID || !m.At.Equal(want.At) || m.Turn != want.Turn {
			t.Fatalf("fork message %d = %+v, want %+v", i, m, want)
		}
	}
	if imgs := fork.Messages[0].Images; len(imgs) != 1 {
		t.Fatalf("fork images = %+v, want the source's image", imgs)
	} else if _, _, err := attach.Open(forkID, imgs[0].ID); err != nil {
		t.Fatalf("fork image is not the fork's own: %v", err)
	}
	if got := logs.AllAgentEntries(forkID, "agent-orchestrator"); len(got) != 1 || got[0].Text != call.Text {
		t.Fatalf("fork log = %+v, want the source's tool call", got)
	}
	if fork.Worktree == nil || worktree.SamePath(fork.Worktree.Path, srcState.Worktree.Path) {
		t.Fatalf("fork worktree = %+v, want its own", fork.Worktree)
	}
	if data, err := os.ReadFile(filepath.Join(fork.Worktree.Path, "login.go")); err != nil || string(data) != "package login\n" {
		t.Fatalf("fork misses the source's uncommitted file: %q %v", data, err)
	}
	if got := f.threadState(src); got.SoloRuntime != nil || len(got.Messages) != 2 {
		t.Fatalf("source changed: %+v", got)
	}
}

func TestSwitchHarnessRefusesAnEmptyThreadAndUnknownHarness(t *testing.T) {
	f := newDraftFixture(t)
	src := f.mustCall("thread.create", map[string]any{"title": "Login", "projectId": "p1"}).(map[string]any)["threadId"].(contracts.ThreadID)
	for name, params := range map[string]map[string]any{
		"no turns":        {"threadId": src, "harness": "pi"},
		"unknown harness": {"threadId": src, "harness": "nope"},
	} {
		if _, err := f.call("thread.switchHarness", params); err == nil {
			t.Fatalf("%s: switch accepted", name)
		}
	}
	if threads, _ := f.eng.Threads(context.Background()); len(threads) != 1 {
		t.Fatalf("refused switches left threads behind: %v", threads)
	}
}
