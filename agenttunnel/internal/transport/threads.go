package transport

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

// registerThreadHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerThreadHandlers(m map[string]handler) {
	addHandler(m, "thread.open", d.rpcThreadOpen)
	addHandler(m, "thread.create", d.rpcThreadCreate)
	addHandler(m, "thread.fork", d.rpcThreadFork)
	addHandler(m, "thread.switchHarness", d.rpcThreadSwitchHarness)
	addHandler(m, "thread.list", d.rpcThreadList)
	addHandler(m, "thread.get", d.rpcThreadGet)
	addHandler(m, "thread.events", d.rpcThreadEvents)
	addHandler(m, "thread.describe", d.rpcThreadDescribe)
	addHandler(m, "issues.list", d.rpcIssuesList)
	addHandler(m, "thread.rename", d.rpcThreadRename)
	addHandler(m, "thread.delete", d.rpcThreadDelete)
	addHandler(m, "thread.logs", d.rpcThreadLogs)
}

func (d *Dispatcher) rpcThreadOpen(ctx context.Context, req Request) (any, error) {
	// The desktop's `agenttunnel-desktop <dir>` flow: resolve the directory to
	// a project (creating one when the dir is unknown) and open a thread in
	// it: the project's newest blank thread, else a fresh one. Creation is
	// provisional — closing the window without typing leaves nothing behind.
	var p struct {
		Dir string `json:"dir"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Dir) == "" {
		return nil, errors.New("dir is required")
	}
	if d.settings == nil {
		return nil, errors.New("settings are unavailable")
	}
	resolved := resolveDirPath(p.Dir)
	var project settings.Project
	created := false
	for _, cand := range d.settings.Projects() {
		if resolveDirPath(cand.Path) == resolved {
			project = cand
			break
		}
	}
	if project.ID == "" {
		name := filepath.Base(resolved)
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = "project"
		}
		project = settings.Project{ID: d.newProjectID(), Name: name, Path: resolved}
		d.settings.AddProject(project)
		created = true
	}
	// Reloading a web page launched on a directory opens it again; a blank
	// thread already waiting in the project is reused instead of piling up
	// another one.
	id, reused, err := d.blankThread(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	if !reused {
		id = d.newThreadID()
		if err := d.engine.Dispatch(ctx, contracts.Command{
			ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: id, ProjectID: project.ID,
			Owner: contracts.ThreadOwnerUser,
		}); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"threadId":       id,
		"projectId":      project.ID,
		"projectCreated": created,
		"projects":       d.projectList(ctx),
	}, nil
}

func (d *Dispatcher) rpcThreadCreate(ctx context.Context, req Request) (any, error) {
	var p createThreadParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.Issue != nil {
		if strings.TrimSpace(p.Issue.URL) == "" {
			return nil, errors.New("issue url is required")
		}
		if existing, found, err := d.issueThread(ctx, p.ProjectID, p.Issue.URL); err != nil {
			return nil, err
		} else if found {
			return nil, fmt.Errorf("issue already has thread %s", existing)
		}
	}
	id := d.newThreadID()
	var wt *contracts.WorktreeRef
	if p.Worktree && p.ProjectID != "" && !p.Draft {
		wt = d.createWorktreeRef(ctx, p.ProjectID, p.Title, id)
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: id,
		Title: p.Title, ProjectID: p.ProjectID, General: p.General, Worktree: wt,
		Draft: p.Draft, Description: p.Description, Issue: p.Issue,
		Owner: contracts.ThreadOwnerUser,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"threadId": id}, nil
}

func (d *Dispatcher) rpcThreadFork(ctx context.Context, req Request) (any, error) {
	var p forkThreadParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return d.forkThread(ctx, p)
}

func (d *Dispatcher) rpcThreadSwitchHarness(ctx context.Context, req Request) (any, error) {
	var p switchHarnessParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return d.switchHarness(ctx, p)
}

func (d *Dispatcher) rpcThreadList(ctx context.Context, req Request) (any, error) {
	ids, err := d.engine.Threads(ctx)
	if err != nil {
		return nil, err
	}
	staleAfter := defaultStaleAfterSeconds
	if d.settings != nil {
		staleAfter = d.settings.StaleAfterMinutes() * 60
	}
	now := time.Now()
	if d.engine != nil {
		now = d.engine.Now()
	}
	type summaryRow struct {
		summary   ThreadSummary
		createdAt time.Time
	}
	rows := make([]summaryRow, 0, len(ids))
	var reviews []*domain.ThreadState
	for _, id := range ids {
		st, err := d.engine.State(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(st.ReviewFixes) > 0 {
			reviews = append(reviews, st)
		}
		// Master conversations are home-screen chat history, not work
		// threads; they have their own list (master.history.list) and must
		// not crowd the thread board or the WhatsApp /use picker.
		if st.Owner.Normalized() == contracts.ThreadOwnerMaster {
			continue
		}
		running := 0
		for _, a := range st.Agents {
			if a.Status == contracts.AgentRunning || a.Status == contracts.AgentPending {
				running++
			}
		}
		stale := running == 0 && staleAfter > 0 && now.Sub(st.UpdatedAt) >= time.Duration(staleAfter)*time.Second
		// A running thread is seen by definition; otherwise a completed turn
		// after the last view is what makes a thread unseen. A thread with
		// no completed turn at all (a draft) is never unseen.
		ended := st.LastTurnEndedAt()
		unseen := running == 0 && !ended.IsZero() &&
			(st.LastSeenAt == nil || ended.After(*st.LastSeenAt))
		rows = append(rows, summaryRow{
			summary: ThreadSummary{
				ID: id, Title: st.Title, ProjectID: st.ProjectID, General: st.General, UpdatedAt: st.UpdatedAt,
				FirstPrompt: firstUserPrompt(st),
				Messages:    len(st.Messages), Agents: len(st.Agents), Harness: soleHarness(st),
				AutoMode: st.AutoMode, Archived: st.Archived,
				ParentThreadID: st.ParentThreadID, PipelineFrom: st.PipelineFrom, Mode: st.Mode(),
				Owner: st.Owner, Worktree: st.Worktree,
				Draft: st.Draft, Issue: st.Issue, SoloRuntime: st.SoloRuntime, PlanRuntimes: st.PlanRuntimes,
				ReviewURL: st.ReviewURL, ReviewBatch: st.ReviewBatch,
				DesignRuntime: st.DesignRuntime,
				Waiting:       st.Waiting, TriggeredFrom: st.TriggeredFrom, ControlledBy: st.ControlledBy,
				RunningAgents: running, StaleAfterSeconds: staleAfter, Stale: stale,
				LastSeenAt: st.LastSeenAt, Unseen: unseen,
				PendingQuestions: pendingQuestions(st),
			},
			createdAt: st.CreatedAt,
		})
	}
	// The thread list is ordered by submission time, newest first: a
	// thread keeps its slot while it runs. Event stores may enumerate files
	// in any order, so it sorts explicitly.
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].createdAt.Equal(rows[j].createdAt) {
			return rows[i].summary.ID < rows[j].summary.ID
		}
		return rows[i].createdAt.After(rows[j].createdAt)
	})
	origins := fixOrigins(reviews)
	out := make([]ThreadSummary, len(rows))
	for i, r := range rows {
		out[i] = r.summary
		out[i].FixOf = origins[r.summary.ID]
	}
	return out, nil
}

// rpcThreadGet reads a thread. Without windowing params it returns the whole
// read model, as every existing client expects. With them it returns a view
// whose messages hold only the newest window, plus the counts a client needs
// to page older turns lazily instead of shipping a multi-megabyte payload
// for a long thread.
func (d *Dispatcher) rpcThreadGet(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID       contracts.ThreadID `json:"threadId"`
		MessagesLimit  int                `json:"messagesLimit,omitempty"`
		MessagesBefore string             `json:"messagesBefore,omitempty"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if p.MessagesLimit <= 0 && p.MessagesBefore == "" {
		return st, nil
	}
	all := st.Messages
	// A before-id pages backward: the window ends strictly before that
	// message. An id no longer in the thread (a rewind removed it) refuses
	// rather than quietly showing a different window than was asked for.
	end := len(all)
	if p.MessagesBefore != "" {
		found := -1
		for i, m := range all {
			if m.ID == p.MessagesBefore {
				found = i
				break
			}
		}
		if found < 0 {
			return nil, fmt.Errorf("message %q is not in thread %s", p.MessagesBefore, p.ThreadID)
		}
		end = found
	}
	limit := p.MessagesLimit
	if limit <= 0 {
		limit = end
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	return threadWindow{
		ThreadState:    st,
		Messages:       append([]domain.Message(nil), all[start:end]...),
		MessagesTotal:  len(all),
		MessagesRemain: start,
	}, nil
}

// threadWindow is the windowed thread.get view. Messages shadows the embedded
// state's own slice, so a windowed reply carries everything else the read
// model holds, with only messages narrowed to the window.
type threadWindow struct {
	*domain.ThreadState
	Messages []domain.Message `json:"messages"`

	// MessagesTotal is the thread's full message count.
	MessagesTotal int `json:"messagesTotal"`
	// MessagesRemain is how many messages older than the window exist.
	MessagesRemain int `json:"messagesRemain"`
}

func (d *Dispatcher) rpcThreadEvents(ctx context.Context, req Request) (any, error) {
	var p threadParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	events, err := d.engine.Events(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	return graphEvents(events), nil
}

func (d *Dispatcher) rpcThreadDescribe(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID    contracts.ThreadID `json:"threadId"`
		Description string             `json:"description"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadDescribe, ThreadID: p.ThreadID,
		Description: p.Description,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcIssuesList(ctx context.Context, req Request) (any, error) {
	var p struct {
		ProjectID string `json:"projectId"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	// The board reads issues as an array on every status. A nil slice would
	// encode as null and crash the board, so every reply carries a slice.
	path, err := d.projectPath(p.ProjectID)
	if err != nil {
		return scm.IssueList{Status: scm.StatusNone, Message: err.Error(), Issues: []scm.Issue{}}, nil
	}
	list := scm.ListIssues(ctx, path)
	if list.Issues == nil {
		list.Issues = []scm.Issue{}
	}
	return list, nil
}

func (d *Dispatcher) rpcThreadRename(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Title    string             `json:"title"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Title) == "" {
		return nil, errors.New("title is required")
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID:       d.nextID(),
		Type:     contracts.CmdThreadRename,
		ThreadID: p.ThreadID,
		Title:    p.Title,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadDelete(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		// RemoveWorktree deletes the thread's own worktree with it. Off by
		// default: the worktree may hold work the user still wants.
		RemoveWorktree bool `json:"removeWorktree"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := d.deleteThread(ctx, p.ThreadID, p.RemoveWorktree); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadLogs(ctx context.Context, req Request) (any, error) {
	// Before pages backwards: a client that has the tail asks for the
	// entries older than the oldest one it holds, a tail at a time.
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Before   time.Time          `json:"before"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	entries := d.logs.Entries(p.ThreadID)
	if !p.Before.IsZero() {
		// Entries are in append order, which is time order.
		end := sort.Search(len(entries), func(i int) bool { return !entries[i].At.Before(p.Before) })
		entries = entries[:end]
	}
	if len(entries) > threadLogTail {
		entries = entries[len(entries)-threadLogTail:]
	}
	return entries, nil
}
