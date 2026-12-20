package domain

import (
	"reflect"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestDecideAutopilotModelsTrimsDedupesAndKeepsDisabled(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	models := []contracts.AutopilotModel{
		{Harness: contracts.HarnessClaude, Model: " sonnet ", Note: " fast "},
		{Harness: contracts.HarnessClaude, Model: "sonnet"},
		{Harness: "nonsense", Model: "dropped"},
		{Harness: contracts.HarnessOpenCode, Model: "glm", Note: "kept", Disabled: true},
	}
	events, err := Decide(contracts.Command{
		Type: contracts.CmdAutopilotModelsSet, ThreadID: "t1", AutopilotModels: &models,
	}, s)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := events[0].(contracts.AutopilotModelsSet)
	if !ok {
		t.Fatalf("event = %T", events[0])
	}
	want := []contracts.AutopilotModel{
		{Harness: contracts.HarnessClaude, Model: "sonnet", Note: "fast"},
		{Harness: contracts.HarnessOpenCode, Model: "glm", Note: "kept", Disabled: true},
	}
	if !reflect.DeepEqual(got.Models, want) {
		t.Fatalf("models = %+v, want %+v", got.Models, want)
	}
}

func TestDecideAutopilotModelsRequiresPayloadAndThread(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	if _, err := Decide(contracts.Command{
		Type: contracts.CmdAutopilotModelsSet, ThreadID: "t1",
	}, s); err == nil {
		t.Fatal("a missing payload should be rejected")
	}

	models := []contracts.AutopilotModel{{Harness: contracts.HarnessClaude, Model: "sonnet"}}
	missing := NewThreadState("t2")
	if _, err := Decide(contracts.Command{
		Type: contracts.CmdAutopilotModelsSet, ThreadID: "t2", AutopilotModels: &models,
	}, missing); err != ErrThreadNotFound {
		t.Fatalf("err = %v, want ErrThreadNotFound", err)
	}
}

func TestProjectAutopilotModelsSetAndClear(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	models := []contracts.AutopilotModel{{Harness: contracts.HarnessClaude, Model: "sonnet"}}
	if err := Project(s, contracts.Event{Payload: contracts.AutopilotModelsSet{Models: models}}); err != nil {
		t.Fatal(err)
	}
	if len(s.AutopilotModels) != 1 || s.AutopilotModels[0].Model != "sonnet" {
		t.Fatalf("models = %+v, want one sonnet", s.AutopilotModels)
	}
	// The projector copies the list, so mutating the event payload later does
	// not change the projected state.
	models[0].Model = "changed"
	if s.AutopilotModels[0].Model != "sonnet" {
		t.Fatalf("projected list aliases the event: %+v", s.AutopilotModels)
	}

	if err := Project(s, contracts.Event{Payload: contracts.AutopilotModelsSet{}}); err != nil {
		t.Fatal(err)
	}
	if s.AutopilotModels != nil {
		t.Fatalf("clearing should inherit again: %+v", s.AutopilotModels)
	}
}
