package contracts

import (
	"encoding/json"
	"fmt"
	"time"
)

// EventType identifies a persisted domain event.
type EventType string

const (
	EvtThreadCreated           EventType = "thread.created"
	EvtThreadRenamed           EventType = "thread.renamed"
	EvtThreadDescribed         EventType = "thread.described"
	EvtDraftStarted            EventType = "thread.draft-started"
	EvtThreadDeleted           EventType = "thread.deleted"
	EvtWorktreeAttached        EventType = "thread.worktree-attached"
	EvtWorktreeDetached        EventType = "thread.worktree-detached"
	EvtCheckoutDetached        EventType = "thread.checkout-detached"
	EvtWorktreeReplaced        EventType = "thread.worktree-replaced"
	EvtMessageSent             EventType = "thread.message-sent"
	EvtSteeringInjected        EventType = "thread.steering-injected"
	EvtSteeringConsumed        EventType = "thread.steering-consumed"
	EvtModelSet                EventType = "thread.model-set"
	EvtAutoModeSet             EventType = "thread.automode-set"
	EvtAutoApprovedModelsSet   EventType = "thread.auto-approved-models-set"
	EvtAutopilotModelsSet      EventType = "thread.autopilot-models-set"
	EvtArchiveSet              EventType = "thread.archive-set"
	EvtGroupSet                EventType = "thread.group-set"
	EvtThreadSeen              EventType = "thread.seen"
	EvtStatusPeriodSet         EventType = "thread.status-period-set"
	EvtPeerMailboxSet          EventType = "thread.peer-mailbox-set"
	EvtAutopilotSet            EventType = "thread.autopilot-set"
	EvtLeadsSet                EventType = "thread.leads-set"
	EvtLeadRuntimeSet          EventType = "thread.lead-runtime-set"
	EvtSoloRuntimeSet          EventType = "thread.solo-runtime-set"
	EvtPlanRuntimeSet          EventType = "thread.plan-runtime-set"
	EvtDesignRuntimeSet        EventType = "thread.design-runtime-set"
	EvtInterviewSet            EventType = "thread.interview-set"
	EvtRalphSet                EventType = "thread.ralph-set"
	EvtRoleRuntimeSet          EventType = "thread.role-runtime-set"
	EvtSubthreadSpawned        EventType = "thread.subthread-spawned"
	EvtThreadScheduled         EventType = "thread.scheduled"
	EvtThreadTriggered         EventType = "thread.triggered"
	EvtThreadScheduleCancelled EventType = "thread.schedule-cancelled"
	EvtThreadControlled        EventType = "thread.controlled"
	EvtTaskAdded               EventType = "thread.task-added"
	EvtTaskStatusChanged       EventType = "thread.task-status-changed"
	EvtTaskDispatched          EventType = "agent.task-dispatched"
	EvtAgentStatusChanged      EventType = "agent.status-changed"
	EvtUsageRecorded           EventType = "agent.usage-recorded"
	EvtAgentModelObserved      EventType = "agent.model-observed"
	EvtAgentSessionObserved    EventType = "agent.session-observed"
	EvtSharedContextSet        EventType = "context.shared-set"
	EvtMailboxPosted           EventType = "mailbox.posted"
	EvtReviewCommentAdded      EventType = "review.comment-added"
	EvtReviewSubmitted         EventType = "review.comments-submitted"
	EvtReviewThreadOpened      EventType = "review.thread-opened"
	EvtReviewThreadReply       EventType = "review.thread-replied"
	EvtReviewThreadStatus      EventType = "review.thread-status-changed"
	EvtReviewFixLinked         EventType = "review.fix-linked"
	EvtReviewFindingPublished  EventType = "review.finding-published"
	EvtAgentOutput             EventType = "agent.output"
	EvtQuestionAsked           EventType = "thread.question-asked"
	EvtQuestionClosed          EventType = "thread.question-closed"
	EvtPRTracked               EventType = "thread.pr-tracked"
	EvtCheckpointCaptured      EventType = "thread.checkpoint-captured"
	EvtThreadRewound           EventType = "thread.rewound"
	EvtWorkflowRunSet          EventType = "thread.workflow-set"
	EvtArtifactHeadSet         EventType = "thread.artifact-head-set"
)

// EventPayload is implemented by every concrete event payload. The unexported
// marker method keeps the set closed to this package.
type EventPayload interface {
	eventType() EventType
}

// Event is an immutable fact appended to a thread's log.
type Event struct {
	Seq      int64        `json:"seq"`
	ThreadID ThreadID     `json:"threadId"`
	At       time.Time    `json:"at"`
	Payload  EventPayload `json:"payload"`
}

// Type returns the event's discriminating type.
func (e Event) Type() EventType { return e.Payload.eventType() }

// MarshalJSON adds the discriminating "type" field so clients can dispatch on it
// without knowing every payload struct in advance.
func (e Event) MarshalJSON() ([]byte, error) {
	type wire struct {
		Seq      int64        `json:"seq"`
		ThreadID ThreadID     `json:"threadId"`
		Type     EventType    `json:"type"`
		At       time.Time    `json:"at"`
		Payload  EventPayload `json:"payload"`
	}
	return json.Marshal(wire{Seq: e.Seq, ThreadID: e.ThreadID, Type: e.Type(), At: e.At, Payload: e.Payload})
}

// UnmarshalJSON decodes an event, rebuilding the concrete payload from its
// discriminating type. This is what lets a persisted event log be replayed.
func (e *Event) UnmarshalJSON(data []byte) error {
	var wire struct {
		Seq      int64           `json:"seq"`
		ThreadID ThreadID        `json:"threadId"`
		Type     EventType       `json:"type"`
		At       time.Time       `json:"at"`
		Payload  json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	payload, err := UnmarshalPayload(wire.Type, wire.Payload)
	if err != nil {
		return err
	}
	e.Seq = wire.Seq
	e.ThreadID = wire.ThreadID
	e.At = wire.At
	e.Payload = payload
	return nil
}

// UnmarshalPayload decodes a persisted payload by its event type. Transient
// payloads (agent output) are deliberately not decodable: they never persist.
func UnmarshalPayload(t EventType, data []byte) (EventPayload, error) {
	switch t {
	case EvtThreadCreated:
		return decodePayload[ThreadCreated](data)
	case EvtThreadRenamed:
		return decodePayload[ThreadRenamed](data)
	case EvtThreadDescribed:
		return decodePayload[ThreadDescribed](data)
	case EvtDraftStarted:
		return decodePayload[DraftStarted](data)
	case EvtThreadDeleted:
		return decodePayload[ThreadDeleted](data)
	case EvtWorktreeAttached:
		return decodePayload[WorktreeAttached](data)
	case EvtWorktreeDetached:
		return decodePayload[WorktreeDetached](data)
	case EvtCheckoutDetached:
		return decodePayload[CheckoutDetached](data)
	case EvtWorktreeReplaced:
		return decodePayload[WorktreeReplaced](data)
	case EvtMessageSent:
		return decodePayload[MessageSent](data)
	case EvtSteeringInjected:
		return decodePayload[SteeringInjected](data)
	case EvtSteeringConsumed:
		return decodePayload[SteeringConsumed](data)
	case EvtModelSet:
		return decodePayload[ModelSet](data)
	case EvtAutoModeSet:
		return decodePayload[AutoModeSet](data)
	case EvtAutoApprovedModelsSet:
		return decodePayload[AutoApprovedModelsSet](data)

	case EvtAutopilotModelsSet:
		return decodePayload[AutopilotModelsSet](data)
	case EvtArchiveSet:
		return decodePayload[ArchiveSet](data)
	case EvtGroupSet:
		return decodePayload[GroupSet](data)
	case EvtThreadSeen:
		return decodePayload[ThreadSeen](data)
	case EvtStatusPeriodSet:
		return decodePayload[StatusPeriodSet](data)
	case EvtPeerMailboxSet:
		return decodePayload[PeerMailboxSet](data)
	case EvtAutopilotSet:
		return decodePayload[AutopilotSet](data)
	case EvtLeadsSet:
		return decodePayload[LeadsSet](data)
	case EvtLeadRuntimeSet:
		return decodePayload[LeadRuntimeSet](data)
	case EvtSoloRuntimeSet:
		return decodePayload[SoloRuntimeSet](data)
	case EvtPlanRuntimeSet:
		return decodePayload[PlanRuntimeSet](data)
	case EvtDesignRuntimeSet:
		return decodePayload[DesignRuntimeSet](data)
	case EvtInterviewSet:
		return decodePayload[InterviewSet](data)
	case EvtRalphSet:
		return decodePayload[RalphSet](data)
	case EvtRoleRuntimeSet:
		return decodePayload[RoleRuntimeSet](data)
	case EvtSubthreadSpawned:
		return decodePayload[SubthreadSpawned](data)
	case EvtThreadScheduled:
		return decodePayload[ThreadScheduled](data)
	case EvtThreadTriggered:
		return decodePayload[ThreadTriggered](data)
	case EvtThreadScheduleCancelled:
		return decodePayload[ThreadScheduleCancelled](data)
	case EvtThreadControlled:
		return decodePayload[ThreadControlled](data)
	case EvtWorkflowRunSet:
		return decodePayload[WorkflowRunSet](data)
	case EvtArtifactHeadSet:
		return decodePayload[ArtifactHeadSet](data)
	case EvtTaskAdded:
		return decodePayload[TaskAdded](data)
	case EvtTaskStatusChanged:
		return decodePayload[TaskStatusChanged](data)
	case EvtTaskDispatched:
		return decodePayload[TaskDispatched](data)
	case EvtAgentStatusChanged:
		return decodePayload[AgentStatusChanged](data)
	case EvtUsageRecorded:
		return decodePayload[UsageRecorded](data)
	case EvtAgentModelObserved:
		return decodePayload[AgentModelObserved](data)
	case EvtAgentSessionObserved:
		return decodePayload[AgentSessionObserved](data)
	case EvtSharedContextSet:
		return decodePayload[SharedContextSet](data)
	case EvtMailboxPosted:
		return decodePayload[MailboxPosted](data)
	case EvtReviewCommentAdded:
		return decodePayload[ReviewCommentAdded](data)
	case EvtReviewSubmitted:
		return decodePayload[ReviewCommentsSubmitted](data)
	case EvtReviewThreadOpened:
		return decodePayload[ReviewThreadOpened](data)
	case EvtReviewThreadReply:
		return decodePayload[ReviewThreadReplied](data)
	case EvtReviewThreadStatus:
		return decodePayload[ReviewThreadStatusChanged](data)
	case EvtReviewFixLinked:
		return decodePayload[ReviewFixLinked](data)
	case EvtReviewFindingPublished:
		return decodePayload[ReviewFindingPublished](data)
	case EvtQuestionAsked:
		return decodePayload[QuestionAsked](data)
	case EvtQuestionClosed:
		return decodePayload[QuestionClosed](data)
	case EvtPRTracked:
		return decodePayload[PRTracked](data)
	case EvtCheckpointCaptured:
		return decodePayload[CheckpointCaptured](data)
	case EvtThreadRewound:
		return decodePayload[ThreadRewound](data)
	default:
		return nil, fmt.Errorf("unknown event type %q", t)
	}
}

func decodePayload[T EventPayload](data []byte) (EventPayload, error) {
	var payload T
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// --- concrete payloads ---

type ThreadCreated struct {
	Title     string `json:"title"`
	ProjectID string `json:"projectId,omitempty"`
	// General marks a thread with no project: it has no worktree, and its
	// working directory is the user's home folder.
	General bool `json:"general,omitempty"`
	// ParentThreadID is set on a subthread: the thread that started it.
	ParentThreadID ThreadID `json:"parentThreadId,omitempty"`
	// PipelineFrom is the thread whose output this one carries on: the plan a
	// build implements, or the build a review reads. Empty outside a pipeline.
	PipelineFrom ThreadID `json:"pipelineFrom,omitempty"`
	// WorkflowFrom is the thread showing the workflow run that opened this one
	// as a stage, so the stage can lead back to it.
	WorkflowFrom ThreadID `json:"workflowFrom,omitempty"`
	// Owner records who started the thread: user or orchestrator. Empty on
	// logs recorded before owners existed, which read as the user.
	Owner ThreadOwner `json:"owner,omitempty"`
	// Worktree is set when the thread was created with its worktree already
	// cut, or inherits a parent's.
	Worktree *WorktreeRef `json:"worktree,omitempty"`
	// Checkouts are the extra worktrees the thread was created with, beside
	// Worktree: a fix that spans several requests of one review.
	Checkouts []Checkout `json:"checkouts,omitempty"`
	// Draft threads hold a title and description and run nothing until a turn
	// starts. They get their worktree on that first turn, like any thread.
	Draft       bool      `json:"draft,omitempty"`
	Description string    `json:"description,omitempty"`
	Issue       *IssueRef `json:"issue,omitempty"`
	// Handoff is what the team that worked a forked thread knew, written when
	// the fork was made: the fork has none of that team's agents or notebook.
	Handoff string `json:"handoff,omitempty"`
}

func (ThreadCreated) eventType() EventType { return EvtThreadCreated }

// IssueRef links a thread to the forge issue it was started from. URL is the
// issue's web address and is the identity: one issue starts at most one thread.
type IssueRef struct {
	Provider string `json:"provider"`
	IID      int    `json:"iid"`
	Title    string `json:"title"`
	URL      string `json:"url"`
}

// ThreadDescribed replaces a draft's description.
type ThreadDescribed struct {
	Description string `json:"description"`
}

func (ThreadDescribed) eventType() EventType { return EvtThreadDescribed }

// DraftStarted turns a draft into a normal thread. It is written with the
// first turn's MessageSent, after the turn's worktree gate has passed.
type DraftStarted struct{}

func (DraftStarted) eventType() EventType { return EvtDraftStarted }

// WorktreeAttached gives a thread its worktree after creation, the first time a
// turn runs in a git project. A thread has at most one worktree.
type WorktreeAttached struct {
	Worktree WorktreeRef `json:"worktree"`
}

func (WorktreeAttached) eventType() EventType { return EvtWorktreeAttached }

// WorktreeDetached clears a thread's own worktree, so the thread can be given a
// fresh one. It is written when the worktree was removed or its directory was
// lost; an inherited worktree is never detached, the subthread follows its parent.
type WorktreeDetached struct{}

func (WorktreeDetached) eventType() EventType { return EvtWorktreeDetached }

// CheckoutDetached drops one of a review's extra checkouts, by its path, when its
// directory was removed. The thread stops restoring it; its own worktree is
// untouched.
type CheckoutDetached struct {
	Path string `json:"path"`
}

func (CheckoutDetached) eventType() EventType { return EvtCheckoutDetached }

// WorktreeReplaced swaps a thread's worktree for a fresh one in a single event,
// so the thread never holds no ref between the old and the new. It is written
// when the old directory was lost and a new one was cut; the ownership rules
// (own or inherited) are the same as for WorktreeAttached.
type WorktreeReplaced struct {
	Worktree WorktreeRef `json:"worktree"`
}

func (WorktreeReplaced) eventType() EventType { return EvtWorktreeReplaced }

// ThreadRenamed renames a thread, typically after the model has read the first
// exchange and picked a title.
type ThreadRenamed struct {
	Title string `json:"title"`
}

func (ThreadRenamed) eventType() EventType { return EvtThreadRenamed }

// ThreadDeleted tombstones a thread: the log is kept for audit, but the read
// model marks the thread gone and it disappears from listings.
type ThreadDeleted struct{}

func (ThreadDeleted) eventType() EventType { return EvtThreadDeleted }

// ImageRef is one image attached to a message: enough to render and refetch
// the bytes, never the bytes themselves. Image data lives in the attachment
// store on disk and never rides the event log or the WebSocket.
type ImageRef struct {
	ID     string `json:"id"` // daemon-minted attachment id, hex
	Name   string `json:"name,omitempty"`
	Mime   string `json:"mime"` // image/png|jpeg|webp|gif
	Size   int64  `json:"size"`
	Width  int    `json:"width,omitempty"` // 0 when undecodable
	Height int    `json:"height,omitempty"`
}

type MessageSent struct {
	MessageID string     `json:"messageId"`
	Author    string     `json:"author"` // "user" | "orchestrator" | agent id
	Text      string     `json:"text"`
	Images    []ImageRef `json:"images,omitempty"`
	// Autopilot is set on an Autopilot note: the decision the text describes.
	Autopilot *AutopilotDecision `json:"autopilot,omitempty"`
	// At is when a forked message was first said; zero means the event's time.
	// A fork keeps it so the copied agent log still lines up with its turns.
	At time.Time `json:"at,omitzero"`
}

func (MessageSent) eventType() EventType { return EvtMessageSent }

// SteeringInjected records that the orchestrator drained queued steering into a
// pass. Queuing is already durable as a MessageSent by the "steering" author, so
// this event is the second step: the pair shows when steering waited and when
// the agents saw it.
type SteeringInjected struct {
	Count int `json:"count"`
}

func (SteeringInjected) eventType() EventType { return EvtSteeringInjected }

// SteeringConsumed marks the steering messages a lead has picked up in a pass.
// Until it lands, a steering message is still waiting in the queue.
type SteeringConsumed struct {
	MessageIDs []string `json:"messageIds"`
}

func (SteeringConsumed) eventType() EventType { return EvtSteeringConsumed }

// AuthorStatus marks a daemon-written workflow status report. It is not a user
// message, so recording one never opens a turn.
const AuthorStatus = "status"

// AuthorMasterUser and AuthorMaster mark the two sides of a durable master
// conversation. Neither is the plain "user" author, so recording one never
// opens a turn: a master chat exchange is not a work turn, and the projector's
// per-turn bookkeeping must stay untouched by it.
const (
	AuthorMasterUser = "master-user"
	AuthorMaster     = "master"
)

type ModelSet struct{ Selection ModelSelection }

func (ModelSet) eventType() EventType { return EvtModelSet }

type AutoModeSet struct{ Enabled bool }

func (AutoModeSet) eventType() EventType { return EvtAutoModeSet }

// AutoApprovedModelsSet replaces a thread's own auto-mode allowlist, keyed by
// harness like the environment's. An empty map clears it, so the thread falls
// back to the environment's approved list.
type AutoApprovedModelsSet struct{ Models map[string][]string }

func (AutoApprovedModelsSet) eventType() EventType { return EvtAutoApprovedModelsSet }

// AutopilotModelsSet replaces the models Autopilot may pick for this thread.
// An empty list clears it, so the thread falls back to Settings' list.
type AutopilotModelsSet struct{ Models []AutopilotModel }

func (AutopilotModelsSet) eventType() EventType { return EvtAutopilotModelsSet }

// ArchiveSet files a thread under Archived or brings it back. An archived
// thread is hidden from the board's working columns but keeps its history.
type ArchiveSet struct{ Archived bool }

func (ArchiveSet) eventType() EventType { return EvtArchiveSet }

// GroupSet labels a thread with the group it sits in. Threads with the same
// label are one group; an empty label takes the thread out of its group.
type GroupSet struct{ Group string }

func (GroupSet) eventType() EventType { return EvtGroupSet }

// ThreadSeen records that a user opened the thread after its newest completed
// turn, clearing its "unseen" state. The envelope's time is the view time.
// Repeated opens with nothing new in between record nothing.
type ThreadSeen struct{}

func (ThreadSeen) eventType() EventType { return EvtThreadSeen }

// Status report period limits, in seconds. Zero turns the report off; new
// threads start at the default.
const (
	DefaultStatusPeriodSeconds = 60
	MaxStatusPeriodSeconds     = 24 * 60 * 60
)

// StatusPeriodSet sets how often a running turn posts a workflow status
// report into the thread. Zero disables it.
type StatusPeriodSet struct{ PeriodSeconds int }

func (StatusPeriodSet) eventType() EventType { return EvtStatusPeriodSet }

// PeerMailboxSet toggles peer-to-peer agent messaging for a thread. On by
// default: thread creation records it enabled.
type PeerMailboxSet struct{ Enabled bool }

func (PeerMailboxSet) eventType() EventType { return EvtPeerMailboxSet }

// AutopilotSet turns Autopilot on or off for one thread. A thread starts on, so
// it follows the environment's Autopilot setting until its user opts it out.
type AutopilotSet struct{ Enabled bool }

func (AutopilotSet) eventType() EventType { return EvtAutopilotSet }

// LeadsSet sets how many orchestrators lead a thread's turns. One lead is the
// classic single orchestrator; more lead a discussion among peers that agree on
// the plan. Threads with no LeadsSet event have one lead.
type LeadsSet struct{ Count int }

func (LeadsSet) eventType() EventType { return EvtLeadsSet }

// LeadRuntime overrides one lead's runtime on a thread. An empty Harness means
// the lead inherits the orchestrator role; an empty Model or Variant means the
// harness default. Overriding the harness resets the model to its default.
type LeadRuntime struct {
	Harness Harness `json:"harness,omitempty"`
	Model   string  `json:"model,omitempty"`
	Variant string  `json:"variant,omitempty"`
}

// LeadRuntimeSet sets lead Index's (zero-based) runtime override.
type LeadRuntimeSet struct {
	Index   int         `json:"index"`
	Runtime LeadRuntime `json:"runtime"`
}

func (LeadRuntimeSet) eventType() EventType { return EvtLeadRuntimeSet }

// SoloRuntimeSet sets a thread's solo runtime. Solo mode runs exactly one
// agent on one harness with no orchestrator team; an empty Harness clears it
// and returns the thread to orchestrator mode.
type SoloRuntimeSet struct {
	Runtime LeadRuntime `json:"runtime"`
}

func (SoloRuntimeSet) eventType() EventType { return EvtSoloRuntimeSet }

// MaxPlanners bounds a plan thread's panel of planning models.
const MaxPlanners = 4

// PlanRuntimeSet sets a thread's plan panel. Plan mode produces a plan and
// never changes the repository: one runtime is a solo plan, several are a
// multi-model plan whose planners draft independently before one merge. An
// empty list clears plan mode and returns the thread to orchestrator mode.
type PlanRuntimeSet struct {
	Runtimes []LeadRuntime `json:"runtimes"`
}

func (PlanRuntimeSet) eventType() EventType { return EvtPlanRuntimeSet }

// MaxDesigners bounds how many designers a design thread asks for.
const MaxDesigners = 4

// DesignRuntimeSet sets a thread's design runtime. Design mode runs one
// designer that answers with mermaid and never changes the repository; an
// empty Harness clears it and returns the thread to orchestrator mode.
// Designers is how many designers the thread wants: one (or zero, the
// default) is the thread's own designer alone, more ask Autopilot to seat a
// panel that proposes and debates. Elected identities are per-turn and are
// not stored here.
type DesignRuntimeSet struct {
	Runtime   LeadRuntime `json:"runtime"`
	Designers int         `json:"designers,omitempty"`
}

func (DesignRuntimeSet) eventType() EventType { return EvtDesignRuntimeSet }

// InterviewSet turns a solo thread's PR interview on or off. In an interview
// the agent speaks as the pull request: its first turn ingests the branch
// against the latest origin default branch, later turns answer questions about it.
//
// URL is the pull or merge request the thread was opened on, empty when it
// reviews the branch the project is on. Batch is the first thread's id when the
// review is one of several opened together, empty for a single review. Agents
// is how many reviewers read the request in parallel on the ingestion turn.
// The decider resolves every field, so a projection is a plain copy.
type InterviewSet struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url,omitempty"`
	// Checkouts are the review's requests after the first, each in its own
	// checkout. Empty for a review of one request.
	Checkouts []Checkout `json:"checkouts,omitempty"`
	Agents    int        `json:"agents,omitempty"`
}

func (InterviewSet) eventType() EventType { return EvtInterviewSet }

// RalphSet turns a solo thread's ralph loop on or off. While on, a solo turn
// re-runs its request in fresh passes until the agent prints the done marker
// or the pass cap is reached.
type RalphSet struct {
	Enabled bool `json:"enabled"`
}

func (RalphSet) eventType() EventType { return EvtRalphSet }

// RoleRuntimeSet sets a role's runtime override on one thread, so a job
// template can pin executor=tester harness/model for a single thread without
// changing the daemon-wide settings every other thread reads. An empty field
// inherits the lower layer (settings, then the role's default).
type RoleRuntimeSet struct {
	ThreadID ThreadID    `json:"threadId,omitempty"`
	Role     RoleID      `json:"role"`
	Runtime  LeadRuntime `json:"runtime"`
}

func (RoleRuntimeSet) eventType() EventType { return EvtRoleRuntimeSet }

// MaxSubthreads bounds how many subthreads one thread may start. A subthread
// cannot start its own, so this is also the whole tree below a thread.
const MaxSubthreads = 4

// MaxReviewBatch bounds how many pull or merge requests one multi-MR review
// opens together, and MaxReviewAgents how many reviewers read one request in
// parallel.
const (
	MaxReviewBatch  = 8
	MaxReviewAgents = 4
)

// SubthreadSpawned records that a thread started the subthread ThreadID. The
// subthread is a thread of its own; this event is the parent's side of the link.
type SubthreadSpawned struct {
	ThreadID ThreadID `json:"threadId"`
}

func (SubthreadSpawned) eventType() EventType { return EvtSubthreadSpawned }

// ThreadScheduled arms a thread: it waits for the threads in DependsOn to
// finish, then runs Prompt as its next turn. Whether those threads exist, and
// together with this one form no cycle, is the scheduler layer's check — the
// event records only what was accepted.
type ThreadScheduled struct {
	DependsOn []ThreadID `json:"dependsOn"`
	Prompt    string     `json:"prompt"`
}

func (ThreadScheduled) eventType() EventType { return EvtThreadScheduled }

// ThreadTriggered is written when a waiting thread's turn starts: it records
// the dependencies the thread was waiting on and discharges the schedule.
type ThreadTriggered struct {
	DependsOn []ThreadID `json:"dependsOn"`
}

func (ThreadTriggered) eventType() EventType { return EvtThreadTriggered }

// ThreadScheduleCancelled disarms a scheduled thread without running it.
type ThreadScheduleCancelled struct {
	DependsOn []ThreadID `json:"dependsOn"`
}

func (ThreadScheduleCancelled) eventType() EventType { return EvtThreadScheduleCancelled }

// ThreadControlled records control passing to the thread named by Controller,
// which may relaunch it while it stays in charge. An empty Controller hands
// control back to the user.
type ThreadControlled struct {
	Controller ThreadID `json:"controller"`
}

func (ThreadControlled) eventType() EventType { return EvtThreadControlled }

// WorkflowRunSet records the workflow run a thread shows: the one started from
// its composer, or the one it was opened for. The run itself lives in the
// workflow store; a later run on the same thread replaces the id.
type WorkflowRunSet struct {
	RunID string `json:"runId"`
}

func (WorkflowRunSet) eventType() EventType { return EvtWorkflowRunSet }

// ArtifactHeadSet records the hash of the latest record in the artifact ledger
// a thread roots, so an audit can tell a truncated tail from a clean ledger.
type ArtifactHeadSet struct {
	Head string `json:"head"`
}

func (ArtifactHeadSet) eventType() EventType { return EvtArtifactHeadSet }

// TaskStatus is where a task on a thread's agreed list stands. Statuses are
// set by the leads as they judge progress; they are not derived from agent runs.
type TaskStatus string

const (
	TaskTodo  TaskStatus = "todo"
	TaskDoing TaskStatus = "doing"
	TaskDone  TaskStatus = "done"
)

// Valid reports whether s is a known task status.
func (s TaskStatus) Valid() bool {
	switch s {
	case TaskTodo, TaskDoing, TaskDone:
		return true
	}
	return false
}

// TaskAdded puts a task on the thread's list. Name is the handle later status
// changes use; it is unique within the thread. DependsOn names tasks already on
// the list that must finish first, so the list is acyclic by construction.
type TaskAdded struct {
	Name      string   `json:"name"`
	Title     string   `json:"title"`
	DependsOn []string `json:"dependsOn,omitempty"`
}

func (TaskAdded) eventType() EventType { return EvtTaskAdded }

// TaskStatusChanged moves a task named on the thread's list to a new status.
type TaskStatusChanged struct {
	Name   string     `json:"name"`
	Status TaskStatus `json:"status"`
}

func (TaskStatusChanged) eventType() EventType { return EvtTaskStatusChanged }

type TaskDispatched struct {
	AgentID       AgentID    `json:"agentId"`
	ParentAgentID AgentID    `json:"parentAgentId,omitempty"`
	Name          string     `json:"name,omitempty"`
	Role          RoleID     `json:"role"`
	Task          string     `json:"task"`
	Harness       Harness    `json:"harness,omitempty"`
	Model         string     `json:"model"`
	PipelineID    PipelineID `json:"pipelineId,omitempty"`
	DependsOn     []string   `json:"dependsOn,omitempty"`
	Babysit       string     `json:"babysit,omitempty"`
}

func (TaskDispatched) eventType() EventType { return EvtTaskDispatched }

type AgentStatusChanged struct {
	AgentID AgentID     `json:"agentId"`
	Status  AgentStatus `json:"status"`
	Reason  string      `json:"reason,omitempty"`
}

func (AgentStatusChanged) eventType() EventType { return EvtAgentStatusChanged }

type UsageRecorded struct {
	AgentID AgentID    `json:"agentId"`
	Role    RoleID     `json:"role"`
	Usage   TokenUsage `json:"usage"`
	// Turn is the user turn this spend belongs to (0 when unknown).
	Turn int `json:"turn,omitempty"`
}

func (UsageRecorded) eventType() EventType { return EvtUsageRecorded }

// AgentModelObserved records the model a harness reported it ran, so stats show
// the model that answered rather than the requested or default one.
type AgentModelObserved struct {
	AgentID AgentID `json:"agentId"`
	Model   string  `json:"model"`
}

func (AgentModelObserved) eventType() EventType { return EvtAgentModelObserved }

// AgentSessionObserved records the harness session an agent's run reported,
// with the harness, model and static prompt fingerprint that run used. A later
// run resumes the session only when all of them still match. Harnesses that
// keep no session (command code) never send one.
type AgentSessionObserved struct {
	AgentID    AgentID `json:"agentId"`
	Session    string  `json:"session"`
	Harness    Harness `json:"harness,omitempty"`
	Model      string  `json:"model,omitempty"`
	StaticHash string  `json:"staticHash,omitempty"`
	// Covers is the id of the last thread message the session holds. Empty
	// while a run is in progress, or when it is not known.
	Covers string `json:"covers,omitempty"`
}

func (AgentSessionObserved) eventType() EventType { return EvtAgentSessionObserved }

type SharedContextSet struct {
	Key      string  `json:"key"`
	Value    string  `json:"value"`
	AuthorID AgentID `json:"authorId"`
	// Removed drops the key from the shared context; Value is then empty.
	Removed bool `json:"removed,omitempty"`
}

func (SharedContextSet) eventType() EventType { return EvtSharedContextSet }

// MailboxPosted is a message from one agent to another (or to the orchestrator).
type MailboxPosted struct {
	From AgentID `json:"from"`
	To   AgentID `json:"to"`
	Kind string  `json:"kind"` // "decision-request" | "note" | "reply"
	Body string  `json:"body"`
}

func (MailboxPosted) eventType() EventType { return EvtMailboxPosted }

// ReviewCommentAdded is a human review comment anchored to a diff range. Pending
// comments are handed to the agents on the next turn. EndLine is zero for
// comments recorded before ranges existed; the projector reads it as Line. Side
// is "old" for removed lines and empty or "new" otherwise. PR is the number of
// the request the diff was on, set in a review of several requests; zero reads
// as the review's only request.
type ReviewCommentAdded struct {
	ID        string    `json:"id"`
	File      string    `json:"file"`
	Line      int       `json:"line"`
	EndLine   int       `json:"endLine,omitempty"`
	Side      string    `json:"side,omitempty"`
	PR        int       `json:"pr,omitempty"`
	Body      string    `json:"body"`
	AuthorID  AgentID   `json:"authorId"`
	CreatedAt time.Time `json:"createdAt"`
}

func (ReviewCommentAdded) eventType() EventType { return EvtReviewCommentAdded }

// ReviewCommentsSubmitted marks pending review comments as handed to the
// team. It is recorded alongside the user turn that carries them.
type ReviewCommentsSubmitted struct {
	CommentIDs []string `json:"commentIds"`
}

func (ReviewCommentsSubmitted) eventType() EventType { return EvtReviewSubmitted }

// ReviewStatus is where a review thread stands. Only the reviewer who opened a
// thread moves it between open and resolved.
type ReviewStatus string

const (
	ReviewStatusOpen     ReviewStatus = "open"
	ReviewStatusResolved ReviewStatus = "resolved"
)

// ReviewThreadOpened starts a reviewer's comment thread on a diff range. The
// embedded comment carries the anchor; its ID is the thread ID every later
// reply and status change refers to. Only a reviewer-role agent may open one.
type ReviewThreadOpened struct {
	ReviewCommentAdded
}

func (ReviewThreadOpened) eventType() EventType { return EvtReviewThreadOpened }

// ReviewThreadReplied is a reply on an existing review thread, from any agent.
// ThreadID names the review thread (the opening comment's ID), not the
// conversation thread the event belongs to.
type ReviewThreadReplied struct {
	ThreadID  string    `json:"threadId"`
	AuthorID  AgentID   `json:"authorId"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

func (ReviewThreadReplied) eventType() EventType { return EvtReviewThreadReply }

// ReviewThreadStatusChanged moves a review thread to open or resolved. A
// non-empty Body is recorded as a reply by the same author.
type ReviewThreadStatusChanged struct {
	ThreadID  string       `json:"threadId"`
	AuthorID  AgentID      `json:"authorId"`
	Status    ReviewStatus `json:"status"`
	Body      string       `json:"body,omitempty"`
	CreatedAt time.Time    `json:"createdAt"`
}

func (ReviewThreadStatusChanged) eventType() EventType { return EvtReviewThreadStatus }

// QuestionKind is the shape of an answer an agent asks the human for.
type QuestionKind string

const (
	// QuestionChoice takes exactly one of the options (or free text as "other").
	QuestionChoice QuestionKind = "choice"
	// QuestionMulti takes any non-empty subset of the options (or free text).
	QuestionMulti QuestionKind = "multi"
	// QuestionText takes free text only.
	QuestionText QuestionKind = "text"
)

// Valid reports whether k is a known question kind.
func (k QuestionKind) Valid() bool {
	switch k {
	case QuestionChoice, QuestionMulti, QuestionText:
		return true
	}
	return false
}

// Question limits. Options are bounded so the question card stays readable;
// the pending cap keeps an agent from parking a pile of questions on the human.
const (
	MaxQuestionOptions      = 12
	MaxQuestionPending      = 5
	MaxQuestionLength       = 2000
	MaxQuestionOptionLength = 200
)

// QuestionAsked is an agent's question for the human. It stays pending until a
// QuestionClosed for the same id: the agent's blocked tool call is the only
// thing that keeps it pending.
type QuestionAsked struct {
	QuestionID string       `json:"questionId"`
	AgentID    AgentID      `json:"agentId"`
	Kind       QuestionKind `json:"kind"`
	Question   string       `json:"question"`
	Options    []string     `json:"options,omitempty"`
	// Notify names the agent (or "orchestrator") that also hears the answer as
	// a peer message. Empty means no extra recipient.
	Notify string `json:"notify,omitempty"`
}

func (QuestionAsked) eventType() EventType { return EvtQuestionAsked }

// QuestionClosed ends a pending question, either with the human's answer or with
// the reason it could not be answered. One closing event carries both shapes, so
// replay never has to reconcile two events.
type QuestionClosed struct {
	QuestionID string `json:"questionId"`
	Answered   bool   `json:"answered"`
	// Selected holds chosen options for choice and multi kinds.
	Selected []string `json:"selected,omitempty"`
	// Text is free text: the whole answer for a text question, or an "other"
	// answer for a choice or multi question.
	Text string `json:"text,omitempty"`
	// Reason says why an unanswered question closed.
	Reason string `json:"reason,omitempty"`
}

func (QuestionClosed) eventType() EventType { return EvtQuestionClosed }

// ReasonQuestionDeclined closes a question the human dismissed. It is not a
// failure: the asking agent is told so it can carry on without the answer.
const ReasonQuestionDeclined = "declined by user"

// AgentOutput is a transient progress line streamed to clients while an agent
// runs. It is never appended to the event log — it exists only so a running turn
// is visible as it happens.
type AgentOutput struct {
	AgentID AgentID   `json:"agentId"`
	Kind    LogKind   `json:"kind"`
	Text    string    `json:"text"`
	Tool    *ToolCall `json:"tool,omitempty"`
}

func (AgentOutput) eventType() EventType { return EvtAgentOutput }

// ReviewFixKind is where a review hands a fix: a subthread on the review's
// checkout, a thread with a worktree of its own, or back to the pipeline build
// that made the branch.
type ReviewFixKind string

const (
	ReviewFixSubthread ReviewFixKind = "subthread"
	ReviewFixThread    ReviewFixKind = "thread"
	ReviewFixBuild     ReviewFixKind = "build"
)

// Valid reports whether k is a known fix kind.
func (k ReviewFixKind) Valid() bool {
	return k == ReviewFixSubthread || k == ReviewFixThread || k == ReviewFixBuild
}

// ReviewFinding names one reviewer finding a fix covers. Key is the review
// view's identity for it (file:line:title); Title is what a person reads.
type ReviewFinding struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	// PR is the number of the request the finding is in, when the review reads
	// several requests together. Zero for a single-request review.
	PR int `json:"pr,omitempty"`
}

// ReviewFixLinked records, on a review thread, that a group of its findings
// was handed to a thread. It is the one record that ties a fix to the review
// and back: the review lists its fixes from it, and a fix thread finds the
// review that started it. A custom fix the user wrote carries one finding
// keyed "custom:…".
type ReviewFixLinked struct {
	ThreadID ThreadID        `json:"threadId"`
	Kind     ReviewFixKind   `json:"kind"`
	Findings []ReviewFinding `json:"findings"`
}

func (ReviewFixLinked) eventType() EventType { return EvtReviewFixLinked }

// MaxReviewPublished bounds how many of a review's findings can be posted to
// its request, since thread.get ships them all.
const MaxReviewPublished = 200

// ReviewFindingPublished records that a review finding was posted as a comment
// on the request under review. Key is the review view's identity for the
// finding, and URL the comment on the forge.
type ReviewFindingPublished struct {
	Key string `json:"key"`
	URL string `json:"url"`
}

func (ReviewFindingPublished) eventType() EventType { return EvtReviewFindingPublished }

// PullRequestRef identifies a pull request a thread opened. URL is the key:
// a thread tracks every request it has opened, and each one is recorded once.
type PullRequestRef struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// PRTracked records that a thread has a pull request. Details such as title,
// comments, and reviewers are read from the forge on demand, never stored.
type PRTracked struct{ PullRequest PullRequestRef }

func (PRTracked) eventType() EventType { return EvtPRTracked }

// CheckpointCaptured records one phase of a turn's snapshot. Phase "baseline"
// creates the checkpoint; phase "result" finalizes it. A failed result capture
// still records the checkpoint with Error, so the UI can say why a turn has no
// diff instead of showing a permanent spinner.
type CheckpointCaptured struct {
	CheckpointID    string `json:"checkpointId"`
	Turn            int    `json:"turn"`
	AnchorMessageID string `json:"anchorMessageId"`
	Phase           string `json:"phase"`
	Ref             string `json:"ref,omitempty"`
	Tree            string `json:"tree,omitempty"`
	Files           int    `json:"files,omitempty"`
	Additions       int    `json:"additions,omitempty"`
	Deletions       int    `json:"deletions,omitempty"`
	Error           string `json:"error,omitempty"`
}

func (CheckpointCaptured) eventType() EventType { return EvtCheckpointCaptured }

// ThreadRewound removes the anchor message ToMessageID (turn Turn) and every
// later message, turn and checkpoint. Turn is the rewound-to turn: the thread
// continues as if that turn had never been asked.
type ThreadRewound struct {
	ToMessageID       string   `json:"toMessageId"`
	Turn              int      `json:"turn"`
	RestoreFiles      bool     `json:"restoreFiles"`
	SafetyRef         string   `json:"safetyRef,omitempty"`
	DroppedMessageIDs []string `json:"droppedMessageIds"`
}

func (ThreadRewound) eventType() EventType { return EvtThreadRewound }
