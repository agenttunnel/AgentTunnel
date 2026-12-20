package contracts

// CommandType identifies a state-change request. Client-facing commands are
// validated by the decider; internal commands are emitted by reactors.
type CommandType string

// DefaultThreadTitle is the placeholder a thread carries until something names
// it — the orchestrator model, or the user.
const DefaultThreadTitle = "New thread"

const (
	CmdThreadCreate         CommandType = "thread.create"
	CmdThreadFork           CommandType = "thread.fork"
	CmdThreadRename         CommandType = "thread.rename"
	CmdThreadDescribe       CommandType = "thread.describe"
	CmdThreadDelete         CommandType = "thread.delete"
	CmdWorktreeAttach       CommandType = "thread.worktree.attach"
	CmdWorktreeDetach       CommandType = "thread.worktree.detach"
	CmdWorktreeReplace      CommandType = "thread.worktree.replace"
	CmdTurnStart            CommandType = "thread.turn.start"
	CmdModelSet             CommandType = "thread.model.set"
	CmdAutoModeSet          CommandType = "thread.automode.set"
	CmdAutoModelsSet        CommandType = "thread.auto-approved-models.set"
	CmdAutopilotModelsSet   CommandType = "thread.autopilot-models.set"
	CmdArchiveSet           CommandType = "thread.archive.set"
	CmdGroupSet             CommandType = "thread.group.set"
	CmdThreadSeen           CommandType = "thread.seen"
	CmdStatusPeriodSet      CommandType = "thread.status-period.set"
	CmdPeerMailboxSet       CommandType = "thread.peer-mailbox.set"
	CmdAutopilotSet         CommandType = "thread.autopilot.set"
	CmdLeadsSet             CommandType = "thread.leads.set"
	CmdLeadRuntimeSet       CommandType = "thread.leads.runtime.set"
	CmdSoloRuntimeSet       CommandType = "thread.solo.set"
	CmdPlanRuntimeSet       CommandType = "thread.plan.set"
	CmdDesignRuntimeSet     CommandType = "thread.design.set"
	CmdInterviewSet         CommandType = "thread.interview.set"
	CmdRalphSet             CommandType = "thread.ralph.set"
	CmdRoleRuntimeSet       CommandType = "thread.role.runtime.set"
	CmdSubthreadSpawn       CommandType = "thread.subthread.spawn"
	CmdThreadSchedule       CommandType = "thread.schedule"
	CmdThreadScheduleCancel CommandType = "thread.unschedule"
	CmdThreadControl        CommandType = "thread.control"
	CmdTaskAdd              CommandType = "thread.task.add"
	CmdTaskStatusSet        CommandType = "thread.task.status.set"
	CmdTaskDispatch         CommandType = "agent.task.dispatch"
	CmdAgentStatusSet       CommandType = "agent.status.set"
	CmdUsageRecord          CommandType = "agent.usage.record"
	CmdAgentModelObserve    CommandType = "agent.model.observe"
	CmdAgentSessionObserve  CommandType = "agent.session.observe"
	CmdSharedContextSet     CommandType = "context.shared.set"
	CmdMailboxPost          CommandType = "mailbox.post"
	CmdMessageAppend        CommandType = "thread.message.append"
	CmdSteeringConsume      CommandType = "thread.steering.consume"
	CmdReviewCommentAdd     CommandType = "review.comment.add"
	CmdReviewSubmit         CommandType = "review.submit"
	CmdReviewThreadOpen     CommandType = "review.thread.open"
	CmdReviewThreadReply    CommandType = "review.thread.reply"
	CmdReviewThreadStatus   CommandType = "review.thread.status"
	CmdReviewFixLink        CommandType = "review.fix.link"
	CmdReviewPublish        CommandType = "review.finding.publish"
	CmdQuestionAsk          CommandType = "thread.question.ask"
	CmdQuestionClose        CommandType = "thread.question.close"
	CmdPRTrack              CommandType = "thread.pr.track"
	CmdSteeringInjected     CommandType = "thread.steering.injected"
	CmdCheckpointCapture    CommandType = "thread.checkpoint.capture"
	CmdThreadRewind         CommandType = "thread.rewind"
	// CmdWorkflowRunSet is the workflow runner's: it records on a thread the
	// run the thread shows. Clients start runs through workflow.run instead.
	CmdWorkflowRunSet CommandType = "thread.workflow.set"
	// CmdArtifactHeadSet records on the thread that roots a pipeline ledger the
	// hash of the ledger's latest record, so verifying catches a truncated tail.
	CmdArtifactHeadSet CommandType = "thread.artifact-head.set"
)

// IsBuiltinRole reports whether id names a role every daemon registers. The
// decider is pure and has no registry, so it gates thread-scoped runtime
// overrides to the builtin set.
func IsBuiltinRole(id RoleID) bool {
	for _, role := range BuiltinRoles() {
		if role.ID == id {
			return true
		}
	}
	return false
}

// DispatchTask is the orchestrator's instruction to spawn a subagent.
type DispatchTask struct {
	AgentID       AgentID    `json:"agentId"`
	ParentAgentID AgentID    `json:"parentAgentId,omitempty"`
	Name          string     `json:"name,omitempty"`
	Role          RoleID     `json:"role"`
	Task          string     `json:"task"`
	Harness       Harness    `json:"harness,omitempty"`
	Model         string     `json:"model,omitempty"`
	Pipeline      PipelineID `json:"pipelineId,omitempty"`
	DependsOn     []string   `json:"dependsOn,omitempty"`
	// Babysit names the paired executor this babysitter watches live, by its
	// final roster name: dispatch accepts a name-or-id ref and canonicalizes
	// it to that name before the task is recorded. Pairing is coordination,
	// not scheduling: it never becomes a dependency, so the two run
	// concurrently. Empty outside babysitter mode.
	Babysit string `json:"babysit,omitempty"`
	// Brief is the agent definition for a wildcard dispatch; it becomes the
	// agent's system prompt. It is consumed when the task runs, so it stays off
	// the TaskDispatched event.
	Brief string `json:"brief,omitempty"`

	// Override honors Harness/Model even outside auto mode. It marks an
	// explicit user choice (council membership) rather than an orchestrator
	// pick, so it does not persist and never crosses a client boundary.
	Override bool `json:"-"`

	// Resume is the finished run a revived task continues. A run on the same
	// harness and model resumes its session with ResumePrompt; otherwise it runs
	// Task. Neither reaches the TaskDispatched event: they live for one run.
	Resume       *AgentSession `json:"-"`
	ResumePrompt string        `json:"-"`
}

// ScheduleSpec is what a scheduled thread runs once its dependencies finish:
// the threads it waits on, and the prompt for the turn they trigger. The
// scheduling command's ThreadID is the thread being armed.
type ScheduleSpec struct {
	DependsOn []ThreadID `json:"dependsOn"`
	Prompt    string     `json:"prompt"`
}

// Command is a request to change thread state. Exactly one payload field is
// meaningful per Type; the decider rejects mismatches.
type Command struct {
	ID              string                     `json:"id"`
	Type            CommandType                `json:"type"`
	ThreadID        ThreadID                   `json:"threadId"`
	Text            string                     `json:"text,omitempty"`
	Title           string                     `json:"title,omitempty"`
	Description     string                     `json:"description,omitempty"`
	Group           string                     `json:"group,omitempty"`
	Draft           bool                       `json:"draft,omitempty"`
	Issue           *IssueRef                  `json:"issue,omitempty"`
	ProjectID       string                     `json:"projectId,omitempty"`
	General         bool                       `json:"general,omitempty"`
	ModelSelection  *ModelSelection            `json:"modelSelection,omitempty"`
	AutoMode        *bool                      `json:"autoMode,omitempty"`
	AutoModels      *map[string][]string       `json:"autoApprovedModels,omitempty"`
	AutopilotModels *[]AutopilotModel          `json:"autopilotModels,omitempty"`
	StatusPeriod    *int                       `json:"statusPeriod,omitempty"`
	Archived        *bool                      `json:"archived,omitempty"`
	PeerMailbox     *bool                      `json:"peerMailbox,omitempty"`
	Autopilot       *bool                      `json:"autopilot,omitempty"`
	Leads           *int                       `json:"leads,omitempty"`
	LeadRuntime     *LeadRuntimeSet            `json:"leadRuntime,omitempty"`
	SoloRuntime     *SoloRuntimeSet            `json:"soloRuntime,omitempty"`
	PlanRuntime     *PlanRuntimeSet            `json:"planRuntime,omitempty"`
	DesignRuntime   *DesignRuntimeSet          `json:"designRuntime,omitempty"`
	Interview       *bool                      `json:"interview,omitempty"`
	Ralph           *bool                      `json:"ralph,omitempty"`
	ReviewURL       string                     `json:"reviewUrl,omitempty"`
	Checkouts       []Checkout                 `json:"checkouts,omitempty"`
	ReviewAgents    *int                       `json:"reviewAgents,omitempty"`
	RoleRuntime     *RoleRuntimeSet            `json:"roleRuntime,omitempty"`
	ParentThreadID  ThreadID                   `json:"parentThreadId,omitempty"`
	PipelineFrom    ThreadID                   `json:"pipelineFrom,omitempty"`
	WorkflowFrom    ThreadID                   `json:"workflowFrom,omitempty"`
	Owner           ThreadOwner                `json:"owner,omitempty"`
	Worktree        *WorktreeRef               `json:"worktree,omitempty"`
	Subthread       *SubthreadSpawned          `json:"subthread,omitempty"`
	Schedule        *ScheduleSpec              `json:"schedule,omitempty"`
	Controller      ThreadID                   `json:"controller,omitempty"`
	WorkflowRun     string                     `json:"workflowRun,omitempty"`
	ArtifactHead    *ArtifactHeadSet           `json:"artifactHead,omitempty"`
	TaskAdd         *TaskAdded                 `json:"taskAdd,omitempty"`
	TaskStatus      *TaskStatusChanged         `json:"taskStatus,omitempty"`
	Dispatch        *DispatchTask              `json:"dispatch,omitempty"`
	Usage           *UsageRecorded             `json:"usage,omitempty"`
	ModelObserved   *AgentModelObserved        `json:"modelObserved,omitempty"`
	SessionObserved *AgentSessionObserved      `json:"sessionObserved,omitempty"`
	Status          *AgentStatusChanged        `json:"status,omitempty"`
	SharedContext   *SharedContextSet          `json:"sharedContext,omitempty"`
	Mailbox         *MailboxPosted             `json:"mailbox,omitempty"`
	Message         *MessageSent               `json:"message,omitempty"`
	Transcript      []MessageSent              `json:"transcript,omitempty"`
	Handoff         string                     `json:"handoff,omitempty"`
	Injected        *SteeringInjected          `json:"injected,omitempty"`
	SteeringConsume *SteeringConsumed          `json:"steeringConsume,omitempty"`
	ReviewComment   *ReviewCommentAdded        `json:"reviewComment,omitempty"`
	ReviewSubmit    *ReviewCommentsSubmitted   `json:"reviewSubmit,omitempty"`
	ReviewOpen      *ReviewThreadOpened        `json:"reviewOpen,omitempty"`
	ReviewReply     *ReviewThreadReplied       `json:"reviewReply,omitempty"`
	ReviewStatus    *ReviewThreadStatusChanged `json:"reviewStatus,omitempty"`
	ReviewFix       *ReviewFixLinked           `json:"reviewFix,omitempty"`
	ReviewPublished *ReviewFindingPublished    `json:"reviewPublished,omitempty"`
	QuestionAsk     *QuestionAsked             `json:"questionAsk,omitempty"`
	QuestionClose   *QuestionClosed            `json:"questionClose,omitempty"`
	PullRequest     *PullRequestRef            `json:"pullRequest,omitempty"`
	Images          []ImageRef                 `json:"images,omitempty"`
	// Checkpoint carries a turn's baseline on CmdTurnStart, or a result phase
	// on CmdCheckpointCapture. Rewind is the CmdThreadRewind payload.
	Checkpoint *CheckpointCapture `json:"checkpoint,omitempty"`
	Rewind     *RewindRequest     `json:"rewind,omitempty"`
}
