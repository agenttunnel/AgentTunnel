package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/checkpoint"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func fakeCheckpoints() []contracts.Checkpoint {
	return []contracts.Checkpoint{
		{ID: "cp-1", Turn: 1, AnchorMessageID: "msg-1", Files: 2, Additions: 10, Deletions: 3, Ready: true, CapturedAt: time.Now().UTC()},
		{ID: "cp-2", Turn: 2, AnchorMessageID: "msg-2", Files: 1, Additions: 4, Deletions: 0, Ready: true, CapturedAt: time.Now().UTC()},
		{ID: "cp-3", Turn: 3, AnchorMessageID: "msg-3", Ready: false, Error: "git failed", CapturedAt: time.Now().UTC()},
	}
}

func fakeCheckpointWorkflows() *fakeWorkflows {
	return &fakeWorkflows{
		threads:     []threadListRow{{ID: "th_1aaaaaaaaaaaaaaa", Title: "Ship it", ProjectID: "pr_1"}},
		checkpoints: fakeCheckpoints(),
	}
}

func TestCheckpointListAndDiff(t *testing.T) {
	ctx := context.Background()
	fake := fakeCheckpointWorkflows()

	// list by title ref.
	env, out, _ := newFakeWorkflowsEnv(t, fake)
	if err := runCheckpointList(ctx, env, []string{"Ship it"}); err != nil {
		t.Fatalf("list: %v", err)
	}
	got := out.String()
	for _, want := range []string{"TURN", "CHECKPOINT", "cp-1", "cp-2", "failed", "2 files, +10 −3"} {
		if !strings.Contains(got, want) {
			t.Fatalf("list missing %q:\n%s", want, got)
		}
	}

	// diff by turn number prints the raw unified diff.
	env2, out2, _ := newFakeWorkflowsEnv(t, fake)
	if err := runCheckpointDiff(ctx, env2, []string{"th_1", "2"}); err != nil {
		t.Fatalf("diff: %v", err)
	}
	if !strings.Contains(out2.String(), "diff --git a/x b/x") {
		t.Fatalf("diff output = %q", out2.String())
	}

	// an unknown turn and a non-numeric turn are errors.
	env3, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runCheckpointDiff(ctx, env3, []string{"th_1", "9"}); err == nil {
		t.Fatal("diff of an unknown turn must fail")
	}
	env4, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runCheckpointDiff(ctx, env4, []string{"th_1", "soon"}); err == nil {
		t.Fatal("diff of a non-numeric turn must fail")
	}
}

func TestCheckpointRewind(t *testing.T) {
	ctx := context.Background()
	fake := fakeCheckpointWorkflows()

	// Conversation-only rewind (no --files).
	env, out, _ := newFakeWorkflowsEnv(t, fake)
	if err := runCheckpointRewind(ctx, env, []string{"th_1", "2"}); err != nil {
		t.Fatalf("rewind: %v", err)
	}
	if len(fake.rewinds) != 1 {
		t.Fatalf("rewinds = %+v", fake.rewinds)
	}
	p := fake.rewinds[0]
	if p["threadId"] != "th_1aaaaaaaaaaaaaaa" || p["toMessageId"] != "msg-2" || p["restoreFiles"] != false {
		t.Fatalf("rewind params = %+v", p)
	}
	if !strings.Contains(out.String(), "rewound to turn 2") {
		t.Fatalf("rewind output = %q", out.String())
	}

	// --files restores files; the receipt names the safety ref.
	env2, out2, _ := newFakeWorkflowsEnv(t, fake)
	if err := runCheckpointRewind(ctx, env2, []string{"th_1", "2", "--files"}); err != nil {
		t.Fatalf("rewind --files: %v", err)
	}
	p2 := fake.rewinds[len(fake.rewinds)-1]
	if p2["restoreFiles"] != true {
		t.Fatalf("rewind --files params = %+v", p2)
	}
	for _, want := range []string{"rewound to turn 2", "1 file restored", "refs/agenttunnel/safety/th_1/rw-1"} {
		if !strings.Contains(out2.String(), want) {
			t.Fatalf("rewind --files output missing %q: %q", want, out2.String())
		}
	}

	// Notices: conversation-only, singular/plural files, truncated.
	if got := rewindNoticeLine(rewindResult{Turn: 3}); !strings.Contains(got, "(conversation only)") {
		t.Fatalf("conversation notice = %q", got)
	}
	truncated := rewindNoticeLine(rewindResult{
		Turn: 1, SafetyRef: "refs/agenttunnel/safety/th_1/rw-9",
		Restored: &checkpoint.RestoreReport{Restored: []string{"a.go"}, Truncated: true},
	})
	if !strings.Contains(truncated, "files restored") {
		t.Fatalf("truncated notice = %q", truncated)
	}
	plural := rewindNoticeLine(rewindResult{
		Turn: 1, SafetyRef: "refs/agenttunnel/safety/th_1/rw-9",
		Restored: &checkpoint.RestoreReport{Restored: []string{"a.go", "b.go"}},
	})
	if !strings.Contains(plural, "2 files restored") {
		t.Fatalf("plural notice = %q", plural)
	}
}

func TestCheckpointGroupRegistered(t *testing.T) {
	var group *Command
	for i, cmd := range Commands() {
		if cmd.Name == "checkpoint" {
			group = &Commands()[i]
			break
		}
	}
	if group == nil {
		t.Fatal("checkpoint command not registered")
	}
	want := map[string]bool{"list": false, "diff": false, "rewind": false}
	for _, sub := range group.Subcommands {
		if _, ok := want[sub.Name]; !ok {
			t.Fatalf("unexpected subcommand %q", sub.Name)
		}
		want[sub.Name] = true
		if sub.Run == nil {
			t.Fatalf("subcommand %q has no Run", sub.Name)
		}
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("subcommand %q missing", name)
		}
	}
}
