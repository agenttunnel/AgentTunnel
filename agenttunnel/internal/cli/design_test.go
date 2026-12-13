package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"strings"
	"testing"
)

// `agenttunnel design set` / `plan set` drive the same runtime RPCs the TUI's
// /design and /plan drive; `design save` / `plan save` write an edited text
// through the daemon's save RPCs, which still own the mid-turn refusal.

func designServer() *scriptedServer {
	s := knobServer()
	s.results["thread.setDesign"] = map[string]any{"ok": true}
	s.results["thread.setPlan"] = map[string]any{"ok": true}
	s.results["design.save"] = map[string]any{"ok": true}
	s.results["plan.save"] = map[string]any{"ok": true}
	return s
}

func TestDesignCommandSetsClearsAndPrints(t *testing.T) {
	s := designServer()
	c := dialScripted(t, s)

	env, out := newUsageTestEnv()
	if err := renderDesignSet(context.Background(), env, c, "th_abc", leadRuntime("claude", "opus"), false); err != nil {
		t.Fatalf("renderDesignSet: %v", err)
	}
	var params struct {
		ThreadID string `json:"threadId"`
		Harness  string `json:"harness"`
		Model    string `json:"model"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.setDesign").params, &params); err != nil {
		t.Fatal(err)
	}
	if params.ThreadID != "th_abc123" || params.Harness != "claude" || params.Model != "opus" {
		t.Fatalf("thread.setDesign params = %+v", params)
	}
	if !strings.Contains(out.String(), "design mode on: claude/opus") {
		t.Fatalf("set output = %q", out.String())
	}

	env, out = newUsageTestEnv()
	if err := renderDesignSet(context.Background(), env, c, "th_abc", leadRuntime("", ""), true); err != nil {
		t.Fatalf("renderDesignSet(off): %v", err)
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.setDesign").params, &params); err != nil {
		t.Fatal(err)
	}
	if params.Harness != "" {
		t.Fatalf("off params = %+v, want an empty harness", params)
	}
	if !strings.Contains(out.String(), "design mode off") {
		t.Fatalf("off output = %q", out.String())
	}
}

// leadRuntime is a one-word runtime for the leaf tests.
func leadRuntime(harness, model string) contracts.LeadRuntime {
	return contracts.LeadRuntime{Harness: contracts.Harness(harness), Model: model}
}

func TestDesignSetBarePrintsTheCurrentDesigner(t *testing.T) {
	s := designServer()
	s.results["thread.get"] = map[string]any{
		"designRuntime": map[string]any{"harness": "claude", "model": "opus"},
	}
	c := dialScripted(t, s)
	env, out := newUsageTestEnv()
	if err := renderDesignSet(context.Background(), env, c, "th_abc", leadRuntime("", ""), false); err != nil {
		t.Fatalf("renderDesignSet(bare): %v", err)
	}
	if !strings.Contains(out.String(), "designs on claude/opus") || !strings.Contains(out.String(), "th_abc123") {
		t.Fatalf("bare output = %q", out.String())
	}
}

func TestPlanSetAndSaveWire(t *testing.T) {
	s := designServer()
	c := dialScripted(t, s)

	env, out := newUsageTestEnv()
	if err := renderPlanSet(context.Background(), env, c, "th_abc", leadRuntime("claude", "opus"), false); err != nil {
		t.Fatalf("renderPlanSet: %v", err)
	}
	var plan struct {
		ThreadID string              `json:"threadId"`
		Runtimes []map[string]string `json:"runtimes"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.setPlan").params, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.ThreadID != "th_abc123" || len(plan.Runtimes) != 1 || plan.Runtimes[0]["harness"] != "claude" {
		t.Fatalf("thread.setPlan params = %+v", plan)
	}

	env, out = newUsageTestEnv()
	if err := renderPlanSave(context.Background(), env, c, "th_abc", "the edited plan"); err != nil {
		t.Fatalf("renderPlanSave: %v", err)
	}
	var saved struct {
		ThreadID string `json:"threadId"`
		Plan     string `json:"plan"`
	}
	if err := json.Unmarshal(s.waitCall(t, "plan.save").params, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ThreadID != "th_abc123" || saved.Plan != "the edited plan" {
		t.Fatalf("plan.save params = %+v", saved)
	}
	if !strings.Contains(out.String(), "saved the plan") {
		t.Fatalf("save output = %q", out.String())
	}
}

// plan save reads its text from the named file, or all of stdin.
func TestPlanSaveReadsAFile(t *testing.T) {
	s := designServer()
	s.results["project.list"] = []map[string]any{} // the Connect ping
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	file := filepath.Join(dir, "plan.md")
	if err := os.WriteFile(file, []byte("```mermaid\nflowchart LR\nA-->B\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env, _ := newUsageTestEnv()
	env.DaemonURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	if err := runPlanSave(context.Background(), env, []string{"th_abc", file}); err != nil {
		t.Fatalf("runPlanSave: %v", err)
	}
	var saved struct {
		ThreadID string `json:"threadId"`
		Plan     string `json:"plan"`
	}
	if err := json.Unmarshal(s.waitCall(t, "plan.save").params, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ThreadID != "th_abc123" || !strings.Contains(saved.Plan, "A-->B") {
		t.Fatalf("plan.save from file = %+v", saved)
	}
}
