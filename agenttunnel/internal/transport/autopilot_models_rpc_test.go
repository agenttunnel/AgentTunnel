package transport

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func setAutopilotModels(t *testing.T, disp *Dispatcher, threadID string, models any) error {
	t.Helper()
	params, err := json.Marshal(map[string]any{"threadId": threadID, "models": models})
	if err != nil {
		t.Fatal(err)
	}
	_, err = disp.Handle(context.Background(), Request{Method: "thread.setAutopilotModels", Params: params})
	return err
}

func TestSetAutopilotModelsReplacesTheThreadsOwnList(t *testing.T) {
	eng, disp := newCommandFixture(t)

	models := []contracts.AutopilotModel{
		{Harness: contracts.HarnessOpenCode, Model: "glm", Note: "everyday work"},
		{Harness: contracts.HarnessClaude, Model: "opus", Disabled: true},
	}
	if err := setAutopilotModels(t, disp, "t1", models); err != nil {
		t.Fatalf("thread.setAutopilotModels: %v", err)
	}
	st, err := eng.State(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.AutopilotModels) != 2 || st.AutopilotModels[1].Disabled != true || st.AutopilotModels[0].Note != "everyday work" {
		t.Fatalf("autopilot models = %+v, want the two configured entries", st.AutopilotModels)
	}

	// An empty list clears the override: the thread inherits Settings again.
	if err := setAutopilotModels(t, disp, "t1", []contracts.AutopilotModel{}); err != nil {
		t.Fatalf("thread.setAutopilotModels (clear): %v", err)
	}
	if st, _ := eng.State(context.Background(), "t1"); st.AutopilotModels != nil {
		t.Fatalf("cleared models = %+v, want inherit", st.AutopilotModels)
	}
}

func TestSetAutopilotModelsRequiresModelsAndThread(t *testing.T) {
	_, disp := newCommandFixture(t)

	var missing any
	if err := setAutopilotModels(t, disp, "t1", missing); err == nil {
		t.Fatal("a missing models field should be rejected")
	}
	models := []contracts.AutopilotModel{{Harness: contracts.HarnessClaude, Model: "sonnet"}}
	if err := setAutopilotModels(t, disp, "nope", models); err == nil {
		t.Fatal("an unknown thread should be rejected")
	}
}
