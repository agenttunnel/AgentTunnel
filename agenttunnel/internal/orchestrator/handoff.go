package orchestrator

import (
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// Handoff bounds. The block rides every solo prompt and some harnesses take the
// prompt as one argument, so it stays well inside what a lead's prompt costs.
const (
	// handoffResultsBytes is shared evenly by the subagent summaries, never
	// below handoffResultFloor each.
	handoffResultsBytes = 24 << 10
	handoffResultFloor  = 400
	handoffTaskBytes    = 200
	handoffReportClip   = 12000
)

// TeamHandoff is teamHandoff for a fork to carry: thread.switchHarness writes
// it into the fork, which has none of the source's agents or notebook.
func (r *Runner) TeamHandoff(state *domain.ThreadState) string { return r.teamHandoff(state) }

// teamHandoff is what a solo agent inherits on a thread a team worked before:
// what the orchestrator was given each pass, and a summary of every subagent
// and of every other lead. Each solo turn is a fresh process, so it is rebuilt
// for every turn. "" when no team ran on the thread.
//
// A fork has no team of its own until it runs one, so it uses the handoff its
// source wrote; a team the fork runs later replaces it.
func (r *Runner) teamHandoff(state *domain.ThreadState) string {
	nb := r.notebookFor(state.ID)
	subs := handoffAgents(state, func(name string) string {
		entries := nb.Get(resultKeyPrefix + name)
		if len(entries) == 0 {
			return ""
		}
		return entries[len(entries)-1].Value
	})
	leads := otherLeads(state)
	if state.Handoff != "" && len(subs) == 0 && len(leads) == 0 && len(nb.Keys()) == 0 {
		return state.Handoff
	}
	report := ""
	for _, m := range state.Messages {
		if m.Author == "orchestrator" {
			report = strings.TrimSpace(m.Text)
		}
	}
	if report == "" && len(subs) == 0 && len(leads) == 0 {
		return ""
	}

	var b strings.Builder
	section(&b, "Team handoff")
	b.WriteString("A team (an orchestrator and its subagents) worked this thread before you took over. None of it is running now. ")
	b.WriteString("Below is what the orchestrator knew. Build on finished work instead of redoing it, and check a claim before you rely on it. ")
	b.WriteString("Summaries are clipped; read a full output log with:\n\n")
	b.WriteString("  \"$AT_TOOL\" tool agent-logs --to <agent id, or " + string(orchestratorAgentID) + " for the orchestrator>")

	if inherited := r.renderInherited(); inherited != "" {
		section(&b, "Inherited context")
		b.WriteString(inherited)
	}
	// History clips each message hard; the team's closing report is the one
	// worth more than that.
	if len(report) > historyMessageClip {
		section(&b, "Orchestrator's last report")
		b.WriteString(clip(report, handoffReportClip))
	}
	if tasks := renderTasks(state); tasks != "" {
		section(&b, "Task list")
		b.WriteString(tasks)
	}
	// Notes, context cards and the curated summary. Results follow per agent,
	// so the notebook's own budget cannot drop one.
	var keys []string
	for _, k := range nb.Keys() {
		if !strings.HasPrefix(k, resultKeyPrefix) {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		b.WriteString("\n\n")
		b.WriteString(nb.Render(keys...))
	}
	if len(leads) > 0 {
		// The leads worked side by side, each on its own harness and model;
		// their replies are in the conversation, their work is in their logs.
		section(&b, "Other leads")
		for _, a := range leads {
			fmt.Fprintf(&b, "- %s on %s, id %s\n", a.Name, strings.TrimSpace(string(a.Harness)+" "+a.Model), a.ID)
		}
	}
	if len(subs) > 0 {
		section(&b, "Subagents")
		writeHandoffAgents(&b, subs)
	}
	return strings.TrimPrefix(b.String(), "\n\n")
}

// otherLeads lists the leads besides lead zero that ran on the thread.
func otherLeads(state *domain.ThreadState) []contracts.Agent {
	var out []contracts.Agent
	for _, id := range state.AgentOrder {
		if IsLead(id) && id != orchestratorAgentID {
			out = append(out, state.Agents[id])
		}
	}
	return out
}

// handoffAgent is one subagent's latest run and the result it left.
type handoffAgent struct {
	contracts.Agent
	result string
}

// handoffAgents lists the team's subagents, the latest run of each name, in
// dispatch order. The context curator is left out (its summary is in the
// notebook), as are plan and design mode's agents and a PR interview's
// reviewers, which leave no result and whose output reaches the conversation.
func handoffAgents(state *domain.ThreadState, result func(name string) string) []handoffAgent {
	latest := map[string]contracts.AgentID{}
	for _, id := range state.AgentOrder {
		if !IsLead(id) {
			latest[state.Agents[id].Name] = id
		}
	}
	var subs []handoffAgent
	for _, id := range state.AgentOrder {
		a := state.Agents[id]
		if IsLead(id) || latest[a.Name] != id || a.Role == contracts.RoleContextManager {
			continue
		}
		out := strings.TrimSpace(result(a.Name))
		draft := a.Role == contracts.RolePlanner || a.Role == contracts.RoleDesigner || strings.HasPrefix(string(id), reviewerIDPrefix)
		if out == "" && draft {
			continue
		}
		subs = append(subs, handoffAgent{Agent: a, result: out})
	}
	return subs
}

// writeHandoffAgents writes one block per subagent. Past rosterMaxAgents the
// oldest are only named, so the section stays bounded and none goes unlisted.
func writeHandoffAgents(b *strings.Builder, subs []handoffAgent) {
	if older := len(subs) - rosterMaxAgents; older > 0 {
		names := make([]string, older)
		for i, a := range subs[:older] {
			names[i] = a.Name
		}
		fmt.Fprintf(b, "Earlier agents, by name only: %s\n", strings.Join(names, ", "))
		subs = subs[older:]
	}
	share := max(handoffResultsBytes/len(subs), handoffResultFloor)
	for _, a := range subs {
		fmt.Fprintf(b, "\n### %s (%s) [%s] id %s\nTask: %s\n", a.Name, a.Role, a.Status, a.ID, clip(a.Task, handoffTaskBytes))
		switch {
		case a.result != "":
			b.WriteString("Result: " + contextstore.ClipMiddle(a.result, share) + "\n")
		case a.Reason != "":
			b.WriteString("No result: " + clip(a.Reason, rosterReasonBytes) + "\n")
		default:
			b.WriteString("No result recorded.\n")
		}
	}
}

// renderInherited is the inherited context, "" when the runner has none.
func (r *Runner) renderInherited() string {
	if r.inherited == nil {
		return ""
	}
	text, _ := r.inherited.Render()
	return strings.TrimSpace(text)
}
