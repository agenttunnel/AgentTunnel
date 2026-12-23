package domain

import (
	"context"
	"sort"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// MonthlyStat rolls up one harness and model pair's usage in one calendar
// month. Month is the local "2006-01" the events were recorded in. An empty
// Model is an agent that ran on the harness default.
type MonthlyStat struct {
	Month   string               `json:"month"`
	Harness contracts.Harness    `json:"harness"`
	Model   string               `json:"model"`
	Usage   contracts.TokenUsage `json:"usage"`
	Threads int                  `json:"threads"`
	Events  int                  `json:"events"`
}

type monthlyKey struct {
	month   string
	harness contracts.Harness
	model   string
}

type monthlyAcc struct {
	stat    MonthlyStat
	threads map[contracts.ThreadID]bool
}

// MonthlyStats returns the per-month, per-harness-and-model usage rollup across
// the threads in scope, oldest month first. It replays each thread's raw event
// log, so rewound spend stays counted and usage no longer held in the capped
// per-agent steps still appears; harness and model are those in force when each
// usage event was recorded. Threads are counted once per row however many
// events they contributed to it.
func (e *Engine) MonthlyStats(ctx context.Context, scope HarnessScope) ([]MonthlyStat, error) {
	states, err := e.scopedStates(ctx, scope)
	if err != nil {
		return nil, err
	}
	acc := map[monthlyKey]*monthlyAcc{}
	for _, st := range states {
		events, err := e.Events(ctx, st.ID)
		if err != nil {
			return nil, err
		}
		// An agent's harness and model as of the event being read: a dispatch
		// sets both, a later observation replaces the model. Usage recorded
		// before any dispatch of its agent falls back to that agent's current
		// record, the same attribution the lifetime rollups use.
		type identity struct {
			harness contracts.Harness
			model   string
		}
		seen := map[contracts.AgentID]identity{}
		for _, ev := range events {
			switch p := ev.Payload.(type) {
			case contracts.TaskDispatched:
				seen[p.AgentID] = identity{p.Harness, p.Model}
			case contracts.AgentModelObserved:
				id := seen[p.AgentID]
				id.model = p.Model
				seen[p.AgentID] = id
			case contracts.UsageRecorded:
				id, ok := seen[p.AgentID]
				if !ok {
					if a, live := st.Agents[p.AgentID]; live {
						id = identity{a.Harness, a.Model}
					}
				}
				k := monthlyKey{month: ev.At.Local().Format("2006-01"), harness: id.harness, model: id.model}
				m, ok := acc[k]
				if !ok {
					m = &monthlyAcc{
						stat:    MonthlyStat{Month: k.month, Harness: k.harness, Model: k.model},
						threads: map[contracts.ThreadID]bool{},
					}
					acc[k] = m
				}
				m.stat.Usage = m.stat.Usage.Add(p.Usage)
				m.stat.Events++
				m.threads[st.ID] = true
			}
		}
	}
	out := make([]MonthlyStat, 0, len(acc))
	for _, m := range acc {
		m.stat.Threads = len(m.threads)
		out = append(out, m.stat)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Month != b.Month {
			return a.Month < b.Month
		}
		if a.Harness != b.Harness {
			return a.Harness < b.Harness
		}
		return a.Model < b.Model
	})
	return out, nil
}
