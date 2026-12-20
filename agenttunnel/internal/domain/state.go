package domain

import (
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// Message is a rendered conversation message in a thread.
type Message struct {
	ID     string               `json:"id"`
	Author string               `json:"author"`
	Text   string               `json:"text"`
	Images []contracts.ImageRef `json:"images,omitempty"`
	At     time.Time            `json:"at"`
	// Turn is the turn the message belongs to. A turn-opening message (the
	// user's, or a controller's relaunch) carries the turn it opened.
	Turn int `json:"turn"`
	// Consumed is set on a steering message once a pass has picked it up. A
	// steering message that is not consumed yet is still queued.
	Consumed bool `json:"consumed,omitempty"`
}

// UsageStep is one model step's spend for a single agent — a row in an agent's
// drill-in table.
type UsageStep struct {
	At    time.Time            `json:"at"`
	Usage contracts.TokenUsage `json:"usage"`
}

// TurnUsage is the spend of every agent within one user turn, so the orchestrator
// and each subagent can be seen per turn rather than only in total.
type TurnUsage struct {
	Turn       int                                        `json:"turn"`
	At         time.Time                                  `json:"at,omitempty"`
	AgentOrder []contracts.AgentID                        `json:"agentOrder"`
	Agents     map[contracts.AgentID]contracts.TokenUsage `json:"agents"`
	// EndedAt is when a lead last reached a terminal status in this turn: the
	// turn's end as the team saw it. Zero while the turn is open, and for turns
	// recorded before this was tracked.
	EndedAt time.Time `json:"endedAt,omitempty"`
	// Failed is set when a lead ended failed or cancelled in this turn.
	Failed bool `json:"failed,omitempty"`
	// Runs is when each agent ran in this turn. A lead is dispatched again every
	// turn, so its Agent record only keeps the latest run; this keeps each turn's.
	Runs map[contracts.AgentID]AgentRun `json:"runs,omitempty"`
}

// AgentRun is one agent's run within a turn: when it was dispatched and when it
// reached a terminal status. EndedAt is zero while the run is still going.
type AgentRun struct {
	StartedAt time.Time `json:"startedAt"`
	EndedAt   time.Time `json:"endedAt,omitempty"`
}

// MailboxMessage is one peer message in a thread's read model: the durable
// MailboxPosted payload stamped with the time it was recorded and the turn it
// belongs to. The turn is the dedupe window for harnesses that both execute
// the message command and echo the same line as text.
type MailboxMessage struct {
	From contracts.AgentID `json:"from"`
	To   contracts.AgentID `json:"to"`
	Kind string            `json:"kind"`
	Body string            `json:"body"`
	At   time.Time         `json:"at"`
	Turn int               `json:"turn"`
}

// maxMailboxEntries bounds the mailbox read model, the way usage steps are
// bounded: agent traffic is machine-generated and thread.get ships the whole
// list, so without a cap the snapshot grows for the life of the thread. The
// durable event log keeps everything; only the read model truncates.
const maxMailboxEntries = 200

// TaskItem is one task on a thread's agreed list.
type TaskItem struct {
	Name      string               `json:"name"`
	Title     string               `json:"title"`
	Status    contracts.TaskStatus `json:"status"`
	DependsOn []string             `json:"dependsOn,omitempty"`
}

// maxTasks bounds the task list: the leads' plan, shipped whole by thread.get.
const maxTasks = 100

// ThreadState is the read model for one thread, derived entirely from its event
// log by the projector. It is never mutated by clients directly.
type ThreadState struct {
	ID     contracts.ThreadID `json:"id"`
	Exists bool               `json:"exists"`
	// Provisional marks a thread whose creation lives in memory only: nothing
	// was appended to the event log, so a thread that is never used leaves no
	// trace. The first durable command materializes it. Never serialized — it
	// is an engine-side condition, not client-visible state.
	Provisional bool `json:"-"`
	// Deleted marks a tombstoned thread: the event log is retained, but the
	// thread is gone from listings and refuses further commands.
	Deleted bool `json:"deleted"`
	// Archived is set by the user; it moves the thread to the board's Archived column.
	Archived bool `json:"archived"`
	// Group labels the thread with the group it sits in. Threads sharing a label
	// are one group; empty means ungrouped.
	Group     string `json:"group,omitempty"`
	Title     string `json:"title"`
	ProjectID string `json:"projectId,omitempty"`
	// General is a thread with no project: no worktree, working directory at
	// home. Set only by thread.create or a fork of a General thread.
	General bool `json:"general,omitempty"`
	// Handoff is the team handoff a fork carries from its source. Agents read
	// it; clients never need it, so it stays off the wire.
	Handoff string `json:"-"`
	// LastSeenAt is when a user last saw the thread (opened it, or had it open
	// when a turn ended). A pointer so "never" is key-absent on the wire, the
	// same sentinel thread.list's summary uses; the unseen derivation
	// compares it against the last turn end.
	LastSeenAt *time.Time `json:"lastSeenAt,omitempty"`
	// Draft is a thread that has not run yet: it has a title and description,
	// no worktree, and no turns. Its first turn clears the flag.
	Draft       bool                `json:"draft,omitempty"`
	Description string              `json:"description,omitempty"`
	Issue       *contracts.IssueRef `json:"issue,omitempty"`
	// CreatedAt is when the thread was created: the ThreadCreated event's
	// envelope time. It never moves; UpdatedAt advances with every event.
	CreatedAt time.Time                `json:"createdAt"`
	UpdatedAt time.Time                `json:"updatedAt"`
	Model     contracts.ModelSelection `json:"model"`
	AutoMode  bool                     `json:"autoMode"`
	// AutoApprovedModels is the thread's own auto-mode allowlist, keyed by
	// harness. Empty means the thread inherits the environment's approved models.
	AutoApprovedModels map[string][]string `json:"autoApprovedModels,omitempty"`
	// AutopilotModels is the thread's own list of models Autopilot may pick,
	// replacing Settings' list on this thread only. Nil means inherit; the
	// per-model Disabled flag is honored here as anywhere else.
	AutopilotModels []contracts.AutopilotModel `json:"autopilotModels,omitempty"`
	// CompactedTurn is the last turn that ran from the history digest instead
	// of the session holding the whole conversation. Zero means none did.
	CompactedTurn int `json:"compactedTurn,omitempty"`
	// StatusPeriodSeconds is how often a running turn posts a workflow status
	// report into the thread. Zero means off.
	StatusPeriodSeconds int  `json:"statusPeriodSeconds"`
	PeerMailbox         bool `json:"peerMailbox"`
	// AutopilotOff opts this thread out of Autopilot, whatever the environment
	// setting. A thread starts with Autopilot on, so it follows that setting.
	AutopilotOff bool `json:"autopilotOff,omitempty"`
	// Leads is the stored orchestrator team size; zero means one. Read it
	// through LeadCount.
	Leads int `json:"leads"`
	// LeadRuntimes holds per-lead runtime overrides, indexed by lead. A missing
	// entry means the lead inherits the orchestrator role. Read through
	// LeadRuntimeFor.
	LeadRuntimes []contracts.LeadRuntime `json:"leadRuntimes,omitempty"`
	// SoloRuntime is the thread's solo override: one agent on one harness, no
	// orchestrator team. Nil means orchestrator mode. Read through Solo.
	SoloRuntime *contracts.LeadRuntime `json:"soloRuntime,omitempty"`
	// PlanRuntimes is the thread's plan panel: planners that draft a plan and
	// never change the repository. One entry is a solo plan, several a
	// multi-model plan. Empty means not a plan thread. Read through Planning.
	PlanRuntimes []contracts.LeadRuntime `json:"planRuntimes,omitempty"`
	// DesignRuntime is the thread's design runtime: one designer that answers
	// with mermaid and never changes the repository. Nil means not a design
	// thread. Read through Designing.
	DesignRuntime *contracts.LeadRuntime `json:"designRuntime,omitempty"`
	// Designers is how many designers a design turn wants; zero means one.
	// Read it through DesignerCount.
	Designers int `json:"designers,omitempty"`
	// Interview marks a solo thread as a PR interview: the agent speaks as the
	// pull request the thread's branch makes against the default branch. Only a
	// solo thread can hold it; clearing solo mode clears it.
	Interview bool `json:"interview,omitempty"`
	// Ralph marks a solo thread whose turns loop: each turn re-runs its request
	// in fresh passes until the agent prints the done marker or the cap is hit.
	// Only a solo thread can hold it; clearing solo mode clears it.
	Ralph bool `json:"ralph,omitempty"`
	// ReviewURL is the pull or merge request an interview was opened on; its
	// head is checked out in the thread's worktree. Empty for the project's branch.
	ReviewURL string `json:"reviewUrl,omitempty"`
	// Checkouts are the review's requests after the first, each in a worktree of
	// its own; the first request is Worktree. Empty for a review of one request.
	// Read the whole list through ReviewRequests.
	Checkouts []contracts.Checkout `json:"checkouts,omitempty"`
	// ReviewAgents is how many reviewers read the request in parallel before the
	// solo agent merges their notes. 0 and 1 both mean one reviewer.
	ReviewAgents int `json:"reviewAgents,omitempty"`
	// RoleRuntimes holds thread-scoped runtime overrides keyed by role id. They
	// win over the daemon-wide settings.RoleConfig for this thread only, so two
	// concurrent turns can run different runtimes. Read through RoleRuntimeFor.
	RoleRuntimes map[string]contracts.LeadRuntime `json:"roleRuntimes,omitempty"`
	// ParentThreadID is set on a subthread: the thread that started it. Its
	// presence is also the depth check — a subthread starts no subthreads.
	ParentThreadID contracts.ThreadID `json:"parentThreadId,omitempty"`
	// PipelineFrom is the previous stage of a plan → build → review pipeline:
	// the thread whose output this one carries on. Fixed at creation.
	PipelineFrom contracts.ThreadID `json:"pipelineFrom,omitempty"`
	// WorkflowFrom is the thread showing the workflow run that opened this stage.
	WorkflowFrom contracts.ThreadID `json:"workflowFrom,omitempty"`
	// Owner records who started the thread: the user or an orchestrator. It
	// is fixed at creation. Empty means the user — logs recorded before
	// owners existed carry no value.
	Owner contracts.ThreadOwner `json:"owner,omitempty"`
	// Worktree is the checkout the thread's agents run in, when the project is
	// a git repository. Nil means the project's own path.
	Worktree *contracts.WorktreeRef `json:"worktree,omitempty"`
	// Subthreads lists the threads this one started, in start order.
	Subthreads []contracts.ThreadID `json:"subthreads,omitempty"`
	// Waiting is the thread's armed schedule: the prompt to run once its
	// dependencies finish. Nil while no schedule is set, or once it has fired
	// or been cancelled.
	Waiting *contracts.ScheduleSpec `json:"waiting,omitempty"`
	// TriggeredFrom records the dependencies that fired the thread's last
	// scheduled turn. It stays readable after the turn ends; a later trigger
	// overwrites it.
	TriggeredFrom []contracts.ThreadID `json:"triggeredFrom,omitempty"`
	// ControlledBy names the thread that controls this one — it relaunches the
	// thread while it stays in charge. Empty means the user runs it.
	ControlledBy contracts.ThreadID `json:"controlledBy,omitempty"`
	// WorkflowRun is the id of the workflow run this thread shows: the one its
	// composer started or the one it was opened for. Empty for an ordinary
	// thread. The run itself lives in the workflow store.
	WorkflowRun string `json:"workflowRun,omitempty"`
	// ArtifactHead is the hash of the latest record in the artifact ledger this
	// thread roots: a pipeline ledger is named by its first stage's thread id.
	ArtifactHead string    `json:"artifactHead,omitempty"`
	Messages     []Message `json:"messages"`
	// Checkpoints are the workspace snapshots of recent turns, oldest first,
	// capped at contracts.MaxCheckpoints.
	Checkpoints []contracts.Checkpoint `json:"checkpoints,omitempty"`
	// Tasks is the agreed task list, in the order the leads added them.
	Tasks []TaskItem `json:"tasks"`
	// PullRequests lists the pull requests this thread opened, in the order they
	// were first seen. Keyed by URL.
	PullRequests []contracts.PullRequestRef `json:"pullRequests,omitempty"`

	// Turn counts turn-opening messages — the user's own and the
	// controller's relaunches: the turn spend currently accrues to.
	Turn  int         `json:"turn"`
	Turns []TurnUsage `json:"turns"`

	Agents     map[contracts.AgentID]contracts.Agent      `json:"agents"`
	AgentOrder []contracts.AgentID                        `json:"agentOrder"`
	Usage      map[contracts.AgentID]contracts.AgentUsage `json:"usage"`
	// Steps is every model step's spend per agent, newest last (bounded).
	Steps   map[contracts.AgentID][]UsageStep `json:"steps"`
	Mailbox []MailboxMessage                  `json:"mailbox"`

	ReviewComments []ReviewComment `json:"reviewComments"`
	// ReviewThreads are reviewer comment threads with agent replies, oldest first.
	ReviewThreads []ReviewThread `json:"reviewThreads"`
	// ReviewFixes are the fixes a review handed off, oldest first: which
	// findings went to which thread. A finding handed off again appears again;
	// the newest entry is its current fix.
	ReviewFixes []contracts.ReviewFixLinked `json:"reviewFixes,omitempty"`
	// ReviewPublished are the findings posted to the request under review,
	// oldest first. A key is in it once.
	ReviewPublished []contracts.ReviewFindingPublished `json:"reviewPublished,omitempty"`

	// Questions are the agent questions asked of the human, oldest first.
	Questions []Question `json:"questions"`

	// Shared is the thread's context hub: each key is a card's title and each
	// value its text. SharedAuthors names the agent that last wrote a key; an
	// empty author is the orchestrator.
	Shared        map[string]string            `json:"shared"`
	SharedOrder   []string                     `json:"sharedOrder"`
	SharedAuthors map[string]contracts.AgentID `json:"sharedAuthors"`

	Version int64 `json:"version"`
}

// ReviewComment is a human line comment on the diff. Submitted comments were
// handed to the team in a review turn and stay listed for reference.
type ReviewComment struct {
	contracts.ReviewCommentAdded
	Submitted bool `json:"submitted"`
}

// ReviewThread is a reviewer's comment thread on a diff range. The reviewer
// who opened it is the only one who may change its status; any agent may reply.
type ReviewThread struct {
	ID        string                 `json:"id"`
	File      string                 `json:"file"`
	Line      int                    `json:"line"`
	EndLine   int                    `json:"endLine"`
	Side      string                 `json:"side,omitempty"`
	Body      string                 `json:"body"`
	AuthorID  contracts.AgentID      `json:"authorId"`
	Status    contracts.ReviewStatus `json:"status"`
	Replies   []ReviewReply          `json:"replies"`
	OpenedAt  time.Time              `json:"openedAt"`
	UpdatedAt time.Time              `json:"updatedAt"`
}

// ReviewReply is one agent's reply on a review thread.
type ReviewReply struct {
	AuthorID contracts.AgentID `json:"authorId"`
	Body     string            `json:"body"`
	At       time.Time         `json:"at"`
}

// reviewThreadIndex returns the position of a review thread, or -1.
func (s *ThreadState) reviewThreadIndex(id string) int {
	for i := range s.ReviewThreads {
		if s.ReviewThreads[i].ID == id {
			return i
		}
	}
	return -1
}

// taskIndex returns the position of a named task, or -1.
func (s *ThreadState) taskIndex(name string) int {
	for i := range s.Tasks {
		if s.Tasks[i].Name == name {
			return i
		}
	}
	return -1
}

// LeadRuntimeFor is lead i's runtime override; the zero value inherits.
func (s *ThreadState) LeadRuntimeFor(i int) contracts.LeadRuntime {
	if i < 0 || i >= len(s.LeadRuntimes) {
		return contracts.LeadRuntime{}
	}
	return s.LeadRuntimes[i]
}

// RoleRuntimeFor is the thread's override for role, if one was set. An empty
// result means the role inherits settings and its built-in default.
func (s *ThreadState) RoleRuntimeFor(role contracts.RoleID) (contracts.LeadRuntime, bool) {
	rt, ok := s.RoleRuntimes[string(role)]
	return rt, ok
}

// LeadCount is the number of orchestrators leading the thread's turns.
func (s *ThreadState) LeadCount() int {
	if s.Leads < 1 {
		return 1
	}
	return s.Leads
}

// LastTurnEndedAt is when a lead last reached a terminal status: the
// thread's newest completed turn. Zero for drafts and pre-tracking logs.
func (s *ThreadState) LastTurnEndedAt() time.Time {
	var last time.Time
	for _, t := range s.Turns {
		if !t.EndedAt.IsZero() && t.EndedAt.After(last) {
			last = t.EndedAt
		}
	}
	return last
}

// Solo reports whether the thread runs in solo mode: one agent on one
// harness, no orchestrator team.
func (s *ThreadState) Solo() bool { return s.SoloRuntime != nil }

// Planning reports whether the thread is a plan thread: its turns draft a plan
// and change nothing.
func (s *ThreadState) Planning() bool { return len(s.PlanRuntimes) > 0 }

// Designing reports whether the thread is a design thread: its turns draw
// mermaid diagrams and change nothing.
func (s *ThreadState) Designing() bool { return s.DesignRuntime != nil }

// DesignerCount is how many designers a design turn wants. A thread with no
// count set — every design thread before collaborative design — has one.
func (s *ThreadState) DesignerCount() int {
	if s.Designers < 1 {
		return 1
	}
	return s.Designers
}

// sharesWorktree reports whether the thread's checkout belongs to another
// thread: the build a pipeline review reads, or the parent of a subthread
// started before subthreads owned their worktree.
func (s *ThreadState) sharesWorktree() bool {
	return s.Worktree != nil && s.Worktree.Inherited
}

// Mode is what the thread is for, read from its runtimes, so a thread that
// switches plan or design mode off moves to implement with it.
func (s *ThreadState) Mode() contracts.ThreadMode {
	switch {
	case s.Designing():
		return contracts.ModeDesign
	case s.Planning():
		return contracts.ModePlan
	case s.Interview:
		return contracts.ModeReview
	default:
		return contracts.ModeImplement
	}
}

// NewThreadState returns an empty read model for a thread.
func NewThreadState(id contracts.ThreadID) *ThreadState {
	return &ThreadState{
		ID:            id,
		Agents:        make(map[contracts.AgentID]contracts.Agent),
		Usage:         make(map[contracts.AgentID]contracts.AgentUsage),
		Steps:         make(map[contracts.AgentID][]UsageStep),
		Shared:        make(map[string]string),
		SharedAuthors: make(map[string]contracts.AgentID),
		RoleRuntimes:  make(map[string]contracts.LeadRuntime),
	}
}

// ThreadUsage rolls up orchestrator vs subagent spend, plus a per-agent listing.
func (s *ThreadState) ThreadUsage() contracts.ThreadUsage {
	var out contracts.ThreadUsage
	for _, id := range s.AgentOrder {
		attributed := s.Usage[id]
		if attributed.AgentID == "" {
			attributed.AgentID = id
			attributed.Role = s.Agents[id].Role
		}
		if s.Agents[id].IsOrchestrator() {
			out.Orchestrator = out.Orchestrator.Add(attributed.Usage)
		} else {
			out.Subagents = out.Subagents.Add(attributed.Usage)
		}
		out.ByAgent = append(out.ByAgent, attributed)
	}
	return out
}

// turnFor returns the rollup for a turn, creating it on first use.
func (s *ThreadState) turnFor(turn int) *TurnUsage {
	for i := range s.Turns {
		if s.Turns[i].Turn == turn {
			return &s.Turns[i]
		}
	}
	s.Turns = append(s.Turns, TurnUsage{Turn: turn, Agents: map[contracts.AgentID]contracts.TokenUsage{}})
	return &s.Turns[len(s.Turns)-1]
}

// endRun stamps the end of an agent's latest run. The run belongs to the turn
// that dispatched it, which is not always the current one: a subagent can finish
// after a later turn has opened.
func (s *ThreadState) endRun(agent contracts.AgentID, at time.Time) {
	for i := len(s.Turns) - 1; i >= 0; i-- {
		run, ok := s.Turns[i].Runs[agent]
		if !ok {
			continue
		}
		run.EndedAt = at
		s.Turns[i].Runs[agent] = run
		return
	}
}

// HasPullRequest reports whether the thread already tracks the request at url.
func (s *ThreadState) HasPullRequest(url string) bool {
	for _, ref := range s.PullRequests {
		if ref.URL == url {
			return true
		}
	}
	return false
}

// ReviewRequests lists the requests a review reads, the first one (its own
// worktree and ReviewURL) before the rest. It is empty for a review with no
// worktree, which reads the project's own branch.
func (s *ThreadState) ReviewRequests() []contracts.Checkout {
	if s.Worktree == nil {
		return nil
	}
	out := make([]contracts.Checkout, 0, 1+len(s.Checkouts))
	out = append(out, contracts.Checkout{URL: s.ReviewURL, Worktree: *s.Worktree})
	return append(out, s.Checkouts...)
}

// ReviewBase is the branch an interview compares against: the one its worktree
// was cut to land on, so a pull request targeting "release" is read against
// release. Empty means the remote default branch.
func (s *ThreadState) ReviewBase() string {
	if s.Worktree == nil {
		return ""
	}
	return s.Worktree.Base
}

// PublishedURL is the forge comment a finding was posted as, or "" when it has
// not been published.
func (s *ThreadState) PublishedURL(key string) string {
	for _, p := range s.ReviewPublished {
		if p.Key == key {
			return p.URL
		}
	}
	return ""
}

// Clone returns a deep copy so readers cannot race the engine's worker.
func (s *ThreadState) Clone() *ThreadState {
	c := *s
	if s.LastSeenAt != nil {
		at := *s.LastSeenAt
		c.LastSeenAt = &at
	}
	c.Messages = append([]Message(nil), s.Messages...)
	c.Checkpoints = append([]contracts.Checkpoint(nil), s.Checkpoints...)
	for i, m := range c.Messages {
		if len(m.Images) > 0 {
			c.Messages[i].Images = append([]contracts.ImageRef(nil), m.Images...)
		}
	}
	c.AgentOrder = append([]contracts.AgentID(nil), s.AgentOrder...)
	c.SharedOrder = append([]string(nil), s.SharedOrder...)
	c.Mailbox = append([]MailboxMessage(nil), s.Mailbox...)
	c.ReviewComments = append([]ReviewComment(nil), s.ReviewComments...)
	c.ReviewThreads = make([]ReviewThread, len(s.ReviewThreads))
	for i, t := range s.ReviewThreads {
		c.ReviewThreads[i] = t
		c.ReviewThreads[i].Replies = append([]ReviewReply(nil), t.Replies...)
	}
	c.ReviewFixes = make([]contracts.ReviewFixLinked, len(s.ReviewFixes))
	for i, f := range s.ReviewFixes {
		c.ReviewFixes[i] = f
		c.ReviewFixes[i].Findings = append([]contracts.ReviewFinding(nil), f.Findings...)
	}
	c.ReviewPublished = append([]contracts.ReviewFindingPublished(nil), s.ReviewPublished...)
	c.Checkouts = append([]contracts.Checkout(nil), s.Checkouts...)
	c.Questions = append([]Question(nil), s.Questions...)
	c.Subthreads = append([]contracts.ThreadID(nil), s.Subthreads...)
	if s.Waiting != nil {
		waiting := *s.Waiting
		waiting.DependsOn = append([]contracts.ThreadID(nil), s.Waiting.DependsOn...)
		c.Waiting = &waiting
	}
	c.TriggeredFrom = append([]contracts.ThreadID(nil), s.TriggeredFrom...)
	c.PullRequests = append([]contracts.PullRequestRef(nil), s.PullRequests...)
	c.AutopilotModels = cloneAutopilotModels(s.AutopilotModels)
	c.LeadRuntimes = append([]contracts.LeadRuntime(nil), s.LeadRuntimes...)
	if s.SoloRuntime != nil {
		rt := *s.SoloRuntime
		c.SoloRuntime = &rt
	}
	c.PlanRuntimes = append([]contracts.LeadRuntime(nil), s.PlanRuntimes...)
	if s.DesignRuntime != nil {
		rt := *s.DesignRuntime
		c.DesignRuntime = &rt
	}
	c.RoleRuntimes = make(map[string]contracts.LeadRuntime, len(s.RoleRuntimes))
	for k, v := range s.RoleRuntimes {
		c.RoleRuntimes[k] = v
	}
	c.Tasks = append([]TaskItem(nil), s.Tasks...)
	c.Turns = make([]TurnUsage, len(s.Turns))
	for i, t := range s.Turns {
		c.Turns[i] = TurnUsage{
			Turn:       t.Turn,
			At:         t.At,
			AgentOrder: append([]contracts.AgentID(nil), t.AgentOrder...),
			Agents:     make(map[contracts.AgentID]contracts.TokenUsage, len(t.Agents)),
			EndedAt:    t.EndedAt,
			Failed:     t.Failed,
		}
		for k, v := range t.Agents {
			c.Turns[i].Agents[k] = v
		}
		if t.Runs != nil {
			c.Turns[i].Runs = make(map[contracts.AgentID]AgentRun, len(t.Runs))
			for k, v := range t.Runs {
				c.Turns[i].Runs[k] = v
			}
		}
	}
	c.Steps = make(map[contracts.AgentID][]UsageStep, len(s.Steps))
	for k, v := range s.Steps {
		c.Steps[k] = append([]UsageStep(nil), v...)
	}
	c.Agents = make(map[contracts.AgentID]contracts.Agent, len(s.Agents))
	for k, v := range s.Agents {
		c.Agents[k] = v
	}
	c.Usage = make(map[contracts.AgentID]contracts.AgentUsage, len(s.Usage))
	for k, v := range s.Usage {
		c.Usage[k] = v
	}
	c.Shared = make(map[string]string, len(s.Shared))
	for k, v := range s.Shared {
		c.Shared[k] = v
	}
	c.SharedAuthors = make(map[string]contracts.AgentID, len(s.SharedAuthors))
	for k, v := range s.SharedAuthors {
		c.SharedAuthors[k] = v
	}
	return &c
}
