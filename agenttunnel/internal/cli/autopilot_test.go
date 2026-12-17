package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func fakeAutopilotSettings() *tuiSettingsWire {
	return &tuiSettingsWire{
		Autopilot: tuiAutopilotWire{
			Mode: "off", Serve: false, Endpoint: "http://127.0.0.1:8080",
			DecisionModel: "LiquidAI/d1-2B",
			Rules:         "- Typos go to haiku\n- Use opus for architecture",
			Models: []tuiAutopilotPick{
				{Harness: "claude", Model: "haiku", Note: "small and fast"},
				{Harness: "claude", Model: "opus", Note: "largest"},
			},
		},
		AutopilotServe: tuiAutopilotServe{State: "stopped"},
	}
}

func TestAutopilotStatus(t *testing.T) {
	ctx := context.Background()
	fake := &fakeWorkflows{settings: fakeAutopilotSettings()}
	env, out, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotStatus(ctx, env, nil); err != nil {
		t.Fatalf("status: %v", err)
	}
	got := out.String()
	for _, want := range []string{"mode             off", "serve            off", "127.0.0.1:8080", "LiquidAI/d1-2B", "2 lines", "claude/haiku", "small and fast"} {
		if !strings.Contains(got, want) {
			t.Fatalf("status missing %q:\n%s", want, got)
		}
	}

	// --json carries the config plus the serve state.
	envJSON, outJSON, _ := newFakeWorkflowsEnv(t, fake)
	envJSON.JSON = true
	if err := runAutopilotStatus(ctx, envJSON, nil); err != nil {
		t.Fatalf("status --json: %v", err)
	}
	var view autopilotView
	if err := json.Unmarshal(outJSON.Bytes(), &view); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if view.Mode != "off" || len(view.Models) != 2 || view.Models[1].Model != "opus" {
		t.Fatalf("view = %+v", view)
	}
}

func TestAutopilotSet(t *testing.T) {
	ctx := context.Background()
	fake := &fakeWorkflows{settings: fakeAutopilotSettings()}

	// mode + serve change only those fields; the rest survives the write.
	env, out, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotSet(ctx, env, []string{"--mode", "shadow", "--serve"}); err != nil {
		t.Fatalf("set: %v", err)
	}
	if fake.settings.Autopilot.Mode != "shadow" || !fake.settings.Autopilot.Serve {
		t.Fatalf("saved mode/serve = %q/%v", fake.settings.Autopilot.Mode, fake.settings.Autopilot.Serve)
	}
	if fake.settings.Autopilot.Endpoint != "http://127.0.0.1:8080" || len(fake.settings.Autopilot.Models) != 2 {
		t.Fatalf("untouched fields were lost: %+v", fake.settings.Autopilot)
	}
	if !strings.Contains(out.String(), "mode             shadow") || !strings.Contains(out.String(), "on (stopped)") {
		t.Fatalf("set output:\n%s", out.String())
	}
	if len(fake.settingsSaved) != 1 {
		t.Fatalf("settings.set calls = %d", len(fake.settingsSaved))
	}

	// --no-serve turns serving back off.
	env2, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotSet(ctx, env2, []string{"--no-serve"}); err != nil {
		t.Fatalf("set --no-serve: %v", err)
	}
	if fake.settings.Autopilot.Serve {
		t.Fatal("--no-serve did not turn serving off")
	}

	// endpoint and decision model.
	env3, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotSet(ctx, env3, []string{"--endpoint", "http://127.0.0.1:9999", "--decision-model", "other/model"}); err != nil {
		t.Fatalf("set endpoint: %v", err)
	}
	if fake.settings.Autopilot.Endpoint != "http://127.0.0.1:9999" || fake.settings.Autopilot.DecisionModel != "other/model" {
		t.Fatalf("saved = %+v", fake.settings.Autopilot)
	}

	// rules from a file.
	rulesPath := filepath.Join(t.TempDir(), "rules.txt")
	if err := os.WriteFile(rulesPath, []byte("- always plan first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env4, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotSet(ctx, env4, []string{"--rules-file", rulesPath}); err != nil {
		t.Fatalf("set --rules-file: %v", err)
	}
	if !strings.Contains(fake.settings.Autopilot.Rules, "always plan first") {
		t.Fatalf("rules = %q", fake.settings.Autopilot.Rules)
	}

	// bad invocations are refused before any write.
	saves := len(fake.settingsSaved)
	for _, args := range [][]string{
		{},
		{"--mode", "bogus"},
		{"--mode"},
		{"--bogus"},
		{"--rules", "x", "--rules-file", rulesPath},
	} {
		envBad, _, _ := newFakeWorkflowsEnv(t, fake)
		if err := runAutopilotSet(ctx, envBad, args); err == nil {
			t.Fatalf("set %v must fail", args)
		}
	}
	if len(fake.settingsSaved) != saves {
		t.Fatal("a refused set reached settings.set")
	}
}

func TestAutopilotModelsAddRemove(t *testing.T) {
	ctx := context.Background()
	fake := &fakeWorkflows{settings: fakeAutopilotSettings()}

	// list.
	env, out, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotModels(ctx, env, nil); err != nil {
		t.Fatalf("models: %v", err)
	}
	for _, want := range []string{"HARNESS", "claude", "haiku", "small and fast"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("models missing %q:\n%s", want, out.String())
		}
	}

	// add with a note.
	env2, out2, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotModel(ctx, env2, []string{"add", "codex", "gpt-5", "--note", "the builder"}); err != nil {
		t.Fatalf("model add: %v", err)
	}
	models := fake.settings.Autopilot.Models
	last := models[len(models)-1]
	if last.Harness != "codex" || last.Model != "gpt-5" || last.Note != "the builder" {
		t.Fatalf("added pick = %+v", last)
	}
	if !strings.Contains(out2.String(), "added autopilot pick codex/gpt-5") {
		t.Fatalf("add output = %q", out2.String())
	}

	// add with just a harness (its default model).
	env3, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotModel(ctx, env3, []string{"add", "opencode"}); err != nil {
		t.Fatalf("model add harness-only: %v", err)
	}
	models = fake.settings.Autopilot.Models
	if models[len(models)-1].Harness != "opencode" || models[len(models)-1].Model != "" {
		t.Fatalf("harness-only pick = %+v", models[len(models)-1])
	}

	// rm by harness+model.
	env4, out4, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotModel(ctx, env4, []string{"rm", "codex", "gpt-5"}); err != nil {
		t.Fatalf("model rm: %v", err)
	}
	for _, p := range fake.settings.Autopilot.Models {
		if p.Harness == "codex" {
			t.Fatalf("pick not removed: %+v", fake.settings.Autopilot.Models)
		}
	}
	if !strings.Contains(out4.String(), "removed autopilot pick codex gpt-5") {
		t.Fatalf("rm output = %q", out4.String())
	}

	// rm of an absent pick fails without writing; an unknown harness is a
	// usage error before connecting.
	saves := len(fake.settingsSaved)
	env5, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotModel(ctx, env5, []string{"rm", "codex", "gpt-5"}); err == nil {
		t.Fatal("rm of an absent pick must fail")
	}
	env6, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runAutopilotModel(ctx, env6, []string{"add", "nosuchharness"}); err == nil {
		t.Fatal("add of an unknown harness must fail")
	}
	if len(fake.settingsSaved) != saves {
		t.Fatal("a refused model edit reached settings.set")
	}
}

func TestAutopilotGroupRegistered(t *testing.T) {
	var group *Command
	for i, cmd := range Commands() {
		if cmd.Name == "autopilot" {
			group = &Commands()[i]
			break
		}
	}
	if group == nil {
		t.Fatal("autopilot command not registered")
	}
	want := map[string]bool{"status": false, "set": false, "models": false, "model": false}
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
	_ = contracts.AutopilotOff
}
