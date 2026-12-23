package settings

import (
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestStoreDefaultsAndMutations(t *testing.T) {
	s := New("/tmp/repo")

	if s.Workdir() != "/tmp/repo" || s.AutoMode() {
		t.Fatalf("unexpected defaults: workdir=%q auto=%v", s.Workdir(), s.AutoMode())
	}
	if len(s.ApprovedModels()) != 0 {
		t.Fatal("approved models should start empty")
	}

	s.SetWorkdir("  /tmp/other  ")
	if s.Workdir() != "/tmp/other" {
		t.Fatalf("workdir = %q, want trimmed", s.Workdir())
	}

	s.SetAutoMode(true)
	if !s.AutoMode() {
		t.Fatal("auto mode should be on")
	}

	s.SetApprovedModels([]string{"gpt-5", " ", "sonnet"})
	approved := s.ApprovedModels()
	if len(approved) != 2 {
		t.Fatalf("approved = %v", approved)
	}
	if _, ok := approved["gpt-5"]; !ok {
		t.Fatal("gpt-5 missing")
	}
}

func TestStoreRoleOverride(t *testing.T) {
	s := New("")
	if _, ok := s.RoleConfig(contracts.RoleExecutor); ok {
		t.Fatal("no override should exist initially")
	}
	s.SetRoleConfig(contracts.RoleExecutor, RoleConfig{Harness: contracts.HarnessClaude, Model: "sonnet"})
	cfg, ok := s.RoleConfig(contracts.RoleExecutor)
	if !ok || cfg.Harness != contracts.HarnessClaude || cfg.Model != "sonnet" {
		t.Fatalf("role override = %+v ok=%v", cfg, ok)
	}
}

func TestAutopilotRuntimeIsLocalDockerOrPodman(t *testing.T) {
	s := New("")
	cfg := s.Autopilot()
	if cfg.Runtime != contracts.AutopilotRuntimeLocal {
		t.Fatalf("default runtime %q, want local", cfg.Runtime)
	}
	if cfg.ServeModel != contracts.DefaultAutopilotServeModel {
		t.Fatalf("default serve model %q, want %q", cfg.ServeModel, contracts.DefaultAutopilotServeModel)
	}
	s.SetAutopilot(contracts.AutopilotConfig{Serve: true, Runtime: contracts.AutopilotRuntimeDocker})
	if got := s.Autopilot().Runtime; got != contracts.AutopilotRuntimeDocker {
		t.Fatalf("runtime %q, want docker", got)
	}
	s.SetAutopilot(contracts.AutopilotConfig{Serve: true, Runtime: contracts.AutopilotRuntimePodman})
	if got := s.Autopilot().Runtime; got != contracts.AutopilotRuntimePodman {
		t.Fatalf("runtime %q, want podman", got)
	}
	s.SetAutopilot(contracts.AutopilotConfig{Serve: true, Runtime: "nerdctl"})
	if got := s.Autopilot().Runtime; got != contracts.AutopilotRuntimeLocal {
		t.Fatalf("unknown runtime kept as %q, want local", got)
	}
}

func TestAutopilotServeModelPicksDecisionModel(t *testing.T) {
	s := New("")
	s.SetAutopilot(contracts.AutopilotConfig{Serve: true, ServeModel: "LiquidAI/d1-omni-600M-GGUF:Q8_0"})
	cfg := s.Autopilot()
	if cfg.ServeModel != "LiquidAI/d1-omni-600M-GGUF:Q8_0" {
		t.Fatalf("serve model %q", cfg.ServeModel)
	}
	if cfg.DecisionModel != "LiquidAI/d1-omni-600M" {
		t.Fatalf("decision model %q, want the preset's model name", cfg.DecisionModel)
	}
}
