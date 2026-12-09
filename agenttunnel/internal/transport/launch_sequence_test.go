package transport

import (
	"context"
	"testing"
)

// The launcher's start view pins a thread's whole config before its first turn
// with a list of independent RPCs (desktop/frontend/src/lib/launch.ts). These
// tests send that same sequence to the real decider: an order the panel can
// produce but the daemon rejects would leave a half-configured thread behind.

// launchCall is one RPC of a launch, in the order the panel sends it.
type launchCall struct {
	method string
	params map[string]any
}

// callLaunchSequence sends the calls a launch would, in order, and fails on the
// first rejection.
func callLaunchSequence(t *testing.T, disp *Dispatcher, calls []launchCall) {
	t.Helper()
	for _, call := range calls {
		if _, err := disp.Handle(context.Background(), Request{Method: call.method, Params: mustJSON(t, call.params)}); err != nil {
			t.Fatalf("%s %v: %v", call.method, call.params, err)
		}
	}
}

// A two-lead team widens the team before it addresses the second lead: a fresh
// thread has one slot, and the decider rejects an index past it.
func TestLaunchPinsATwoLeadTeam(t *testing.T) {
	_, disp := newCommandFixture(t)
	callLaunchSequence(t, disp, []launchCall{
		{"thread.setLeads", map[string]any{"threadId": "t1", "count": 2}},
		{"thread.setLeadRuntime", map[string]any{
			"threadId": "t1", "index": 1, "harness": "claude", "model": "opus", "variant": "high",
		}},
	})
	var got struct {
		Leads        int `json:"leads"`
		LeadRuntimes []struct {
			Harness string `json:"harness"`
			Model   string `json:"model"`
			Variant string `json:"variant"`
		} `json:"leadRuntimes"`
	}
	data := threadGetRPC(t, disp, "t1")
	if err := decode(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Leads != 2 {
		t.Fatalf("leads = %d, want 2", got.Leads)
	}
	if len(got.LeadRuntimes) < 2 || got.LeadRuntimes[1].Harness != "claude" || got.LeadRuntimes[1].Model != "opus" {
		t.Fatalf("leadRuntimes = %+v", got.LeadRuntimes)
	}
}

// A review is solo plus the interview, in that order: an interview needs solo
// mode on, and review.open needs the interview on.
func TestLaunchPinsAReview(t *testing.T) {
	_, disp := newCommandFixture(t)
	callLaunchSequence(t, disp, []launchCall{
		{"thread.setSolo", map[string]any{"threadId": "t1", "harness": "claude", "model": "opus"}},
		{"thread.setInterview", map[string]any{"threadId": "t1", "enabled": true}},
	})
	var got struct {
		SoloRuntime map[string]any `json:"soloRuntime"`
		Interview   bool           `json:"interview"`
	}
	if err := decode(threadGetRPC(t, disp, "t1"), &got); err != nil {
		t.Fatal(err)
	}
	if got.SoloRuntime["harness"] != "claude" || !got.Interview {
		t.Fatalf("soloRuntime = %+v interview = %v", got.SoloRuntime, got.Interview)
	}
}

// A plan launch sends the whole panel in one call and pins nothing else, so a
// solo runtime left over from an earlier launch cannot survive it.
func TestLaunchPinsAPlanPanelOnly(t *testing.T) {
	_, disp := newCommandFixture(t)
	callLaunchSequence(t, disp, []launchCall{
		{"thread.setPlan", map[string]any{"threadId": "t1", "runtimes": []map[string]string{
			{"harness": "claude", "model": "opus", "variant": "high"},
			{"harness": "codex"},
		}}},
	})
	var got struct {
		PlanRuntimes []struct {
			Harness string `json:"harness"`
			Model   string `json:"model"`
		} `json:"planRuntimes"`
		SoloRuntime map[string]any `json:"soloRuntime"`
	}
	if err := decode(threadGetRPC(t, disp, "t1"), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.PlanRuntimes) != 2 || got.PlanRuntimes[0].Model != "opus" {
		t.Fatalf("planRuntimes = %+v", got.PlanRuntimes)
	}
	if got.SoloRuntime != nil {
		t.Fatalf("plan launch left a solo runtime: %+v", got.SoloRuntime)
	}
}
