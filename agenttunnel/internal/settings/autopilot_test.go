package settings

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestSetAutopilotKeepsDisabledModelsWithTheirNotes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "settings.json"), "/tmp")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	off := contracts.AutopilotModel{
		Harness: contracts.HarnessClaude, Model: "opus",
		Note: "hard debugging", Disabled: true,
	}
	s.SetAutopilot(contracts.AutopilotConfig{
		Mode:   contracts.AutopilotOn,
		Models: []contracts.AutopilotModel{{Harness: contracts.HarnessClaude, Model: "sonnet"}, off},
	})
	got := s.Autopilot()
	if len(got.Models) != 2 || got.Models[1] != off {
		t.Fatalf("models = %+v, want the disabled opus kept as configured", got.Models)
	}
}

// Setups written before the toggle exist have no "disabled" key; they must
// load with every model still pickable.
func TestAutopilotModelsDefaultToEnabledOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	const file = `{"autopilot":{"mode":"shadow","models":[{"harness":"claude","model":"haiku","note":"fast"},{"harness":"opencode","model":"glm"}]}}`
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	s, err := Open(path, "/tmp")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, m := range s.Autopilot().Models {
		if m.Disabled {
			t.Fatalf("%s/%s loaded disabled", m.Harness, m.Model)
		}
	}
}
