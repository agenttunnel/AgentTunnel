package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/toolcli"
)

func TestInheritedContextRPC(t *testing.T) {
	d := newTestDaemon(t)
	c, _ := dialWS(t, d)

	// Seed a rule and edit the guide over RPC.
	call(t, c, "1", "context.inherited.rule.save", map[string]any{
		"name": "testing style", "body": "Always prefer table-driven tests.",
	})
	call(t, c, "2", "context.inherited.save", map[string]any{
		"guide": "# Inherited context\n\nReply tersely.",
	})

	var view struct {
		Guide        string `json:"guide"`
		Log          string `json:"log"`
		Improvements string `json:"improvements"`
		Rules        []struct {
			Name string `json:"name"`
			Body string `json:"body"`
		} `json:"rules"`
		Rendered string `json:"rendered"`
	}
	json.Unmarshal(call(t, c, "3", "context.inherited.get", nil), &view)

	if !strings.Contains(view.Guide, "Reply tersely.") {
		t.Fatalf("guide = %q", view.Guide)
	}
	if !strings.Contains(view.Improvements, "Suggested improvements to the AgentTunnel harness") {
		t.Fatalf("improvements seed = %q", view.Improvements)
	}
	if len(view.Rules) != 1 || view.Rules[0].Name != "testing-style" {
		t.Fatalf("rules = %+v", view.Rules)
	}
	if !strings.Contains(view.Rules[0].Body, "table-driven") {
		t.Fatalf("rule body = %q", view.Rules[0].Body)
	}
	// The rendered form is what gets injected into agent prompts.
	if !strings.Contains(view.Rendered, "table-driven") || !strings.Contains(view.Rendered, "Reply tersely.") {
		t.Fatalf("rendered = %q", view.Rendered)
	}

	// Deleting is the way back out.
	call(t, c, "4", "context.inherited.rule.delete", map[string]any{"name": "testing-style"})
	json.Unmarshal(call(t, c, "5", "context.inherited.get", nil), &view)
	if len(view.Rules) != 0 {
		t.Fatalf("rule survived delete: %+v", view.Rules)
	}

	// The improvements ledger is editable over the same save call.
	call(t, c, "6", "context.inherited.save", map[string]any{
		"improvements": "# Suggested improvements to the AgentTunnel harness\n\n- read PR diffs from the lead\n",
	})
	json.Unmarshal(call(t, c, "7", "context.inherited.get", nil), &view)
	if !strings.Contains(view.Improvements, "read PR diffs from the lead") {
		t.Fatalf("improvements = %q", view.Improvements)
	}
	// Saving the guide and log leaves the ledger alone.
	call(t, c, "8", "context.inherited.save", map[string]any{"log": "# Learnings log\n"})
	json.Unmarshal(call(t, c, "9", "context.inherited.get", nil), &view)
	if !strings.Contains(view.Improvements, "read PR diffs from the lead") {
		t.Fatalf("a log-only save dropped the improvements: %q", view.Improvements)
	}
}

// `tool improve` appends to the ledger at once over the authenticated HTTP
// surface — no orchestrator pass is needed, so a solo agent's suggestion lands.
func TestToolImproveAppendsToTheLedger(t *testing.T) {
	d := newTestDaemon(t)
	srv := httptest.NewServer(d.Server.Handler())
	defer srv.Close()

	t.Setenv("AT_DAEMON_URL", srv.URL)
	t.Setenv("AT_TOKEN", "secret")
	t.Setenv("AT_THREAD_ID", "t1")
	t.Setenv("AT_AGENT_ID", "agent-solo")

	if code := toolcli.Run([]string{"improve", "--text", "a lead cannot see the diff it is asked to review"}); code != 0 {
		t.Fatalf("tool improve exited %d", code)
	}
	ledger, err := d.Runner.Inherited().Improvements()
	if err != nil {
		t.Fatalf("improvements: %v", err)
	}
	if !strings.Contains(ledger, "a lead cannot see the diff it is asked to review") {
		t.Fatalf("ledger missing the suggestion:\n%s", ledger)
	}
	// It is not a queued pass action: nothing waits in the inbox.
	if calls := d.Runner.DrainTools("t1"); len(calls) != 0 {
		t.Fatalf("improve should apply at once, not queue: %+v", calls)
	}
}

func TestToolImproveRequiresText(t *testing.T) {
	d := newTestDaemon(t)
	srv := httptest.NewServer(d.Server.Handler())
	defer srv.Close()

	t.Setenv("AT_DAEMON_URL", srv.URL)
	t.Setenv("AT_TOKEN", "secret")
	t.Setenv("AT_THREAD_ID", "t1")

	if code := toolcli.Run([]string{"improve", "--text", "  "}); code == 0 {
		t.Fatal("an empty suggestion should be refused")
	}
}
