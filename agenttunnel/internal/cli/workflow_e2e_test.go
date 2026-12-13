package cli

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/discovery"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
	"github.com/agenttunnel/agenttunnel-go/pkg/daemon"
)

// TestWorkflowRunEndToEnd runs `agenttunnel workflow run` against a real daemon
// with a saved one-stage workflow and a scripted harness: the run command's
// wire shapes, project resolution and follow loop against the same path
// production takes. The project directory is a plain temp dir, so the stage
// turn runs in place with no worktree.
func TestWorkflowRunEndToEnd(t *testing.T) {
	driver := providers.NewGenericDriver(contracts.HarnessOpenCode, "sh", func(providers.SessionSpec) (providers.CommandSpec, error) {
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c",
			`printf '{"type":"text","text":"implement finished"}\n'` + "\n" +
				`printf '{"usage":{"input_tokens":5,"output_tokens":2}}\n'`}, PromptVia: "stdin"}, nil
	}, providers.JSONLineTranslator{})

	stateDir := t.TempDir()
	d, err := daemon.New(context.Background(), daemon.Options{
		StateDir: stateDir,
		Token:    "secret",
		Workdir:  t.TempDir(),
		Registry: providers.NewRegistry(driver),
		Config:   orchestrator.Config{MaxPasses: 1, MaxConcurrency: 2},
	})
	if err != nil {
		t.Fatalf("daemon: %v", err)
	}
	t.Cleanup(d.Close)
	// workflow.run is gated behind the experimental setting; the desktop
	// turns it on in Settings, the test does it on the store itself.
	d.Settings.SetWorkflows(true)

	srv := httptest.NewServer(d.Server.Handler())
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	if err := discovery.Write(stateDir, discovery.Info{
		WSURL: wsURL, HTTPURL: srv.URL, Token: "secret", Version: "test",
		StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("discovery: %v", err)
	}

	// Save the workflow through the daemon's own RPC surface, the way the
	// desktop's builder does.
	def := workflow.Workflow{
		Name: "Solo build",
		Nodes: []workflow.Node{
			{ID: "prompt", Key: "prompt", Kind: workflow.KindPrompt, Label: "Task", Prompt: "{{task}}"},
			{ID: "build", Key: "build", Kind: workflow.KindImplement, Label: "Build",
				Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessOpenCode, Model: "scripted"}}},
		},
		Edges: []workflow.Edge{{From: "prompt", To: "build"}},
	}
	saveEnv := &Env{Out: io.Discard, Err: io.Discard, HomeDir: stateDir}
	saveConn, err := connectReadOnly(context.Background(), saveEnv)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer saveConn.Close()
	var stored workflow.Workflow
	if err := saveConn.Call(context.Background(), "workflow.save", def, &stored); err != nil {
		t.Fatalf("workflow.save: %v", err)
	}
	if stored.ID == "" {
		t.Fatal("workflow.save returned no id")
	}

	// The CLI run: follow the run until it finishes. The timeout is the
	// test's only clock; the command itself is event-driven.
	projectDir := t.TempDir()
	var out, errOut strings.Builder
	runEnv := &Env{Out: &out, Err: &errOut, HomeDir: stateDir}
	done := make(chan error, 1)
	go func() {
		done <- runWorkflowRun(context.Background(), runEnv, []string{
			"Solo build", "--task", "e2e: build the thing", "--project", projectDir,
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("workflow run: %v\nstderr:\n%s", err, errOut.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("workflow run never returned\noutput:\n%s", out.String())
	}
	for _, want := range []string{
		`"Solo build"`, "task: e2e: build the thing", "Build: running", "Build: done",
		"implement finished", "run run-", " done",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}

	// The run command's exit is corroborated by the runs table: the run
	// records done, not merely stopped following.
	var runsOut strings.Builder
	runsEnv := &Env{Out: &runsOut, Err: &runsOut, HomeDir: stateDir}
	if err := runWorkflowRuns(context.Background(), runsEnv, []string{"Solo build"}); err != nil {
		t.Fatalf("workflow runs: %v", err)
	}
	if !strings.Contains(runsOut.String(), "done") || strings.Contains(runsOut.String(), "running") {
		t.Fatalf("runs table:\n%s", runsOut.String())
	}
}
