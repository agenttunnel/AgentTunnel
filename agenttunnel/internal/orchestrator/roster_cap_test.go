package orchestrator

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// The roster keeps every working agent and drops only the oldest finished ones.
func TestRosterOmitsOldestFinishedAgentsPastTheCap(t *testing.T) {
	r, _, _ := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	state := domain.NewThreadState("t1")
	for i := 0; i < rosterMaxAgents+5; i++ {
		id := contracts.AgentID(fmt.Sprintf("agent-n%d", i))
		status := contracts.AgentSucceeded
		if i == 0 {
			status = contracts.AgentRunning
		}
		state.Agents[id] = contracts.Agent{ID: id, Name: fmt.Sprintf("n%d", i), Role: contracts.RoleExecutor, ParentAgentID: "agent-orchestrator", Status: status}
		state.AgentOrder = append(state.AgentOrder, id)
	}
	got := r.Roster(state)
	if !strings.Contains(got, "- n0 ") {
		t.Fatalf("a running agent was dropped from the roster:\n%s", got)
	}
	if !strings.Contains(got, "(5 earlier finished agents omitted") || strings.Contains(got, "- n1 ") || !strings.Contains(got, "- n64 ") {
		t.Fatalf("roster did not drop the 5 oldest finished agents:\n%s", got)
	}
}
