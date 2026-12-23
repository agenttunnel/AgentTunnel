// Package toolbox is the in-process inbox for the `atd tool` command.
//
// A harness agent that can run shell commands dispatches work by executing the
// daemon binary:
//
//	"$AT_TOOL" tool dispatch --role executor --task "add a test for X"
//
// The command posts to the running daemon, which drops the call in this inbox.
// The orchestrator drains the inbox after each pass and runs what it finds. This
// gives agents a real, callable tool instead of a magic text prefix they have no
// reason to trust.
package toolbox

import (
	"sync"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// Kind is the kind of tool call.
type Kind string

const (
	KindDispatch Kind = "dispatch"
	KindNote     Kind = "note"
	KindProgress Kind = "progress"
	KindDone     Kind = "done"
	// KindLearn appends a durable learning to the environment's inherited
	// context, so later threads start with what this one discovered.
	KindLearn Kind = "learn"
	// KindImprove appends a suggestion about the harness itself to the inherited
	// context's improvements ledger. It is answered at once, not queued: the file
	// lives outside any thread, and a solo agent has no orchestrator pass to
	// drain it. See transport's handleImproveCall.
	KindImprove Kind = "improve"
	// KindMessage sends a peer message to another agent (or the orchestrator)
	// through the thread's mailbox. It requires the peer mailbox to be enabled.
	KindMessage Kind = "message"
	// KindSpawn proposes a subagent of the caller's own; it only runs once the
	// team lead approves it.
	KindSpawn Kind = "spawn"
	// KindApprove and KindReject are the lead's decision on a pending spawn
	// request, selected by --name.
	KindApprove Kind = "approve"
	KindReject  Kind = "reject"
	// KindTaskCreate, KindTaskUpdate and KindTaskList maintain the thread's
	// agreed task list. They are applied immediately, not queued; see the
	// transport handler.
	KindTaskCreate Kind = "task-create"
	KindTaskUpdate Kind = "task-update"
	KindTaskList   Kind = "task-list"
	// KindSubthread starts a subthread for the lead's thread. It is answered at
	// once, not queued, so the lead learns of a refusal in the same pass.
	KindSubthread Kind = "subthread"
	// KindAsk asks the human a question and blocks until they answer. Like
	// subthread it is answered at once rather than queued; see question.go.
	KindAsk Kind = "ask"
	// KindReviewComment opens a reviewer's comment thread on a diff range,
	// KindReviewReply answers one, and KindReviewResolve closes or reopens one.
	// They apply at once rather than queueing; see orchestrator/review.go.
	KindReviewComment Kind = "review-comment"
	KindReviewReply   Kind = "review-reply"
	KindReviewResolve Kind = "review-resolve"
	// KindThreadList and KindThreadDelete let a team lead see and remove the
	// other threads in the environment. Both are answered at once and only
	// leads may call them; see transport's handleThreadCall.
	KindThreadList   Kind = "thread-list"
	KindThreadDelete Kind = "thread-delete"
	// KindReadFile, KindWriteFile and KindShell give a team lead the thread's
	// working tree and a shell in it. Answered at once, and only leads may call
	// them; see transport's handleEnvCall.
	KindReadFile  Kind = "read-file"
	KindWriteFile Kind = "write-file"
	KindShell     Kind = "shell"
	// KindSteer redirects a subagent the lead dispatched. It is answered at
	// once, not queued: the reply tells the lead whether the steer was queued
	// for that agent's next run. See Runner.Steer.
	KindSteer Kind = "steer"
	// KindSteering is a solo agent's tool-call hook asking for the user's
	// steering pending on its thread. Answered at once, not queued: the steering
	// lands between two tool calls. See Runner.TakeSoloSteering.
	KindSteering Kind = "steering"
	// KindAgentLogs reads a dispatched subagent's full output log, for when a
	// result summary is missing detail. Answered at once; the thread's leads
	// and its own agents may call it — a babysitter reads its paired
	// executor's log live — see transport's handleAgentLogsCall.
	KindAgentLogs Kind = "agent-logs"
	// KindPRAttach attaches a pull or merge request the agent opened to its
	// thread, so it shows in the thread's Pull Requests panel. Answered at once;
	// see transport's handlePRAttachCall.
	KindPRAttach Kind = "pr-attach"
	// KindRevive re-dispatches a finished subagent under its own name and role
	// with its prior output log plus a follow-up question. Like dispatch it is
	// queued in the tool inbox and drained by the orchestrator's toolTasks
	// after the pass, not answered at once.
	KindRevive Kind = "revive"
	// KindKnowledgeAdd, KindKnowledgeLink and KindKnowledgeSearch file, join
	// and find nodes in the environment's knowledge graph. Answered at once,
	// and any agent may call them; see transport's handleKnowledgeCall.
	KindKnowledgeAdd    Kind = "kg-add"
	KindKnowledgeLink   Kind = "kg-link"
	KindKnowledgeSearch Kind = "kg-search"
	// KindContext saves a context card — a title and a short text — to the
	// thread's shared hub, attributed to the caller. Answered at once so the
	// card is on screen and in teammates' next prompts without waiting for a
	// pass to end; see Runner.SaveContext.
	KindContext Kind = "context"
	// KindThreadRead reads one thread's recent transcript for an agent on a
	// General thread. Answered at once with the text; see handleThreadRead.
	KindThreadRead Kind = "thread-read"
	// KindInbox reads the caller's pending peer messages without draining
	// them, so a running agent can read a babysitter's answers mid-run —
	// the one moment a mailbox drain cannot reach it. Answered at once;
	// see handleInboxCall.
	KindInbox Kind = "inbox"
	// KindCluster queries the user's Kubernetes clusters through the cluster
	// service: list, overview, resources, describe, yaml, logs or kubectl.
	// Answered at once; any agent may call it; see transport's handleClusterCall.
	KindCluster Kind = "cluster"
)

// IsReview reports whether a kind is a review-thread call.
func (k Kind) IsReview() bool {
	switch k {
	case KindReviewComment, KindReviewReply, KindReviewResolve:
		return true
	default:
		return false
	}
}

// Call is one recorded tool invocation.
type Call struct {
	Kind      Kind              `json:"kind"`
	AgentID   contracts.AgentID `json:"agentId"`
	Name      string            `json:"name,omitempty"`
	Lane      string            `json:"lane,omitempty"`
	Role      contracts.RoleID  `json:"role"`
	Task      string            `json:"task,omitempty"`
	Harness   string            `json:"harness,omitempty"`
	Model     string            `json:"model,omitempty"`
	DependsOn []string          `json:"dependsOn,omitempty"`
	// Babysit names the executor a babysitter dispatch pairs with.
	Babysit string `json:"babysit,omitempty"`
	// Brief is the agent definition a wildcard dispatch runs under.
	Brief string `json:"brief,omitempty"`
	Text  string `json:"text,omitempty"`
	To    string `json:"to,omitempty"`
	// File, Line, EndLine and Side anchor a review comment; Thread names the
	// review thread a reply or resolution answers; Reopen moves it back to open.
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	EndLine int    `json:"endLine,omitempty"`
	Side    string `json:"side,omitempty"`
	Thread  string `json:"thread,omitempty"`
	Reopen  bool   `json:"reopen,omitempty"`
}

// Box holds pending tool calls, partitioned by thread.
type Box struct {
	mu      sync.Mutex
	pending map[contracts.ThreadID][]Call
}

// New returns an empty inbox.
func New() *Box {
	return &Box{pending: map[contracts.ThreadID][]Call{}}
}

// Post records a call for a thread.
func (b *Box) Post(threadID contracts.ThreadID, call Call) {
	if threadID == "" || call.Kind == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending[threadID] = append(b.pending[threadID], call)
}

// Drain returns and clears a thread's pending calls.
func (b *Box) Drain(threadID contracts.ThreadID) []Call {
	b.mu.Lock()
	defer b.mu.Unlock()
	calls := b.pending[threadID]
	delete(b.pending, threadID)
	return calls
}

// HasDispatchNamed reports whether the thread holds a pending dispatch call
// under a roster name, so a peer message addressed to an agent that has not been
// dispatched yet can be deferred beside it instead of rejected.
func (b *Box) HasDispatchNamed(threadID contracts.ThreadID, name string) bool {
	if threadID == "" || name == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.pending[threadID] {
		if c.Kind == KindDispatch && c.Name == name {
			return true
		}
	}
	return false
}
