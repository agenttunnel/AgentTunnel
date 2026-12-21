package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// Over the wire: Autopilot is off until a client turns it on, a bad setup is
// refused, and a turn then records its pick and opens a review of a change to a
// sensitive path, which the rule asks for when the server has no answer.
func TestAutopilotOverRPC(t *testing.T) {
	decisions := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{
			"flow":       map[string]any{"choice": "solo", "confidence": 0.9},
			"model":      map[string]any{"choice": "opencode/small", "confidence": 0.9},
			"subthreads": map[string]any{"choice": "keep", "confidence": 0.9},
		}})
	}))
	defer decisions.Close()

	driver := providers.NewGenericDriver(contracts.HarnessOpenCode, "sh", func(providers.SessionSpec) (providers.CommandSpec, error) {
		script := `echo x > auth.go; printf '{"type":"text","text":"done"}\n'`
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
	}, providers.JSONLineTranslator{})
	d, err := New(context.Background(), Options{
		StateDir: t.TempDir(), Token: "secret", Registry: providers.NewRegistry(driver),
		Config: orchestrator.Config{MaxPasses: 1, MaxConcurrency: 2},
	})
	if err != nil {
		t.Fatalf("daemon: %v", err)
	}
	t.Cleanup(d.Close)
	c, _ := dialWS(t, d)

	var view struct {
		Autopilot               contracts.AutopilotConfig          `json:"autopilot"`
		AutopilotDecisionModels []contracts.AutopilotDecisionModel `json:"autopilotDecisionModels"`
	}
	json.Unmarshal(call(t, c, "g", "settings.get", nil), &view)
	if view.Autopilot.Mode != contracts.AutopilotOff || len(view.Autopilot.Models) == 0 {
		t.Fatalf("default autopilot = %+v", view.Autopilot)
	}
	if view.Autopilot.Runtime != contracts.AutopilotRuntimeLocal || view.Autopilot.ServeModel != contracts.DefaultAutopilotServeModel {
		t.Fatalf("default autopilot serving = %+v", view.Autopilot)
	}
	if len(view.AutopilotDecisionModels) < 4 {
		t.Fatalf("decision models = %+v, want the catalog", view.AutopilotDecisionModels)
	}
	setup := contracts.AutopilotConfig{
		Mode: contracts.AutopilotOn, Endpoint: "not a url",
		Rules:  "- small models for small work",
		Models: []contracts.AutopilotModel{{Harness: contracts.HarnessOpenCode, Model: "small"}, {Harness: contracts.HarnessOpenCode, Model: "big"}},
	}
	if resp := callRaw(t, c, "bad", "settings.set", map[string]any{"autopilot": setup}); resp.Error == nil {
		t.Fatal("a bad server URL was accepted")
	}
	setup.Endpoint = decisions.URL
	badRuntime := setup
	badRuntime.Runtime = "nerdctl"
	if resp := callRaw(t, c, "bad-runtime", "settings.set", map[string]any{"autopilot": badRuntime}); resp.Error == nil {
		t.Fatal("an unknown autopilot runtime was accepted")
	}
	setup.Runtime = contracts.AutopilotRuntimePodman
	json.Unmarshal(call(t, c, "s", "settings.set", map[string]any{"autopilot": setup}), &view)
	if view.Autopilot.Mode != contracts.AutopilotOn || view.Autopilot.Rules != setup.Rules || view.Autopilot.Runtime != contracts.AutopilotRuntimePodman {
		t.Fatalf("saved autopilot = %+v", view.Autopilot)
	}

	_, id := setupGitThread(t, c, newWorktreeRepo(t))
	events, cancel := d.Engine.Subscribe(id)
	defer cancel()
	call(t, c, "t", "thread.turn.start", map[string]any{"threadId": id, "text": "add login"})

	// The review is decided once the turn is over, after its reply.
	var st *domain.ThreadState
	var notes []string
	for st == nil || len(notes) < 2 {
		if st != nil {
			select {
			case <-events:
			case <-time.After(10 * time.Second):
				t.Fatalf("no review note; notes = %q", notes)
			}
		}
		if st, err = d.Engine.State(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		notes = nil
		for _, m := range st.Messages {
			if m.Author == contracts.AuthorAutopilot {
				notes = append(notes, m.Text)
			}
		}
	}
	if st.SoloRuntime == nil || st.SoloRuntime.Model != "small" {
		t.Fatalf("solo runtime = %+v (%q)", st.SoloRuntime, notes)
	}
	if len(notes) != 2 || !strings.Contains(notes[1], "started a review") || !strings.Contains(notes[1], "auth.go") {
		t.Fatalf("notes = %q", notes)
	}
}
