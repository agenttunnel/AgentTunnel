package domain

import (
	"reflect"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestMonthlyStatsBucketsByMonthHarnessAndModel(t *testing.T) {
	e, ctx := newTestEngine(t)
	clock := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	e.SetClock(func() time.Time { return clock })
	mustDispatch(t, e, ctx, contracts.Command{ID: "c-t1", Type: contracts.CmdThreadCreate, ThreadID: "t1"})

	// A Command Code lead runs on its default model, then mid-month the
	// harness reports the model it actually ran (AgentModelObserved). Usage
	// before and after the observation must split onto the two model rows.
	dispatchOn(t, e, "t1", "agent-orchestrator", "", contracts.HarnessCommandCode)
	recordOn(t, e, "t1", "agent-orchestrator", contracts.TokenUsage{InputTokens: 100, OutputTokens: 10, ToolUses: 2})
	mustDispatch(t, e, ctx, contracts.Command{
		ID: "m-agent-orchestrator", Type: contracts.CmdAgentModelObserve, ThreadID: "t1",
		ModelObserved: &contracts.AgentModelObserved{AgentID: "agent-orchestrator", Model: "typesafe/jev"},
	})
	recordOn(t, e, "t1", "agent-orchestrator", contracts.TokenUsage{InputTokens: 200, OutputTokens: 20, ToolUses: 3})

	// December: a Claude subagent joins on the same thread, so the month has
	// two threads-worth of rows but the Command Code row keeps Threads=1.
	clock = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	dispatchOn(t, e, "t1", "agent-a-1", "agent-orchestrator", contracts.HarnessClaude)
	recordOn(t, e, "t1", "agent-a-1", contracts.TokenUsage{InputTokens: 300, OutputTokens: 30, CostUSD: 0.05})
	recordOn(t, e, "t1", "agent-orchestrator", contracts.TokenUsage{InputTokens: 400, OutputTokens: 40, ToolUses: 1})
	recordOn(t, e, "t1", "agent-orchestrator", contracts.TokenUsage{InputTokens: 50, OutputTokens: 5})

	got, err := e.MonthlyStats(ctx, HarnessScope{})
	if err != nil {
		t.Fatalf("MonthlyStats: %v", err)
	}
	loc := time.Local
	nov := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC).In(loc).Format("2006-01")
	dec := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).In(loc).Format("2006-01")
	want := []MonthlyStat{
		{
			Month: nov, Harness: contracts.HarnessCommandCode, Model: "",
			Usage: contracts.TokenUsage{InputTokens: 100, OutputTokens: 10, ToolUses: 2}, Threads: 1, Events: 1,
		},
		{
			Month: nov, Harness: contracts.HarnessCommandCode, Model: "typesafe/jev",
			Usage: contracts.TokenUsage{InputTokens: 200, OutputTokens: 20, ToolUses: 3}, Threads: 1, Events: 1,
		},
		{
			Month: dec, Harness: contracts.HarnessClaude, Model: "",
			Usage: contracts.TokenUsage{InputTokens: 300, OutputTokens: 30, CostUSD: 0.05}, Threads: 1, Events: 1,
		},
		{
			Month: dec, Harness: contracts.HarnessCommandCode, Model: "typesafe/jev",
			Usage: contracts.TokenUsage{InputTokens: 450, OutputTokens: 45, ToolUses: 1}, Threads: 1, Events: 2,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MonthlyStats =\n%+v\nwant\n%+v", got, want)
	}
}

func TestMonthlyStatsEmptyEnvironment(t *testing.T) {
	e, ctx := newTestEngine(t)
	got, err := e.MonthlyStats(ctx, HarnessScope{})
	if err != nil {
		t.Fatalf("MonthlyStats: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("MonthlyStats on empty environment = %+v, want none", got)
	}
}

func TestMonthlyStatsScopesToProject(t *testing.T) {
	e, ctx := newTestEngine(t)
	for _, c := range []struct {
		id      contracts.ThreadID
		project string
	}{{"t1", "p1"}, {"t2", "p2"}} {
		mustDispatch(t, e, ctx, contracts.Command{
			ID: "c-" + string(c.id), Type: contracts.CmdThreadCreate, ThreadID: c.id, ProjectID: c.project,
		})
		dispatchOn(t, e, c.id, "agent-orchestrator", "", contracts.HarnessClaude)
		recordOn(t, e, c.id, "agent-orchestrator", contracts.TokenUsage{InputTokens: 10, OutputTokens: 1})
	}

	got, err := e.MonthlyStats(ctx, HarnessScope{ProjectID: "p1"})
	if err != nil {
		t.Fatalf("MonthlyStats: %v", err)
	}
	if len(got) != 1 || got[0].Threads != 1 || got[0].Usage.InputTokens != 10 {
		t.Fatalf("MonthlyStats(p1) = %+v, want only t1's row", got)
	}
}
