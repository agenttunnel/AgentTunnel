package contracts

import "time"

type (
	AgentID    string
	ThreadID   string
	TaskID     string
	PipelineID string
)

// AgentStatus is the lifecycle state of a single agent instance.
type AgentStatus string

const (
	AgentPending   AgentStatus = "pending"
	AgentRunning   AgentStatus = "running"
	AgentSucceeded AgentStatus = "succeeded"
	AgentFailed    AgentStatus = "failed"
	AgentCancelled AgentStatus = "cancelled"
)

// Terminal reports whether the status is final.
func (s AgentStatus) Terminal() bool {
	switch s {
	case AgentSucceeded, AgentFailed, AgentCancelled:
		return true
	default:
		return false
	}
}

// Agent is a single running (or completed) agent instance. An agent is either the
// top-level orchestrator or a subagent dispatched by it.
type Agent struct {
	ID            AgentID  `json:"id"`
	ParentAgentID AgentID  `json:"parentAgentId,omitempty"`
	Name          string   `json:"name,omitempty"`
	ThreadID      ThreadID `json:"threadId"`
	Role          RoleID   `json:"role"`
	Harness       Harness  `json:"harness"`
	Model         string   `json:"model"`
	// HarnessSession is the harness's own id for the agent's latest run; the
	// harness CLI resumes that run from it.
	HarnessSession string `json:"harnessSession,omitempty"`
	// SessionHarness, SessionModel and SessionStaticHash describe the run that
	// HarnessSession belongs to. A later run resumes the session only on the same
	// harness and model, and only when its static prompt text still matches.
	// They stay off the wire; replay rebuilds them from agent.session-observed.
	SessionHarness    Harness    `json:"-"`
	SessionModel      string     `json:"-"`
	SessionStaticHash string     `json:"-"`
	SessionCovers     string     `json:"-"`
	PipelineID        PipelineID `json:"pipelineId,omitempty"`
	Task              string     `json:"task"`
	DependsOn         []string   `json:"dependsOn,omitempty"`
	// Babysit pairs agents in babysitter mode: on a babysitter, the paired
	// executor's roster name; on that executor, its babysitter; empty when
	// unpaired. Pairing is lifetime-scoped: the projector carries it across
	// re-dispatch, so an empty value on a later dispatch never clears it.
	Babysit string      `json:"babysit,omitempty"`
	Status  AgentStatus `json:"status"`
	// Reason says why the latest status change happened, e.g. why it failed.
	Reason    string     `json:"reason,omitempty"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
}

// IsOrchestrator reports whether this agent is the thread's top-level team lead.
func (a Agent) IsOrchestrator() bool { return a.ParentAgentID == "" }

// AgentSession is a harness session a run resumes: its id, and the harness,
// model and static prompt fingerprint it was started on. It is an input to a
// run, not stored state; an agent keeps the fields it is built from.
type AgentSession struct {
	ID         string
	Harness    Harness
	Model      string
	StaticHash string
	Covers     string
}
