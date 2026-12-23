package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// Project applies a single event to the read model. It is pure and idempotent
// with respect to event ordering: replaying the same log yields the same state.
func Project(s *ThreadState, e contracts.Event) error {
	switch p := e.Payload.(type) {
	case contracts.ThreadCreated:
		s.Exists = true
		s.Title = p.Title
		s.ProjectID = p.ProjectID
		s.General = p.General
		s.ParentThreadID = p.ParentThreadID
		s.PipelineFrom = p.PipelineFrom
		s.WorkflowFrom = p.WorkflowFrom
		// The event owner is stored as-is: pre-owner logs replay with an
		// empty owner, which reads as the user.
		s.Owner = p.Owner
		s.Worktree = p.Worktree
		s.Checkouts = p.Checkouts
		s.Draft = p.Draft
		s.Description = p.Description
		s.Issue = p.Issue
		s.Handoff = p.Handoff
		// Submission time is stamped from the envelope, unconditionally: a
		// provisional thread's in-memory preview gives way to the durable
		// event time, so the live read model and a replay of the same log
		// agree.
		s.CreatedAt = e.At

	case contracts.ThreadDescribed:
		s.Description = p.Description

	case contracts.DraftStarted:
		s.Draft = false

	case contracts.WorktreeAttached:
		ref := p.Worktree
		s.Worktree = &ref

	case contracts.WorktreeDetached:
		s.Worktree = nil

	case contracts.CheckoutDetached:
		var kept []contracts.Checkout
		for _, c := range s.Checkouts {
			if c.Worktree.Path != p.Path {
				kept = append(kept, c)
			}
		}
		s.Checkouts = kept
		if kept == nil && !s.Interview {
			s.ReviewURL = ""
		}

	case contracts.WorktreeReplaced:
		ref := p.Worktree
		s.Worktree = &ref

	case contracts.ThreadRenamed:
		s.Title = p.Title

	case contracts.ThreadDeleted:
		s.Exists = false
		s.Deleted = true

	case contracts.ThreadScheduled:
		spec := contracts.ScheduleSpec{Prompt: p.Prompt, DependsOn: append([]contracts.ThreadID(nil), p.DependsOn...)}
		s.Waiting = &spec

	case contracts.ThreadTriggered:
		s.Waiting = nil
		s.TriggeredFrom = append([]contracts.ThreadID(nil), p.DependsOn...)

	case contracts.ThreadScheduleCancelled:
		s.Waiting = nil

	case contracts.ThreadControlled:
		s.ControlledBy = p.Controller

	case contracts.WorkflowRunSet:
		s.WorkflowRun = p.RunID

	case contracts.ArtifactHeadSet:
		s.ArtifactHead = p.Head

	case contracts.MessageSent:
		at := e.At
		if !p.At.IsZero() {
			at = p.At
		}
		msg := Message{ID: p.MessageID, Author: p.Author, Text: p.Text, At: at, Turn: s.Turn}
		if len(p.Images) > 0 {
			msg.Images = append([]contracts.ImageRef(nil), p.Images...)
		}
		// A user message opens a turn, and so does a message authored by the
		// thread's controller — a relaunch is a real turn, with its own prompt
		// and its own spend. Steering and reports stay in the current one.
		if p.Author == "user" || (s.ControlledBy != "" && p.Author == string(s.ControlledBy)) {
			s.Turn++
			msg.Turn = s.Turn
			s.turnFor(s.Turn).At = at
		}
		s.Messages = append(s.Messages, msg)
		if d := p.Autopilot; d != nil && d.Kind == contracts.DecisionCompact && d.Action == contracts.CompactDigest && d.Applied {
			s.CompactedTurn = s.Turn
		}

	case contracts.CheckpointCaptured:
		s.applyCheckpoint(p, e.At)

	case contracts.ThreadRewound:
		// Replay truncates; earlier events are never edited. Usage totals are
		// deliberately kept: money already spent stays spent.
		cut := len(s.Messages)
		for i, m := range s.Messages {
			if m.ID == p.ToMessageID {
				cut = i
				break
			}
		}
		s.Messages = s.Messages[:cut]
		s.Turns = slices.DeleteFunc(s.Turns, func(t TurnUsage) bool { return t.Turn >= p.Turn })
		s.Checkpoints = slices.DeleteFunc(s.Checkpoints, func(c contracts.Checkpoint) bool { return c.Turn >= p.Turn })
		s.Turn = p.Turn - 1
		if s.CompactedTurn >= p.Turn {
			s.CompactedTurn = 0
		}
		s.UpdatedAt = e.At

	case contracts.SteeringInjected:
		// Steering is transcript and graph history; the read model keeps the
		// queued message, not its delivery.
	case contracts.SteeringConsumed:
		consumed := make(map[string]bool, len(p.MessageIDs))
		for _, id := range p.MessageIDs {
			consumed[id] = true
		}
		for i := range s.Messages {
			if consumed[s.Messages[i].ID] {
				s.Messages[i].Consumed = true
			}
		}

	case contracts.ModelSet:
		s.Model = p.Selection

	case contracts.AutoModeSet:
		s.AutoMode = p.Enabled

	case contracts.AutoApprovedModelsSet:
		s.AutoApprovedModels = cloneHarnessModels(p.Models)

	case contracts.AutopilotModelsSet:
		s.AutopilotModels = cloneAutopilotModels(p.Models)

	case contracts.ArchiveSet:
		s.Archived = p.Archived

	case contracts.GroupSet:
		s.Group = p.Group

	case contracts.ThreadSeen:
		// Copy the stamp to a local before taking its address: e.At belongs to
		// the shared event envelope and must not be aliased into the state.
		if s.LastSeenAt == nil || e.At.After(*s.LastSeenAt) {
			at := e.At
			s.LastSeenAt = &at
		}

	case contracts.StatusPeriodSet:
		s.StatusPeriodSeconds = p.PeriodSeconds

	case contracts.PeerMailboxSet:
		s.PeerMailbox = p.Enabled

	case contracts.AutopilotSet:
		s.AutopilotOff = !p.Enabled

	case contracts.LeadsSet:
		s.Leads = p.Count

	case contracts.ReviewFixLinked:
		s.ReviewFixes = append(s.ReviewFixes, p)

	case contracts.ReviewFindingPublished:
		s.ReviewPublished = append(s.ReviewPublished, p)

	case contracts.PRTracked:
		if !s.HasPullRequest(p.PullRequest.URL) {
			s.PullRequests = append(s.PullRequests, p.PullRequest)
		}

	case contracts.LeadRuntimeSet:
		for len(s.LeadRuntimes) <= p.Index {
			s.LeadRuntimes = append(s.LeadRuntimes, contracts.LeadRuntime{})
		}
		s.LeadRuntimes[p.Index] = p.Runtime

	case contracts.SoloRuntimeSet:
		if p.Runtime.Harness == "" {
			s.SoloRuntime = nil
			s.Ralph = false
			reviewOff(s)
		} else {
			rt := p.Runtime
			s.SoloRuntime = &rt
		}

	case contracts.PlanRuntimeSet:
		s.PlanRuntimes = append([]contracts.LeadRuntime(nil), p.Runtimes...)

	case contracts.DesignRuntimeSet:
		if p.Runtime.Harness == "" {
			s.DesignRuntime = nil
			s.Designers = 0
		} else {
			rt := p.Runtime
			s.DesignRuntime = &rt
			s.Designers = p.Designers
		}
	case contracts.RalphSet:
		s.Ralph = p.Enabled

	case contracts.InterviewSet:
		if !p.Enabled {
			reviewOff(s)
			break
		}
		s.Interview = true
		s.ReviewURL = p.URL
		s.Checkouts = p.Checkouts
		s.ReviewAgents = p.Agents

	case contracts.RoleRuntimeSet:
		if s.RoleRuntimes == nil {
			s.RoleRuntimes = make(map[string]contracts.LeadRuntime)
		}
		s.RoleRuntimes[string(p.Role)] = p.Runtime

	case contracts.SubthreadSpawned:
		s.Subthreads = append(s.Subthreads, p.ThreadID)

	case contracts.TaskAdded:
		s.Tasks = append(s.Tasks, TaskItem{Name: p.Name, Title: p.Title, Status: contracts.TaskTodo, DependsOn: p.DependsOn})

	case contracts.TaskStatusChanged:
		if i := s.taskIndex(p.Name); i >= 0 {
			s.Tasks[i].Status = p.Status
		}

	case contracts.TaskDispatched:
		if _, exists := s.Agents[p.AgentID]; !exists {
			s.AgentOrder = append(s.AgentOrder, p.AgentID)
		}
		// A lead is dispatched again every turn under the same id: its harness
		// session carries over, and the run decides whether to resume it.
		prev := s.Agents[p.AgentID]
		babysit := p.Babysit
		if babysit == "" {
			babysit = prev.Babysit
		}
		// A babysitter dispatched ahead of its executor names an agent that is
		// not in state yet; when that agent arrives, pair it here instead.
		// Only an executor pairs this way, and an already-paired babysitter
		// is never re-paired onto a later name reuse.
		if babysit == "" && p.Role == contracts.RoleExecutor {
			for _, id := range s.AgentOrder {
				if id == p.AgentID {
					continue
				}
				a, ok := s.Agents[id]
				if ok && a.Role == contracts.RoleBabysitter && a.Babysit != "" && !pairedBabysitter(s, id) && namesAgent(a.Babysit, p.Name, p.AgentID) {
					babysit = agentRef(a)
					break
				}
			}
		}
		s.Agents[p.AgentID] = contracts.Agent{
			ID:            p.AgentID,
			ParentAgentID: p.ParentAgentID,
			Name:          p.Name,
			ThreadID:      e.ThreadID,
			Role:          p.Role,
			Harness:       p.Harness,
			Task:          p.Task,
			Model:         p.Model,
			PipelineID:    p.PipelineID,
			DependsOn:     p.DependsOn,
			Babysit:       babysit,
			Status:        contracts.AgentPending,
			StartedAt:     e.At,

			HarnessSession:    prev.HarnessSession,
			SessionHarness:    prev.SessionHarness,
			SessionModel:      prev.SessionModel,
			SessionStaticHash: prev.SessionStaticHash,
			SessionCovers:     prev.SessionCovers,
		}
		// A babysitter's paired executor learns its babysitter as soon as the
		// executor row exists, whichever order the two were dispatched in.
		// Only an executor pairs: a ref naming a babysitter, a reviewer or
		// any other role records no pairing on either row. A ref naming
		// nobody yet stays recorded, waiting for its executor to arrive.
		if p.Babysit != "" && p.Role == contracts.RoleBabysitter {
			if id, ok := s.agentByRef(p.Babysit, p.AgentID); ok {
				if s.Agents[id].Role == contracts.RoleExecutor {
					executor := s.Agents[id]
					executor.Babysit = agentRef(s.Agents[p.AgentID])
					s.Agents[id] = executor
				} else {
					row := s.Agents[p.AgentID]
					row.Babysit = ""
					s.Agents[p.AgentID] = row
				}
			}
		}
		if s.Turn > 0 {
			turn := s.turnFor(s.Turn)
			if turn.Runs == nil {
				turn.Runs = make(map[contracts.AgentID]AgentRun)
			}
			turn.Runs[p.AgentID] = AgentRun{StartedAt: e.At}
		}

	case contracts.AgentStatusChanged:
		a, ok := s.Agents[p.AgentID]
		if !ok {
			return fmt.Errorf("project: status for unknown agent %q", p.AgentID)
		}
		a.Status = p.Status
		a.Reason = p.Reason
		if p.Status.Terminal() {
			t := e.At
			a.EndedAt = &t
			s.endRun(p.AgentID, e.At)
			// A lead finishing is the team finishing the turn; keep the latest one.
			if a.IsOrchestrator() && s.Turn > 0 {
				turn := s.turnFor(s.Turn)
				turn.EndedAt = e.At
				if p.Status != contracts.AgentSucceeded {
					turn.Failed = true
				}
			}
		}
		s.Agents[p.AgentID] = a

	case contracts.AgentModelObserved:
		a, ok := s.Agents[p.AgentID]
		if !ok {
			return fmt.Errorf("project: model for unknown agent %q", p.AgentID)
		}
		a.Model = p.Model
		s.Agents[p.AgentID] = a

	case contracts.AgentSessionObserved:
		a, ok := s.Agents[p.AgentID]
		if !ok {
			return fmt.Errorf("project: session for unknown agent %q", p.AgentID)
		}
		a.HarnessSession = p.Session
		a.SessionHarness = p.Harness
		a.SessionModel = p.Model
		a.SessionStaticHash = p.StaticHash
		a.SessionCovers = p.Covers
		s.Agents[p.AgentID] = a

	case contracts.UsageRecorded:
		cur := s.Usage[p.AgentID]
		cur.AgentID = p.AgentID
		cur.Role = p.Role
		cur.Usage = cur.Usage.Add(p.Usage)
		s.Usage[p.AgentID] = cur

		turn := s.turnFor(p.Turn)
		if _, seen := turn.Agents[p.AgentID]; !seen {
			turn.AgentOrder = append(turn.AgentOrder, p.AgentID)
		}
		turn.Agents[p.AgentID] = turn.Agents[p.AgentID].Add(p.Usage)

		// Keep the individual model steps for the agent's drill-in, bounded so a
		// long session cannot grow without limit.
		steps := append(s.Steps[p.AgentID], UsageStep{At: e.At, Usage: p.Usage})
		if len(steps) > 200 {
			steps = steps[len(steps)-200:]
		}
		s.Steps[p.AgentID] = steps

	case contracts.SharedContextSet:
		if p.Removed {
			delete(s.Shared, p.Key)
			delete(s.SharedAuthors, p.Key)
			s.SharedOrder = slices.DeleteFunc(slices.Clone(s.SharedOrder), func(k string) bool { return k == p.Key })
			break
		}
		if _, exists := s.Shared[p.Key]; !exists {
			s.SharedOrder = append(s.SharedOrder, p.Key)
		}
		s.Shared[p.Key] = p.Value
		s.SharedAuthors[p.Key] = p.AuthorID

	case contracts.MailboxPosted:
		s.Mailbox = append(s.Mailbox, MailboxMessage{From: p.From, To: p.To, Kind: p.Kind, Body: p.Body, At: e.At, Turn: s.Turn})
		if overflow := len(s.Mailbox) - maxMailboxEntries; overflow > 0 {
			s.Mailbox = append([]MailboxMessage(nil), s.Mailbox[overflow:]...)
		}

	case contracts.ReviewCommentAdded:
		if p.EndLine == 0 {
			p.EndLine = p.Line
		}
		s.ReviewComments = append(s.ReviewComments, ReviewComment{ReviewCommentAdded: p})

	case contracts.ReviewCommentsSubmitted:
		sent := make(map[string]bool, len(p.CommentIDs))
		for _, id := range p.CommentIDs {
			sent[id] = true
		}
		for i := range s.ReviewComments {
			if sent[s.ReviewComments[i].ID] {
				s.ReviewComments[i].Submitted = true
			}
		}

	case contracts.ReviewThreadOpened:
		c := p.ReviewCommentAdded
		if c.EndLine == 0 {
			c.EndLine = c.Line
		}
		s.ReviewThreads = append(s.ReviewThreads, ReviewThread{
			ID: c.ID, File: c.File, Line: c.Line, EndLine: c.EndLine, Side: c.Side,
			Body: c.Body, AuthorID: c.AuthorID, Status: contracts.ReviewStatusOpen,
			OpenedAt: c.CreatedAt, UpdatedAt: c.CreatedAt,
		})

	case contracts.ReviewThreadReplied:
		i := s.reviewThreadIndex(p.ThreadID)
		if i < 0 {
			return fmt.Errorf("project: reply to unknown review thread %q", p.ThreadID)
		}
		t := &s.ReviewThreads[i]
		t.Replies = append(t.Replies, ReviewReply{AuthorID: p.AuthorID, Body: p.Body, At: p.CreatedAt})
		t.UpdatedAt = p.CreatedAt

	case contracts.ReviewThreadStatusChanged:
		i := s.reviewThreadIndex(p.ThreadID)
		if i < 0 {
			return fmt.Errorf("project: status for unknown review thread %q", p.ThreadID)
		}
		t := &s.ReviewThreads[i]
		t.Status = p.Status
		t.UpdatedAt = p.CreatedAt
		if body := strings.TrimSpace(p.Body); body != "" {
			t.Replies = append(t.Replies, ReviewReply{AuthorID: p.AuthorID, Body: p.Body, At: p.CreatedAt})
		}

	case contracts.QuestionAsked:
		s.Questions = append(s.Questions, Question{QuestionAsked: p, Status: QuestionPending, At: e.At})
		s.trimQuestions()

	case contracts.QuestionClosed:
		q := s.question(p.QuestionID)
		if q == nil {
			return fmt.Errorf("project: close for unknown question %q", p.QuestionID)
		}
		q.Status = QuestionClosedStatus
		if p.Answered {
			q.Status = QuestionAnswered
		}
		q.Selected = p.Selected
		q.Text = p.Text
		q.Reason = p.Reason

	default:
		return fmt.Errorf("project: unknown event payload %T", e.Payload)
	}
	// A view is not activity: recording it must not reshuffle the recency list,
	// so ThreadSeen leaves UpdatedAt alone. Version still advances — that is
	// why the bump sits after the switch instead of an early return.
	if _, isSeen := e.Payload.(contracts.ThreadSeen); !isSeen {
		s.UpdatedAt = e.At
	}
	s.Version = e.Seq
	return nil
}

// applyCheckpoint merges one captured phase into its checkpoint. A baseline
// creates the entry; a result finalizes it. A result whose baseline has fallen
// out of the capped read model is appended on its own, so the log and the
// read model agree on what was captured.
func (s *ThreadState) applyCheckpoint(p contracts.CheckpointCaptured, at time.Time) {
	idx := -1
	for i := range s.Checkpoints {
		if s.Checkpoints[i].ID == p.CheckpointID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.Checkpoints = append(s.Checkpoints, contracts.Checkpoint{
			ID: p.CheckpointID, Turn: p.Turn, AnchorMessageID: p.AnchorMessageID,
		})
		idx = len(s.Checkpoints) - 1
		if len(s.Checkpoints) > contracts.MaxCheckpoints {
			s.Checkpoints = s.Checkpoints[len(s.Checkpoints)-contracts.MaxCheckpoints:]
			idx = len(s.Checkpoints) - 1
		}
	}
	c := &s.Checkpoints[idx]
	c.CapturedAt = at
	switch p.Phase {
	case contracts.CheckpointBaseline:
		c.BaselineRef = p.Ref
		c.BaselineTree = p.Tree
	case contracts.CheckpointResult:
		c.Ref = p.Ref
		c.Tree = p.Tree
		c.Files = p.Files
		c.Additions = p.Additions
		c.Deletions = p.Deletions
		c.Error = p.Error
		c.Ready = p.Error == ""
	}
}

// cloneHarnessModels copies a per-harness allowlist so projected state never
// aliases the event payload. An empty input projects to nil ("inherit").
func cloneHarnessModels(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for h, list := range in {
		out[h] = append([]string(nil), list...)
	}
	return out
}

// cloneAutopilotModels copies a thread's own Autopilot candidate list so
// projected state never aliases the event payload. An empty input projects to
// nil ("inherit the environment's list").
func cloneAutopilotModels(in []contracts.AutopilotModel) []contracts.AutopilotModel {
	if len(in) == 0 {
		return nil
	}
	return append([]contracts.AutopilotModel(nil), in...)
}

// reviewOff turns a review off. Its checkouts are worktrees the thread owns, like
// its own worktree, so a mode change keeps them. The URL stays with them, so
// turning the review back on still names every request; with no checkouts the
// URL goes as it always did.
func reviewOff(s *ThreadState) {
	s.Interview = false
	s.ReviewAgents = 0
	if len(s.Checkouts) == 0 {
		s.ReviewURL = ""
	}
}

// pairedBabysitter reports whether the babysitter with id is already paired:
// some other agent's row names it back. The reverse scan consults it so a
// babysitter consumed by an earlier executor is not paired again onto a
// later agent that merely reuses the name it was waiting for.
func pairedBabysitter(s *ThreadState, id contracts.AgentID) bool {
	for _, other := range s.AgentOrder {
		if other == id {
			continue
		}
		a := s.Agents[other]
		if a.Babysit != "" && namesAgent(a.Babysit, s.Agents[id].Name, id) {
			return true
		}
	}
	return false
}

// agentRef is the label a paired agent resolves: its roster name, or its id
// when the dispatch named it without one.
func agentRef(a contracts.Agent) string {
	if a.Name != "" {
		return a.Name
	}
	return string(a.ID)
}

// namesAgent reports whether a dispatch-time babysit value names the agent
// dispatched under name and id.
func namesAgent(ref, name string, id contracts.AgentID) bool {
	return ref != "" && ((name != "" && ref == name) || ref == string(id))
}

// agentByRef resolves a dispatch-time babysit value to an agent already in
// state: an exact agent id wins, otherwise the latest agent carrying that
// roster name — the same rule ResolveLogTarget uses, so a reused name reads
// as the same agent through both. skip is the agent being dispatched, which
// never pairs with itself.
func (s *ThreadState) agentByRef(ref string, skip contracts.AgentID) (contracts.AgentID, bool) {
	if ref == "" {
		return "", false
	}
	if id := contracts.AgentID(ref); id != skip {
		if _, ok := s.Agents[id]; ok {
			return id, true
		}
	}
	var latest contracts.AgentID
	for _, id := range s.AgentOrder {
		if id == skip {
			continue
		}
		if a, ok := s.Agents[id]; ok && a.Name != "" && a.Name == ref {
			latest = id
		}
	}
	return latest, latest != ""
}
