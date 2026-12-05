package transport

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func setPlanRPC(t *testing.T, disp *Dispatcher, threadID string, runtimes ...contracts.LeadRuntime) error {
	t.Helper()
	_, err := disp.Handle(context.Background(), Request{
		Method: "thread.setPlan",
		Params: mustJSON(t, map[string]any{"threadId": threadID, "runtimes": runtimes}),
	})
	return err
}

// The plan panel round-trips through thread.get, and the wire key is present
// exactly while the thread is a plan thread.
func TestSetPlanRoundTripsThroughThreadGet(t *testing.T) {
	_, disp := newCommandFixture(t)

	err := setPlanRPC(t, disp, "t1",
		contracts.LeadRuntime{Harness: contracts.HarnessClaude, Model: "opus", Variant: "high"},
		contracts.LeadRuntime{Harness: contracts.HarnessCodex})
	if err != nil {
		t.Fatalf("setPlan: %v", err)
	}
	data := threadGetRPC(t, disp, "t1")
	var got struct {
		PlanRuntimes []contracts.LeadRuntime `json:"planRuntimes"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.PlanRuntimes) != 2 || got.PlanRuntimes[0].Model != "opus" || got.PlanRuntimes[1].Harness != contracts.HarnessCodex {
		t.Fatalf("planRuntimes = %+v", got.PlanRuntimes)
	}

	if err := setPlanRPC(t, disp, "t1"); err != nil {
		t.Fatalf("clear plan: %v", err)
	}
	if data := threadGetRPC(t, disp, "t1"); strings.Contains(string(data), `"planRuntimes"`) {
		t.Fatalf("cleared thread still carries planRuntimes: %s", data)
	}
}

func TestSetPlanRejectsAnUnknownHarness(t *testing.T) {
	_, disp := newCommandFixture(t)
	if err := setPlanRPC(t, disp, "t1", contracts.LeadRuntime{Harness: "not-a-harness"}); err == nil {
		t.Fatal("an unknown harness was accepted")
	}
}
