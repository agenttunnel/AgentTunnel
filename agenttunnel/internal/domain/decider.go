package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

var (
	ErrThreadExists   = errors.New("thread already exists")
	ErrThreadNotFound = errors.New("thread not found")
	ErrInvalidCommand = errors.New("invalid command")
)

// maxDescriptionRunes bounds a draft's description: it becomes the first
// prompt, and thread.get ships it whole.
const maxDescriptionRunes = 20000

// maxGroupRunes bounds a group label: it is a sidebar heading, not prose.
const maxGroupRunes = 40

// Decide is a pure function: given a command and the current state, it returns
// the events that command should produce, or an error if the command is invalid
// for that state. It performs no I/O.
func Decide(cmd contracts.Command, s *ThreadState) ([]contracts.EventPayload, error) {
	switch cmd.Type {
	case contracts.CmdThreadCreate:
		if s.Exists {
			return nil, ErrThreadExists
		}
		if err := validateCreate(cmd); err != nil {
			return nil, err
		}
		title := strings.TrimSpace(cmd.Title)
		if title == "" {
			title = contracts.DefaultThreadTitle
		}
		// Peer messaging ships on for new threads: agent coordination and the
		// graph view both rely on the traffic it records. Existing threads stay
		// as they were, and `thread.setPeerMailbox` remains the override.
		//
		// The owner is normalized so the durable event always carries an
		// explicit value; an empty owner reads as the user.
		return []contracts.EventPayload{
			contracts.ThreadCreated{
				Title: title, ProjectID: cmd.ProjectID, General: cmd.General, ParentThreadID: cmd.ParentThreadID, PipelineFrom: cmd.PipelineFrom, WorkflowFrom: cmd.WorkflowFrom,
				Worktree: cmd.Worktree, Checkouts: cmd.Checkouts,
				Draft: cmd.Draft, Description: cmd.Description, Issue: cmd.Issue,
				Owner: cmd.Owner.Normalized(),
			},
			contracts.PeerMailboxSet{Enabled: true},
			contracts.StatusPeriodSet{PeriodSeconds: contracts.DefaultStatusPeriodSeconds},
		}, nil

	case contracts.CmdThreadFork:
		// A fork is born with its copied transcript, in one append: the thread
		// is whole or absent, and it is never empty, so the boot sweep keeps it.
		if s.Exists {
			return nil, ErrThreadExists
		}
		if len(cmd.Transcript) == 0 {
			return nil, fmt.Errorf("%w: a fork needs at least one message", ErrInvalidCommand)
		}
		if err := validateCreate(cmd); err != nil {
			return nil, err
		}
		title := strings.TrimSpace(cmd.Title)
		if title == "" {
			title = contracts.DefaultThreadTitle
		}
		// A harness switch forks onto its new harness, in its source's files.
		payloads := []contracts.EventPayload{
			contracts.ThreadCreated{Title: title, ProjectID: cmd.ProjectID, General: cmd.General, Worktree: cmd.Worktree, Handoff: cmd.Handoff, Owner: cmd.Owner.Normalized()},
			contracts.PeerMailboxSet{Enabled: true},
			contracts.StatusPeriodSet{PeriodSeconds: contracts.DefaultStatusPeriodSeconds},
		}
		if solo := cmd.SoloRuntime; solo != nil {
			if !solo.Runtime.Harness.Valid() {
				return nil, fmt.Errorf("%w: unknown harness %q", ErrInvalidCommand, solo.Runtime.Harness)
			}
			payloads = append(payloads, *solo)
		}
		for _, m := range cmd.Transcript {
			payloads = append(payloads, m)
		}
		return payloads, nil

	case contracts.CmdWorktreeAttach:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if s.General {
			return nil, fmt.Errorf("%w: a General thread has no worktree", ErrInvalidCommand)
		}
		if cmd.Worktree == nil || cmd.Worktree.Path == "" {
			return nil, fmt.Errorf("%w: worktree path is required", ErrInvalidCommand)
		}
		// A thread that shares a worktree (a pipeline review, or a subthread from
		// before subthreads owned theirs) may only refresh that inherited ref. A
		// thread owns at most one worktree, fixed once attached.
		if s.sharesWorktree() {
			if !cmd.Worktree.Inherited {
				return nil, fmt.Errorf("%w: thread shares another thread's worktree", ErrInvalidCommand)
			}
		} else {
			if cmd.Worktree.Inherited && s.ParentThreadID == "" && s.PipelineFrom == "" {
				return nil, fmt.Errorf("%w: only a subthread or pipeline stage inherits a worktree", ErrInvalidCommand)
			}
			if s.Worktree != nil {
				return nil, fmt.Errorf("%w: thread already has a worktree", ErrInvalidCommand)
			}
		}
		return []contracts.EventPayload{contracts.WorktreeAttached{Worktree: *cmd.Worktree}}, nil

	case contracts.CmdWorktreeDetach:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		// With a worktree named, the extra checkout at that path is dropped.
		if cmd.Worktree != nil {
			for _, c := range s.Checkouts {
				if c.Worktree.Path == cmd.Worktree.Path {
					return []contracts.EventPayload{contracts.CheckoutDetached{Path: c.Worktree.Path}}, nil
				}
			}
			return nil, fmt.Errorf("%w: thread owns no checkout at %s", ErrInvalidCommand, cmd.Worktree.Path)
		}
		if s.Worktree == nil || s.Worktree.Inherited {
			return nil, fmt.Errorf("%w: thread owns no worktree to detach", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.WorktreeDetached{}}, nil

	case contracts.CmdWorktreeReplace:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Worktree == nil || cmd.Worktree.Path == "" {
			return nil, fmt.Errorf("%w: worktree path is required", ErrInvalidCommand)
		}
		if s.Worktree == nil {
			return nil, fmt.Errorf("%w: thread has no worktree to replace", ErrInvalidCommand)
		}
		// Same ownership rules as attach: a shared ref swaps for a shared one, an
		// owned ref for an owned one.
		if s.sharesWorktree() != cmd.Worktree.Inherited {
			return nil, fmt.Errorf("%w: replacement must match the thread's worktree ownership", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.WorktreeReplaced{Worktree: *cmd.Worktree}}, nil

	case contracts.CmdThreadRename:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		title := strings.TrimSpace(cmd.Title)
		if title == "" {
			return nil, fmt.Errorf("%w: title is required", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.ThreadRenamed{Title: title}}, nil

	case contracts.CmdThreadDescribe:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if !s.Draft {
			return nil, fmt.Errorf("%w: only a draft takes a description", ErrInvalidCommand)
		}
		if utf8.RuneCountInString(cmd.Description) > maxDescriptionRunes {
			return nil, fmt.Errorf("%w: description is longer than %d characters", ErrInvalidCommand, maxDescriptionRunes)
		}
		return []contracts.EventPayload{contracts.ThreadDescribed{Description: cmd.Description}}, nil

	case contracts.CmdThreadDelete:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		// A thread with live agents would keep writing to a tombstoned log;
		// make the caller stop the turn first.
		for id, a := range s.Agents {
			if !a.Status.Terminal() {
				return nil, fmt.Errorf("%w: agent %q is still %s", ErrInvalidCommand, id, a.Status)
			}
		}
		return []contracts.EventPayload{contracts.ThreadDeleted{}}, nil

	case contracts.CmdTurnStart:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if strings.TrimSpace(cmd.Text) == "" {
			return nil, fmt.Errorf("%w: turn text is required", ErrInvalidCommand)
		}
		images, err := validateImages(cmd.Images)
		if err != nil {
			return nil, err
		}
		// A waiting thread's turn is its trigger: record the dependencies it
		// waited on, so the schedule discharges in the same durable write as
		// the prompt it carries.
		var payloads []contracts.EventPayload
		if s.Waiting != nil {
			payloads = append(payloads, contracts.ThreadTriggered{DependsOn: s.Waiting.DependsOn})
		}
		// The turn's message records who asked for it. The user asks for its
		// own turns; a controlled thread's turns are asked for by its
		// controller — a relaunch — so the transcript names the controller
		// instead of a phantom user. The projector opens a turn for either
		// author, keeping per-turn spend attributable.
		author := "user"
		if s.ControlledBy != "" {
			author = string(s.ControlledBy)
		}
		payloads = append(payloads, contracts.MessageSent{MessageID: cmd.ID, Author: author, Text: cmd.Text, Images: images})
		if cmd.Checkpoint != nil {
			baseline, err := decideTurnBaseline(cmd, s)
			if err != nil {
				return nil, err
			}
			payloads = append(payloads, baseline)
		}
		if s.Draft {
			payloads = append(payloads, contracts.DraftStarted{})
		}
		return payloads, nil

	case contracts.CmdThreadSchedule:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		spec := cmd.Schedule
		if spec == nil {
			return nil, fmt.Errorf("%w: schedule payload is required", ErrInvalidCommand)
		}
		if strings.TrimSpace(spec.Prompt) == "" {
			return nil, fmt.Errorf("%w: schedule prompt is required", ErrInvalidCommand)
		}
		if len(spec.DependsOn) == 0 {
			return nil, fmt.Errorf("%w: a schedule waits on at least one thread", ErrInvalidCommand)
		}
		seen := make(map[contracts.ThreadID]bool, len(spec.DependsOn))
		for _, dep := range spec.DependsOn {
			if dep == cmd.ThreadID {
				return nil, fmt.Errorf("%w: a thread cannot wait on itself", ErrInvalidCommand)
			}
			if seen[dep] {
				return nil, fmt.Errorf("%w: duplicate dependency %q", ErrInvalidCommand, dep)
			}
			seen[dep] = true
		}
		// Whether the dependencies exist (and the graph is acyclic) is the
		// scheduler's check: the decider is pure and sees one thread at a time.
		if s.Waiting != nil {
			return nil, fmt.Errorf("%w: thread already has a schedule", ErrInvalidCommand)
		}
		if s.ParentThreadID != "" {
			return nil, fmt.Errorf("%w: a subthread cannot be scheduled", ErrInvalidCommand)
		}
		// An archived thread is out of the working set; firing invisible
		// turn work on it would pull it back without the user asking.
		// Unarchive first.
		if s.Archived {
			return nil, fmt.Errorf("%w: an archived thread cannot be scheduled", ErrInvalidCommand)
		}
		for id, a := range s.Agents {
			if !a.Status.Terminal() {
				return nil, fmt.Errorf("%w: agent %q is still %s", ErrInvalidCommand, id, a.Status)
			}
		}
		return []contracts.EventPayload{contracts.ThreadScheduled{
			DependsOn: append([]contracts.ThreadID(nil), spec.DependsOn...),
			Prompt:    spec.Prompt,
		}}, nil

	case contracts.CmdThreadScheduleCancel:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if s.Waiting == nil {
			return nil, fmt.Errorf("%w: thread has no schedule to cancel", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.ThreadScheduleCancelled{DependsOn: s.Waiting.DependsOn}}, nil

	case contracts.CmdThreadControl:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Controller == cmd.ThreadID {
			return nil, fmt.Errorf("%w: a thread cannot control itself", ErrInvalidCommand)
		}
		if cmd.Controller == "" && s.ControlledBy == "" {
			return nil, fmt.Errorf("%w: thread is not controlled", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.ThreadControlled{Controller: cmd.Controller}}, nil

	case contracts.CmdWorkflowRunSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if strings.TrimSpace(cmd.WorkflowRun) == "" {
			return nil, fmt.Errorf("%w: workflow run id is required", ErrInvalidCommand)
		}
		// The decider is pure and sees one thread: whether the run exists is
		// the workflow runner's to know, since it is the only caller.
		return []contracts.EventPayload{contracts.WorkflowRunSet{RunID: cmd.WorkflowRun}}, nil

	case contracts.CmdArtifactHeadSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.ArtifactHead == nil || strings.TrimSpace(cmd.ArtifactHead.Head) == "" {
			return nil, fmt.Errorf("%w: artifact head is required", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.ArtifactHeadSet{Head: cmd.ArtifactHead.Head}}, nil

	case contracts.CmdModelSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.ModelSelection == nil {
			return nil, fmt.Errorf("%w: model selection is required", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.ModelSet{Selection: *cmd.ModelSelection}}, nil

	case contracts.CmdGroupSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		group := strings.TrimSpace(cmd.Group)
		if utf8.RuneCountInString(group) > maxGroupRunes {
			return nil, fmt.Errorf("%w: group is longer than %d characters", ErrInvalidCommand, maxGroupRunes)
		}
		return []contracts.EventPayload{contracts.GroupSet{Group: group}}, nil

	case contracts.CmdArchiveSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Archived == nil {
			return nil, fmt.Errorf("%w: archived value is required", ErrInvalidCommand)
		}
		// Archiving hides a thread from the working columns; stop its agents first.
		if *cmd.Archived {
			for id, a := range s.Agents {
				if !a.Status.Terminal() {
					return nil, fmt.Errorf("%w: agent %q is still %s", ErrInvalidCommand, id, a.Status)
				}
			}
		}
		return []contracts.EventPayload{contracts.ArchiveSet{Archived: *cmd.Archived}}, nil

	case contracts.CmdThreadSeen:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		// A view is recorded only when there is something new to see: the
		// newest completed turn ended after the last recorded view. So
		// "unseen" is "a turn finished after the user last SAW the thread" —
		// the frontend re-fires markSeen when a turn ends while the thread is
		// open, so watching a turn complete counts as seeing it. A thread with
		// no completed turn (a draft, or a first turn still running — ended is
		// zero, which never follows any stamp) has nothing to mark yet.
		ended := s.LastTurnEndedAt()
		if ended.IsZero() || (s.LastSeenAt != nil && !ended.After(*s.LastSeenAt)) {
			return nil, nil
		}
		return []contracts.EventPayload{contracts.ThreadSeen{}}, nil

	case contracts.CmdAutoModeSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.AutoMode == nil {
			return nil, fmt.Errorf("%w: auto mode value is required", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.AutoModeSet{Enabled: *cmd.AutoMode}}, nil

	case contracts.CmdAutoModelsSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.AutoModels == nil {
			return nil, fmt.Errorf("%w: auto approved models are required", ErrInvalidCommand)
		}
		// Trim and de-duplicate per harness; a harness with no models is dropped.
		models := make(map[string][]string, len(*cmd.AutoModels))
		for h, list := range *cmd.AutoModels {
			h = strings.TrimSpace(h)
			if h == "" {
				continue
			}
			seen := make(map[string]struct{}, len(list))
			for _, m := range list {
				m = strings.TrimSpace(m)
				if m == "" {
					continue
				}
				if _, dup := seen[m]; dup {
					continue
				}
				seen[m] = struct{}{}
				models[h] = append(models[h], m)
			}
		}
		return []contracts.EventPayload{contracts.AutoApprovedModelsSet{Models: models}}, nil

	case contracts.CmdAutopilotModelsSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.AutopilotModels == nil {
			return nil, fmt.Errorf("%w: autopilot models are required", ErrInvalidCommand)
		}
		// Like Settings.SetAutopilot: entries without a known harness are
		// dropped, the rest trimmed and de-deduped. A disabled entry stays, so
		// switching a model off keeps its note. An empty list clears the
		// override, so the thread inherits Settings' models again.
		var models []contracts.AutopilotModel
		seen := make(map[string]bool)
		for _, m := range *cmd.AutopilotModels {
			m.Model, m.Note = strings.TrimSpace(m.Model), strings.TrimSpace(m.Note)
			if !m.Harness.Valid() {
				continue
			}
			key := string(m.Harness) + "/" + m.Model
			if seen[key] {
				continue
			}
			seen[key] = true
			models = append(models, m)
		}
		return []contracts.EventPayload{contracts.AutopilotModelsSet{Models: models}}, nil

	case contracts.CmdPRTrack:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		ref := cmd.PullRequest
		if ref == nil || ref.URL == "" || ref.Number <= 0 {
			return nil, fmt.Errorf("%w: pull request number and url are required", ErrInvalidCommand)
		}
		if s.HasPullRequest(ref.URL) {
			return nil, nil // already tracked: nothing to record
		}
		return []contracts.EventPayload{contracts.PRTracked{PullRequest: *ref}}, nil

	case contracts.CmdStatusPeriodSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.StatusPeriod == nil {
			return nil, fmt.Errorf("%w: status period value is required", ErrInvalidCommand)
		}
		period := *cmd.StatusPeriod
		if period < 0 || period > contracts.MaxStatusPeriodSeconds {
			return nil, fmt.Errorf("%w: status period must be between 0 and %d seconds", ErrInvalidCommand, contracts.MaxStatusPeriodSeconds)
		}
		return []contracts.EventPayload{contracts.StatusPeriodSet{PeriodSeconds: period}}, nil

	case contracts.CmdAutopilotSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Autopilot == nil {
			return nil, fmt.Errorf("%w: autopilot value is required", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.AutopilotSet{Enabled: *cmd.Autopilot}}, nil

	case contracts.CmdPeerMailboxSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.PeerMailbox == nil {
			return nil, fmt.Errorf("%w: peer mailbox value is required", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.PeerMailboxSet{Enabled: *cmd.PeerMailbox}}, nil

	case contracts.CmdLeadRuntimeSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.LeadRuntime == nil {
			return nil, fmt.Errorf("%w: lead runtime is required", ErrInvalidCommand)
		}
		set := *cmd.LeadRuntime
		// The team's leads, or the next slot to append one: the index can never
		// run past the team by more than one.
		if set.Index < 0 || set.Index > s.LeadCount() {
			return nil, fmt.Errorf("%w: lead index must be between 0 and %d", ErrInvalidCommand, s.LeadCount())
		}
		if set.Runtime.Harness != "" && !set.Runtime.Harness.Valid() {
			return nil, fmt.Errorf("%w: unknown harness %q", ErrInvalidCommand, set.Runtime.Harness)
		}
		return []contracts.EventPayload{set}, nil

	case contracts.CmdSoloRuntimeSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.SoloRuntime == nil {
			return nil, fmt.Errorf("%w: solo runtime is required", ErrInvalidCommand)
		}
		set := *cmd.SoloRuntime
		events := []contracts.EventPayload{}
		if set.Runtime.Harness != "" {
			if !set.Runtime.Harness.Valid() {
				return nil, fmt.Errorf("%w: unknown harness %q", ErrInvalidCommand, set.Runtime.Harness)
			}
			// Solo runs exactly one agent: a multi-lead team is normalized away.
			if s.Leads > 1 {
				events = append(events, contracts.LeadsSet{Count: 1})
			}
			// Solo, plan and design are exclusive modes; the newer choice wins.
			if s.Planning() {
				events = append(events, contracts.PlanRuntimeSet{})
			}
			if s.Designing() {
				events = append(events, contracts.DesignRuntimeSet{})
			}
		}
		// A zero runtime clears solo mode; the projector reads an empty
		// Harness as "off".
		return append(events, set), nil

	case contracts.CmdPlanRuntimeSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.PlanRuntime == nil {
			return nil, fmt.Errorf("%w: plan runtime is required", ErrInvalidCommand)
		}
		set := *cmd.PlanRuntime
		if len(set.Runtimes) > contracts.MaxPlanners {
			return nil, fmt.Errorf("%w: a plan has at most %d planners", ErrInvalidCommand, contracts.MaxPlanners)
		}
		for _, rt := range set.Runtimes {
			if !rt.Harness.Valid() {
				return nil, fmt.Errorf("%w: unknown harness %q", ErrInvalidCommand, rt.Harness)
			}
		}
		events := []contracts.EventPayload{}
		if len(set.Runtimes) > 0 {
			// A plan thread has no orchestrator team, and solo is the other
			// exclusive mode: the newer choice wins.
			if s.Leads > 1 {
				events = append(events, contracts.LeadsSet{Count: 1})
			}
			if s.Solo() {
				events = append(events, contracts.SoloRuntimeSet{})
			}
			if s.Designing() {
				events = append(events, contracts.DesignRuntimeSet{})
			}
		}
		return append(events, set), nil

	case contracts.CmdDesignRuntimeSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.DesignRuntime == nil {
			return nil, fmt.Errorf("%w: design runtime is required", ErrInvalidCommand)
		}
		set := *cmd.DesignRuntime
		if set.Designers < 0 || set.Designers > contracts.MaxDesigners {
			return nil, fmt.Errorf("%w: a design thread has at most %d designers", ErrInvalidCommand, contracts.MaxDesigners)
		}
		events := []contracts.EventPayload{}
		if set.Runtime.Harness != "" {
			if !set.Runtime.Harness.Valid() {
				return nil, fmt.Errorf("%w: unknown harness %q", ErrInvalidCommand, set.Runtime.Harness)
			}
			// A design thread has no orchestrator team, and plan and solo are
			// exclusive with it: the newer choice wins.
			if s.Leads > 1 {
				events = append(events, contracts.LeadsSet{Count: 1})
			}
			if s.Solo() {
				events = append(events, contracts.SoloRuntimeSet{})
			}
			if s.Planning() {
				events = append(events, contracts.PlanRuntimeSet{})
			}
		}
		// A zero runtime clears design mode; the projector reads an empty
		// Harness as "off".
		return append(events, set), nil
	case contracts.CmdInterviewSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Interview == nil {
			return nil, fmt.Errorf("%w: interview value is required", ErrInvalidCommand)
		}
		if s.General {
			return nil, fmt.Errorf("%w: a General thread has no PR to interview", ErrInvalidCommand)
		}
		if *cmd.Interview && !s.Solo() {
			return nil, fmt.Errorf("%w: a PR interview needs solo mode", ErrInvalidCommand)
		}
		if !*cmd.Interview {
			return []contracts.EventPayload{contracts.InterviewSet{Enabled: false}}, nil
		}
		// Omitted fields keep what the thread already has: a setInterview that
		// only flips reviewer count must not forget the request it reviews.
		set := contracts.InterviewSet{Enabled: true, URL: s.ReviewURL, Checkouts: s.Checkouts, Agents: s.ReviewAgents}
		if cmd.ReviewURL != "" {
			set.URL = cmd.ReviewURL
		}
		if cmd.Checkouts != nil {
			if len(cmd.Checkouts) > contracts.MaxReviewBatch-1 {
				return nil, fmt.Errorf("%w: a review takes 1 to %d requests", ErrInvalidCommand, contracts.MaxReviewBatch)
			}
			set.Checkouts = cmd.Checkouts
		}
		if cmd.ReviewAgents != nil {
			if *cmd.ReviewAgents < 0 || *cmd.ReviewAgents > contracts.MaxReviewAgents {
				return nil, fmt.Errorf("%w: a review takes 0 to %d reviewers", ErrInvalidCommand, contracts.MaxReviewAgents)
			}
			set.Agents = *cmd.ReviewAgents
		}
		return []contracts.EventPayload{set}, nil

	case contracts.CmdRalphSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Ralph == nil {
			return nil, fmt.Errorf("%w: ralph value is required", ErrInvalidCommand)
		}
		if *cmd.Ralph && !s.Solo() {
			return nil, fmt.Errorf("%w: the ralph loop needs solo mode", ErrInvalidCommand)
		}
		return []contracts.EventPayload{contracts.RalphSet{Enabled: *cmd.Ralph}}, nil

	case contracts.CmdRoleRuntimeSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.RoleRuntime == nil {
			return nil, fmt.Errorf("%w: role runtime is required", ErrInvalidCommand)
		}
		set := *cmd.RoleRuntime
		if set.Role == "" {
			return nil, fmt.Errorf("%w: role is required", ErrInvalidCommand)
		}
		if !contracts.IsBuiltinRole(set.Role) {
			return nil, fmt.Errorf("%w: unknown role %q", ErrInvalidCommand, set.Role)
		}
		if set.Runtime.Harness != "" && !set.Runtime.Harness.Valid() {
			return nil, fmt.Errorf("%w: unknown harness %q", ErrInvalidCommand, set.Runtime.Harness)
		}
		set.ThreadID = s.ID
		return []contracts.EventPayload{set}, nil

	case contracts.CmdLeadsSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Leads == nil {
			return nil, fmt.Errorf("%w: leads count is required", ErrInvalidCommand)
		}
		if *cmd.Leads < 1 {
			return nil, fmt.Errorf("%w: leads must be at least 1", ErrInvalidCommand)
		}
		// A solo thread runs one agent; widening the team would re-normalize
		// solo mode away behind the caller's back.
		if *cmd.Leads > 1 && s.SoloRuntime != nil {
			return nil, fmt.Errorf("%w: a solo thread runs one agent; turn solo mode off first", ErrInvalidCommand)
		}
		if *cmd.Leads > 1 && s.Planning() {
			return nil, fmt.Errorf("%w: a plan thread has no team; turn plan mode off first", ErrInvalidCommand)
		}
		if *cmd.Leads > 1 && s.Designing() {
			return nil, fmt.Errorf("%w: a design thread has no team; turn design mode off first", ErrInvalidCommand)
		}
		events := []contracts.EventPayload{contracts.LeadsSet{Count: *cmd.Leads}}
		// A team of leads agrees through peer messages, so a multi-lead thread
		// turns the peer mailbox on with it.
		if *cmd.Leads > 1 && !s.PeerMailbox {
			events = append(events, contracts.PeerMailboxSet{Enabled: true})
		}
		return events, nil

	case contracts.CmdSubthreadSpawn:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Subthread == nil || cmd.Subthread.ThreadID == "" {
			return nil, fmt.Errorf("%w: subthread id is required", ErrInvalidCommand)
		}
		if s.ParentThreadID != "" {
			return nil, fmt.Errorf("%w: a subthread cannot start subthreads", ErrInvalidCommand)
		}
		if len(s.Subthreads) >= contracts.MaxSubthreads {
			return nil, fmt.Errorf("%w: a thread starts at most %d subthreads", ErrInvalidCommand, contracts.MaxSubthreads)
		}
		// A team's subthreads report back through the peer mailbox; without it
		// the summary would have nowhere to go, so refuse up front. A solo thread
		// has no lead to read a mailbox, so its report goes to the transcript only.
		if !s.PeerMailbox && !s.Solo() {
			return nil, fmt.Errorf("%w: peer mailbox is disabled for this thread", ErrInvalidCommand)
		}
		for _, id := range s.Subthreads {
			if id == cmd.Subthread.ThreadID {
				return nil, fmt.Errorf("%w: subthread %q already exists", ErrInvalidCommand, id)
			}
		}
		return []contracts.EventPayload{*cmd.Subthread}, nil

	case contracts.CmdTaskAdd:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.TaskAdd == nil {
			return nil, fmt.Errorf("%w: task payload is required", ErrInvalidCommand)
		}
		name := strings.TrimSpace(cmd.TaskAdd.Name)
		title := strings.TrimSpace(cmd.TaskAdd.Title)
		if name == "" || title == "" {
			return nil, fmt.Errorf("%w: task name and title are required", ErrInvalidCommand)
		}
		if s.taskIndex(name) >= 0 {
			return nil, fmt.Errorf("%w: task %q already exists", ErrInvalidCommand, name)
		}
		if len(s.Tasks) >= maxTasks {
			return nil, fmt.Errorf("%w: a thread holds at most %d tasks", ErrInvalidCommand, maxTasks)
		}
		var deps []string
		for _, dep := range cmd.TaskAdd.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" || slices.Contains(deps, dep) {
				continue
			}
			// A dependency must already be on the list, which also rules out
			// self-reference and cycles.
			if s.taskIndex(dep) < 0 {
				return nil, fmt.Errorf("%w: task %q depends on unknown task %q; create it first", ErrInvalidCommand, name, dep)
			}
			deps = append(deps, dep)
		}
		return []contracts.EventPayload{contracts.TaskAdded{Name: name, Title: title, DependsOn: deps}}, nil

	case contracts.CmdTaskStatusSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.TaskStatus == nil {
			return nil, fmt.Errorf("%w: task status payload is required", ErrInvalidCommand)
		}
		name := strings.TrimSpace(cmd.TaskStatus.Name)
		if s.taskIndex(name) < 0 {
			return nil, fmt.Errorf("%w: no task named %q", ErrInvalidCommand, name)
		}
		if !cmd.TaskStatus.Status.Valid() {
			return nil, fmt.Errorf("%w: unknown task status %q", ErrInvalidCommand, cmd.TaskStatus.Status)
		}
		return []contracts.EventPayload{contracts.TaskStatusChanged{Name: name, Status: cmd.TaskStatus.Status}}, nil

	case contracts.CmdTaskDispatch:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Dispatch == nil {
			return nil, fmt.Errorf("%w: dispatch payload is required", ErrInvalidCommand)
		}
		d := cmd.Dispatch
		if d.AgentID == "" {
			return nil, fmt.Errorf("%w: dispatch agent id is required", ErrInvalidCommand)
		}
		role := d.Role
		if role == "" {
			role = contracts.RoleExecutor
		}
		if d.Harness != "" && !d.Harness.Valid() {
			return nil, fmt.Errorf("%w: unknown harness %q", ErrInvalidCommand, d.Harness)
		}
		return []contracts.EventPayload{contracts.TaskDispatched{
			AgentID:       d.AgentID,
			ParentAgentID: d.ParentAgentID,
			Name:          d.Name,
			Role:          role,
			Task:          d.Task,
			Harness:       d.Harness,
			Model:         d.Model,
			PipelineID:    d.Pipeline,
			DependsOn:     d.DependsOn,
			Babysit:       d.Babysit,
		}}, nil

	case contracts.CmdAgentStatusSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Status == nil {
			return nil, fmt.Errorf("%w: status payload is required", ErrInvalidCommand)
		}
		if _, ok := s.Agents[cmd.Status.AgentID]; !ok {
			return nil, fmt.Errorf("%w: unknown agent %q", ErrInvalidCommand, cmd.Status.AgentID)
		}
		return []contracts.EventPayload{*cmd.Status}, nil

	case contracts.CmdSharedContextSet:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.SharedContext == nil {
			return nil, fmt.Errorf("%w: shared context payload is required", ErrInvalidCommand)
		}
		if strings.TrimSpace(cmd.SharedContext.Key) == "" {
			return nil, fmt.Errorf("%w: shared context key is required", ErrInvalidCommand)
		}
		return []contracts.EventPayload{*cmd.SharedContext}, nil

	case contracts.CmdMailboxPost:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Mailbox == nil {
			return nil, fmt.Errorf("%w: mailbox payload is required", ErrInvalidCommand)
		}
		if !s.PeerMailbox {
			return nil, fmt.Errorf("%w: peer mailbox is disabled for this thread", ErrInvalidCommand)
		}
		return []contracts.EventPayload{*cmd.Mailbox}, nil

	case contracts.CmdMessageAppend:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Message == nil || strings.TrimSpace(cmd.Message.Text) == "" {
			return nil, fmt.Errorf("%w: message payload is required", ErrInvalidCommand)
		}
		images, err := validateImages(cmd.Message.Images)
		if err != nil {
			return nil, err
		}
		msg := *cmd.Message
		msg.Images = images
		return []contracts.EventPayload{msg}, nil

	case contracts.CmdCheckpointCapture:
		return decideCheckpointCapture(cmd, s)

	case contracts.CmdThreadRewind:
		return decideRewind(cmd, s)

	case contracts.CmdSteeringInjected:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Injected == nil || cmd.Injected.Count < 1 {
			return nil, fmt.Errorf("%w: injected steering count must be at least 1", ErrInvalidCommand)
		}
		return []contracts.EventPayload{*cmd.Injected}, nil
	case contracts.CmdSteeringConsume:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		p := cmd.SteeringConsume
		if p == nil || len(p.MessageIDs) == 0 {
			return nil, fmt.Errorf("%w: steering message ids are required", ErrInvalidCommand)
		}
		for _, id := range p.MessageIDs {
			found := false
			for _, m := range s.Messages {
				if m.ID == id && m.Author == "steering" {
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("%w: steering message %q is not in the transcript", ErrInvalidCommand, id)
			}
		}
		return []contracts.EventPayload{*p}, nil

	case contracts.CmdReviewCommentAdd:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.ReviewComment == nil ||
			strings.TrimSpace(cmd.ReviewComment.File) == "" ||
			strings.TrimSpace(cmd.ReviewComment.Body) == "" {
			return nil, fmt.Errorf("%w: review comment requires file and body", ErrInvalidCommand)
		}
		c := cmd.ReviewComment
		if c.EndLine != 0 && c.EndLine < c.Line {
			return nil, fmt.Errorf("%w: review comment range ends before it starts", ErrInvalidCommand)
		}
		if c.Side != "" && c.Side != "old" && c.Side != "new" {
			return nil, fmt.Errorf("%w: review comment side must be old or new", ErrInvalidCommand)
		}
		return []contracts.EventPayload{*cmd.ReviewComment}, nil

	case contracts.CmdReviewSubmit:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.ReviewSubmit == nil || len(cmd.ReviewSubmit.CommentIDs) == 0 || strings.TrimSpace(cmd.Text) == "" {
			return nil, fmt.Errorf("%w: review submit requires comments and text", ErrInvalidCommand)
		}
		pending := make(map[string]bool, len(s.ReviewComments))
		for _, c := range s.ReviewComments {
			if !c.Submitted {
				pending[c.ID] = true
			}
		}
		for _, id := range cmd.ReviewSubmit.CommentIDs {
			if !pending[id] {
				return nil, fmt.Errorf("%w: review comment %q is not pending", ErrInvalidCommand, id)
			}
		}
		images, err := validateImages(cmd.Images)
		if err != nil {
			return nil, err
		}
		return []contracts.EventPayload{
			contracts.MessageSent{MessageID: cmd.ID, Author: "user", Text: cmd.Text, Images: images},
			*cmd.ReviewSubmit,
		}, nil

	case contracts.CmdReviewThreadOpen:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		o := cmd.ReviewOpen
		if o == nil || strings.TrimSpace(o.ID) == "" ||
			strings.TrimSpace(o.File) == "" || strings.TrimSpace(o.Body) == "" {
			return nil, fmt.Errorf("%w: review thread requires id, file and body", ErrInvalidCommand)
		}
		if o.EndLine != 0 && o.EndLine < o.Line {
			return nil, fmt.Errorf("%w: review thread range ends before it starts", ErrInvalidCommand)
		}
		if o.Side != "" && o.Side != "old" && o.Side != "new" {
			return nil, fmt.Errorf("%w: review thread side must be old or new", ErrInvalidCommand)
		}
		if a, ok := s.Agents[o.AuthorID]; !ok || a.Role != contracts.RoleReviewer {
			return nil, fmt.Errorf("%w: only a reviewer opens review threads", ErrInvalidCommand)
		}
		if s.reviewThreadIndex(o.ID) >= 0 {
			return nil, fmt.Errorf("%w: review thread %q already exists", ErrInvalidCommand, o.ID)
		}
		if len(s.ReviewThreads) >= maxReviewThreads {
			return nil, fmt.Errorf("%w: a thread holds at most %d review threads", ErrInvalidCommand, maxReviewThreads)
		}
		return []contracts.EventPayload{*o}, nil

	case contracts.CmdReviewThreadReply:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		r := cmd.ReviewReply
		if r == nil || strings.TrimSpace(r.Body) == "" {
			return nil, fmt.Errorf("%w: review reply requires a thread and body", ErrInvalidCommand)
		}
		if _, ok := s.Agents[r.AuthorID]; !ok {
			return nil, fmt.Errorf("%w: only an agent replies on a review thread", ErrInvalidCommand)
		}
		i := s.reviewThreadIndex(r.ThreadID)
		if i < 0 {
			return nil, fmt.Errorf("%w: no review thread %q", ErrInvalidCommand, r.ThreadID)
		}
		if len(s.ReviewThreads[i].Replies) >= maxReviewReplies {
			return nil, fmt.Errorf("%w: a review thread holds at most %d replies", ErrInvalidCommand, maxReviewReplies)
		}
		return []contracts.EventPayload{*r}, nil

	case contracts.CmdReviewThreadStatus:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		st := cmd.ReviewStatus
		if st == nil {
			return nil, fmt.Errorf("%w: review thread status is required", ErrInvalidCommand)
		}
		i := s.reviewThreadIndex(st.ThreadID)
		if i < 0 {
			return nil, fmt.Errorf("%w: no review thread %q", ErrInvalidCommand, st.ThreadID)
		}
		if st.Status != contracts.ReviewStatusOpen && st.Status != contracts.ReviewStatusResolved {
			return nil, fmt.Errorf("%w: unknown review status %q", ErrInvalidCommand, st.Status)
		}
		thread := s.ReviewThreads[i]
		if st.AuthorID != thread.AuthorID {
			return nil, fmt.Errorf("%w: only the reviewer who opened the thread changes its status", ErrInvalidCommand)
		}
		// A non-empty status note is recorded as a reply, so it needs room too.
		if strings.TrimSpace(st.Body) != "" && len(thread.Replies) >= maxReviewReplies {
			return nil, fmt.Errorf("%w: a review thread holds at most %d replies", ErrInvalidCommand, maxReviewReplies)
		}
		return []contracts.EventPayload{*st}, nil

	case contracts.CmdReviewFixLink:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		fix := cmd.ReviewFix
		if fix == nil {
			return nil, fmt.Errorf("%w: review fix is required", ErrInvalidCommand)
		}
		if !s.Interview {
			return nil, fmt.Errorf("%w: only a review links fixes", ErrInvalidCommand)
		}
		if fix.ThreadID == "" || !fix.Kind.Valid() {
			return nil, fmt.Errorf("%w: a review fix needs a thread and a kind", ErrInvalidCommand)
		}
		if len(fix.Findings) == 0 || len(fix.Findings) > maxFixFindings {
			return nil, fmt.Errorf("%w: a fix covers 1 to %d findings", ErrInvalidCommand, maxFixFindings)
		}
		for _, f := range fix.Findings {
			if strings.TrimSpace(f.Key) == "" {
				return nil, fmt.Errorf("%w: every finding needs a key", ErrInvalidCommand)
			}
		}
		if len(s.ReviewFixes) >= maxReviewFixes {
			return nil, fmt.Errorf("%w: a review links at most %d fixes", ErrInvalidCommand, maxReviewFixes)
		}
		return []contracts.EventPayload{*fix}, nil

	case contracts.CmdReviewPublish:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		p := cmd.ReviewPublished
		if p == nil || strings.TrimSpace(p.Key) == "" || p.URL == "" {
			return nil, fmt.Errorf("%w: a published finding needs a key and a url", ErrInvalidCommand)
		}
		if !s.Interview {
			return nil, fmt.Errorf("%w: only a review publishes findings", ErrInvalidCommand)
		}
		if s.PublishedURL(p.Key) != "" {
			return nil, fmt.Errorf("%w: this finding is already published", ErrInvalidCommand)
		}
		if len(s.ReviewPublished) >= contracts.MaxReviewPublished {
			return nil, fmt.Errorf("%w: a review publishes at most %d findings", ErrInvalidCommand, contracts.MaxReviewPublished)
		}
		return []contracts.EventPayload{*p}, nil

	case contracts.CmdQuestionAsk:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		q := cmd.QuestionAsk
		if q == nil {
			return nil, fmt.Errorf("%w: question payload is required", ErrInvalidCommand)
		}
		text := strings.TrimSpace(q.Question)
		if text == "" || len(text) > contracts.MaxQuestionLength {
			return nil, fmt.Errorf("%w: question must be 1 to %d characters", ErrInvalidCommand, contracts.MaxQuestionLength)
		}
		if !q.Kind.Valid() {
			return nil, fmt.Errorf("%w: unknown question kind %q", ErrInvalidCommand, q.Kind)
		}
		if q.QuestionID == "" {
			return nil, fmt.Errorf("%w: question id is required", ErrInvalidCommand)
		}
		if s.question(q.QuestionID) != nil {
			return nil, fmt.Errorf("%w: question %q already exists", ErrInvalidCommand, q.QuestionID)
		}
		options, err := normalizeOptions(q.Kind, q.Options)
		if err != nil {
			return nil, err
		}
		if s.pendingQuestions() >= contracts.MaxQuestionPending {
			return nil, fmt.Errorf("%w: a thread holds at most %d unanswered questions", ErrInvalidCommand, contracts.MaxQuestionPending)
		}
		return []contracts.EventPayload{contracts.QuestionAsked{
			QuestionID: q.QuestionID,
			AgentID:    q.AgentID,
			Kind:       q.Kind,
			Question:   text,
			Options:    options,
			Notify:     strings.TrimSpace(q.Notify),
		}}, nil

	case contracts.CmdQuestionClose:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		c := cmd.QuestionClose
		if c == nil {
			return nil, fmt.Errorf("%w: question close payload is required", ErrInvalidCommand)
		}
		q := s.question(c.QuestionID)
		if q == nil {
			return nil, fmt.Errorf("%w: no question %q", ErrInvalidCommand, c.QuestionID)
		}
		// Only one close can win: an answer, a dismissal and a timeout racing
		// for the same question resolve to the first one recorded.
		if q.Status != QuestionPending {
			return nil, fmt.Errorf("%w: question %q is already %s", ErrInvalidCommand, c.QuestionID, q.Status)
		}
		if !c.Answered {
			reason := strings.TrimSpace(c.Reason)
			if reason == "" {
				return nil, fmt.Errorf("%w: a question closed without an answer needs a reason", ErrInvalidCommand)
			}
			return []contracts.EventPayload{contracts.QuestionClosed{QuestionID: c.QuestionID, Reason: reason}}, nil
		}
		selected, text, err := validateAnswer(q.QuestionAsked, c.Selected, c.Text)
		if err != nil {
			return nil, err
		}
		return []contracts.EventPayload{contracts.QuestionClosed{
			QuestionID: c.QuestionID, Answered: true, Selected: selected, Text: text,
		}}, nil

	case contracts.CmdAgentModelObserve:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.ModelObserved == nil {
			return nil, fmt.Errorf("%w: model payload is required", ErrInvalidCommand)
		}
		obs := *cmd.ModelObserved
		a, ok := s.Agents[obs.AgentID]
		if !ok {
			return nil, fmt.Errorf("%w: unknown agent %q", ErrInvalidCommand, obs.AgentID)
		}
		// Every assistant frame repeats the model; only a change is an event.
		if obs.Model == "" || a.Model == obs.Model {
			return nil, nil
		}
		return []contracts.EventPayload{obs}, nil

	case contracts.CmdAgentSessionObserve:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.SessionObserved == nil {
			return nil, fmt.Errorf("%w: session payload is required", ErrInvalidCommand)
		}
		obs := *cmd.SessionObserved
		a, ok := s.Agents[obs.AgentID]
		if !ok {
			return nil, fmt.Errorf("%w: unknown agent %q", ErrInvalidCommand, obs.AgentID)
		}
		// Every frame of a run repeats its session. Only a new session, or the
		// same one under a new harness, model or static prompt, is an event.
		if obs.Session == "" || a.HarnessSession == obs.Session && a.SessionHarness == obs.Harness && a.SessionModel == obs.Model && a.SessionStaticHash == obs.StaticHash && a.SessionCovers == obs.Covers {
			return nil, nil
		}
		return []contracts.EventPayload{obs}, nil

	case contracts.CmdUsageRecord:
		if !s.Exists {
			return nil, ErrThreadNotFound
		}
		if cmd.Usage == nil {
			return nil, fmt.Errorf("%w: usage payload is required", ErrInvalidCommand)
		}
		u := *cmd.Usage
		if u.AgentID == "" {
			return nil, fmt.Errorf("%w: usage agent id is required", ErrInvalidCommand)
		}
		return []contracts.EventPayload{u}, nil

	default:
		return nil, fmt.Errorf("%w: unknown command type %q", ErrInvalidCommand, cmd.Type)
	}
}

// validateImages checks a message's image refs against the shared caps and
// id/mime shapes. The store already validated them at upload; this is the
// decisive gate before a turn records them, so a replayed or foreign command
// cannot smuggle more than the caps allow.
// validateCreate rejects the project-bound fields on a General thread: it has
// no project, worktree or forge issue to bind to.
func validateCreate(cmd contracts.Command) error {
	if !cmd.General {
		return nil
	}
	if cmd.ProjectID != "" || cmd.Worktree != nil || cmd.Issue != nil {
		return fmt.Errorf("%w: a General thread takes no project, worktree or issue", ErrInvalidCommand)
	}
	return nil
}

func validateImages(images []contracts.ImageRef) ([]contracts.ImageRef, error) {
	if len(images) == 0 {
		return nil, nil
	}
	if len(images) > contracts.MaxTurnImages {
		return nil, fmt.Errorf("%w: a turn carries at most %d images", ErrInvalidCommand, contracts.MaxTurnImages)
	}
	var total int64
	for _, img := range images {
		if !contracts.ValidImageID(img.ID) {
			return nil, fmt.Errorf("%w: image id %q is not an attachment id", ErrInvalidCommand, img.ID)
		}
		if !contracts.ValidImageMime(img.Mime) {
			return nil, fmt.Errorf("%w: image %q has unsupported type %q", ErrInvalidCommand, img.ID, img.Mime)
		}
		if img.Size <= 0 || img.Size > contracts.MaxImageBytes {
			return nil, fmt.Errorf("%w: image %q exceeds the %d MiB per-image limit", ErrInvalidCommand, img.ID, contracts.MaxImageBytes>>20)
		}
		total += img.Size
	}
	if total > contracts.MaxTurnImageBytes {
		return nil, fmt.Errorf("%w: images exceed the %d MiB per-turn limit", ErrInvalidCommand, contracts.MaxTurnImageBytes>>20)
	}
	return images, nil
}
