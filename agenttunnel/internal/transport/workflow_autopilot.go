package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/autopilot"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// An autopilot decision node has no thread: the runner asks the decision model
// itself. The ask can take seconds, so it runs off the runner lock and hands its
// answer back like a finished stage. Turn counts the node's asks: an answer for
// an older ask (the node was revised meanwhile) is dropped.

// wfDecisionClip bounds what the decision model reads: its latency grows with
// length.
const wfDecisionClip = 8 << 10

// wfAskKey names one node of one run in the runner's in-flight asks.
func wfAskKey(runID, nodeID string) string { return runID + "/" + nodeID }

// wfAskFunc is the decision model a workflow asks and the user's Autopilot
// rules. A test's wf.ask replaces both.
func (d *Dispatcher) wfAskFunc() (autopilot.Ask, string, error) {
	if d.wf.ask != nil {
		return d.wf.ask, "", nil
	}
	if d.settings == nil {
		return nil, "", errors.New("autopilot is not set up")
	}
	cfg := d.settings.Autopilot()
	return autopilot.Client{Endpoint: cfg.Endpoint, Model: cfg.DecisionModel}.Ask, cfg.Rules, nil
}

// wfDecide starts an ask for a running autopilot node. The caller holds wf.mu.
func (d *Dispatcher) wfDecide(r *workflow.Run, nodeID string) {
	n, nr := r.NodeDef(nodeID), r.Nodes[nodeID]
	if n == nil || nr == nil || nr.Status != workflow.StatusRunning {
		return
	}
	if d.wf.asking == nil {
		d.wf.asking = map[string]int{}
	}
	nr.Turn++
	turn, key := nr.Turn, wfAskKey(r.ID, nodeID)
	d.wf.asking[key] = turn
	ctx := d.wf.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	state := "Task:\n" + r.Task + d.wfUpstreamText(ctx, r, nodeID)
	state = clipText(state, wfDecisionClip)
	rule := workflow.Render(strings.TrimSpace(n.Criteria), r.Vars())
	options := map[string]string{}
	for _, o := range n.DecisionOptions() {
		options[o.Name] = o.Meaning
		if o.Meaning == "" {
			options[o.Name] = o.Name
		}
	}
	go func() {
		out := workflow.Outcome{}
		ask, rules, err := d.wfAskFunc()
		if err == nil {
			var a autopilot.Answer
			if a, err = autopilot.Decide(ctx, ask, rules, rule, state, options); err == nil {
				out.Verdict = a.Choice
				out.Note = fmt.Sprintf("Autopilot chose %s (%.0f%% sure)", a.Choice, a.Confidence*100)
			}
		}
		if err != nil {
			out.Note = fmt.Sprintf("Autopilot could not decide, so it is yours to make: %v", err)
		}
		d.wf.mu.Lock()
		defer d.wf.mu.Unlock()
		if d.wf.asking[key] == turn {
			delete(d.wf.asking, key)
		}
		if ctx.Err() != nil || d.wf.runs[r.ID] != r || nr.Turn != turn {
			return
		}
		d.auditLog("workflow.autopilot", map[string]any{"runId": r.ID, "node": nodeID, "choice": out.Verdict, "note": out.Note})
		d.wfDrain(ctx, r, workflow.StageDone(r, nodeID, out))
		d.wfSettle(ctx, r)
	}()
}

// wfResumeDecisions asks again for running autopilot nodes no ask is out for:
// a run loaded after a restart. The caller holds wf.mu.
func (d *Dispatcher) wfResumeDecisions(r *workflow.Run) {
	for _, n := range r.Def.Nodes {
		nr := r.Nodes[n.ID]
		if n.Kind != workflow.KindAutopilot || nr == nil || nr.Status != workflow.StatusRunning {
			continue
		}
		if _, out := d.wf.asking[wfAskKey(r.ID, n.ID)]; !out {
			d.wfDecide(r, n.ID)
		}
	}
}
