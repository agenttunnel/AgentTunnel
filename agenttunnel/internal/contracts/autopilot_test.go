package contracts

import "testing"

// The catalog's sizes are what the settings card shows before a download, and
// llama-server fetches each repo's projector alongside the weights.
func TestAutopilotDecisionModelSizesIncludeProjector(t *testing.T) {
	want := map[string]string{
		DefaultAutopilotServeModel:        "1.3 GB",
		"LiquidAI/d1-2B-GGUF:Q8_0":        "2.05 GB",
		"LiquidAI/d1-Omni-2B-GGUF:Q8_0":   "2.17 GB",
		"LiquidAI/d1-omni-600M-GGUF:Q8_0": "670 MB",
	}
	if len(AutopilotDecisionModels) != len(want) {
		t.Fatalf("catalog has %d models, want %d", len(AutopilotDecisionModels), len(want))
	}
	for _, m := range AutopilotDecisionModels {
		if got := want[m.Spec]; got == "" || m.Size != got {
			t.Errorf("%s size = %q, want %q", m.Spec, m.Size, got)
		}
	}
}
