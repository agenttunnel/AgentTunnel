package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// newTestDaemonIn assembles a daemon over a given state directory, the same
// wiring newTestDaemonWith uses, so a second daemon can reopen the first's
// state the way a restart does.
func newTestDaemonIn(t *testing.T, dir string) *Daemon {
	t.Helper()
	driver := providers.NewGenericDriver(contracts.HarnessOpenCode, "sh", func(providers.SessionSpec) (providers.CommandSpec, error) {
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", e2eScript}, PromptVia: "stdin"}, nil
	}, providers.JSONLineTranslator{})
	opts := Options{}
	opts.StateDir = dir
	opts.Token = "secret"
	opts.Registry = providers.NewRegistry(driver)
	opts.Config = orchestrator.Config{MaxPasses: 2, MaxConcurrency: 2}
	d, err := New(context.Background(), opts)
	if err != nil {
		t.Fatalf("daemon: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}

// Schedules are created, listed and taken down over the socket; the entries
// live in the daemon's state, so a restarted daemon still sees them.
func TestWorkflowSchedulesOverSocket(t *testing.T) {
	dir := t.TempDir()
	d := newTestDaemonIn(t, dir)
	conn, _ := dialWS(t, d)
	in := &wsInbox{t: t, c: conn}

	// Scheduling is gated like running.
	refused := in.call("1", "workflow.schedule", map[string]any{
		"workflowId": "wf-none", "cron": "* * * * *", "task": "x", "general": true,
	})
	if refused.Error == nil || !strings.Contains(refused.Error.Message, "experimental") {
		t.Fatalf("schedule with the setting off = %+v, want the experimental refusal", refused.Error)
	}
	// Listing stays open.
	var empty []map[string]any
	json.Unmarshal(in.call("2", "workflow.schedules", map[string]any{}).Result, &empty)
	if len(empty) != 0 {
		t.Fatalf("schedules on a fresh daemon = %v, want none", empty)
	}

	in.call("3", "settings.set", map[string]any{"workflows": true})
	saved := in.call("4", "workflow.save", onlyDesignWorkflow())
	var wf struct {
		ID string `json:"id"`
	}
	json.Unmarshal(saved.Result, &wf)

	created := in.call("5", "workflow.schedule", map[string]any{
		"workflowId": wf.ID, "cron": "0 9 * * 1",
		"task": "summarize the week", "general": true,
	})
	if created.Error != nil {
		t.Fatalf("schedule: %v", created.Error.Message)
	}
	var sc struct {
		ID      string `json:"id"`
		NextAt  string `json:"nextAt"`
		General bool   `json:"general"`
	}
	json.Unmarshal(created.Result, &sc)
	if sc.ID == "" || sc.NextAt == "" || !sc.General {
		t.Fatalf("created schedule = %+v, want an id, a fire time and the general flag", sc)
	}

	// A bad schedule is refused with the workflow's own rules.
	bad := in.call("6", "workflow.schedule", map[string]any{
		"workflowId": wf.ID, "cron": "* * * *", "task": "x", "general": true,
	})
	if bad.Error == nil {
		t.Fatal("a malformed cron was accepted")
	}

	// The entries live in the daemon's state directory: a restarted daemon
	// reopens it and the schedule is still there, unchanged.
	d.Close()
	restarted := newTestDaemonIn(t, dir)
	conn2, _ := dialWS(t, restarted)
	in2 := &wsInbox{t: t, c: conn2}
	var list []map[string]any
	json.Unmarshal(in2.call("7", "workflow.schedules", map[string]any{}).Result, &list)
	if len(list) != 1 {
		t.Fatalf("schedules after restart = %v, want the one saved entry", list)
	}
	if list[0]["id"] != sc.ID || list[0]["cron"] != "0 9 * * 1" || list[0]["nextAt"] != sc.NextAt {
		t.Fatalf("restarted schedule = %v, want %v unchanged", list[0], sc)
	}
	// Its file really is in the state dir, not only in memory.
	if _, err := os.Stat(filepath.Join(dir, "workflows", "schedules", sc.ID+".json")); err != nil {
		t.Fatalf("the schedule file did not survive the restart: %v", err)
	}

	// The restarted daemon takes it down.
	unscheduled := in2.call("8", "workflow.unschedule", map[string]any{"scheduleId": sc.ID})
	if unscheduled.Error != nil {
		t.Fatalf("unschedule: %v", unscheduled.Error.Message)
	}
	json.Unmarshal(in2.call("9", "workflow.schedules", map[string]any{}).Result, &list)
	if len(list) != 0 {
		t.Fatalf("schedules after the unschedule = %v, want none", list)
	}
	if gone := in2.call("10", "workflow.unschedule", map[string]any{"scheduleId": sc.ID}); gone.Error == nil {
		t.Fatal("unscheduling a missing entry was accepted")
	}
}
