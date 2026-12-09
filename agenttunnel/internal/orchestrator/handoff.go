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

// teamHandoff is what a solo agent inherits on a thread a team worked before:
// what the orchestrator was given each pass, and a summary of every subagent.
// Each solo turn is a fresh process, so it is rebuilt for every turn. "" when
// no team ran on the thread.
func (r *Runner) teamHandoff(state *domain.ThreadState) string {
	report := ""
	for _, m := range state.Messages {
		if m.Author == "orchestrator" {
			report = strings.TrimSpace(m.Text)
		}
	}
	nb := r.notebookFor(state.ID)
	subs := handoffAgents(state, func(name string) string {
		entries := nb.Get(resultKeyPrefix + name)
		if len(entries) == 0 {
			return ""
		}
		return entries[len(entries)-1].Value
	})
	if report == "" && len(subs) == 0 {
		return ""
	}

	var b strings.Builder
	section(&b, "Team handoff")
	b.WriteString("A team (an orchestrator and its subagents) worked this thread before you took over. None of it is running now. ")
	b.WriteString("Below is what the orchestrator knew. Build on finished work instead of redoing it, and check a claim before you rely on it. ")
	b.WriteString("Summaries are clipped; read a full output log with:\n\n")
	b.WriteString("  \"$AT_TOOL\" tool agent-logs --to <agent name, or " + string(orchestratorAgentID) + " for the orchestrator>")

	if inherited, _ := r.inherited.Render(); strings.TrimSpace(inherited) != "" {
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
	if len(subs) > 0 {
		section(&b, "Subagents")
		writeHandoffAgents(&b, subs)
	}
	return strings.TrimPrefix(b.String(), "\n\n")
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
		fmt.Fprintf(b, "\n### %s (%s) [%s]\nTask: %s\n", a.Name, a.Role, a.Status, clip(a.Task, handoffTaskBytes))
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
