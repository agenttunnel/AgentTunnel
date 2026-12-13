package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// subthreadSender labels a subthread's report in the parent's mailbox. It is not
// an agent id: the report comes from a thread, not from one of its agents.
const subthreadSender = contracts.AgentID("subthread")

// startSubthread opens a new thread for a part of the parent's work that ships
// on its own, and runs the task as that thread's first turn. The
// subthread is a thread of its own with its own orchestrator, filed under the
// parent's project, or under projectID when the lead names another project.
// The turn runs in the background; the parent's tool call returns as soon as
// the subthread exists.
//
// A subthread of a review of several requests gets a checkout for each request
// in picks (nil means all of them), so the change is made where its request
// lives; the task then carries the list of checkouts.
func (d *Dispatcher) startSubthread(ctx context.Context, parent contracts.ThreadID, task, projectID string, picks []contracts.Checkout) (contracts.ThreadID, error) {
	if d.orch == nil || d.runner == nil {
		return "", errors.New("subthreads are unavailable")
	}
	if strings.TrimSpace(task) == "" {
		return "", fmt.Errorf("%w: subthread task is required", domain.ErrInvalidCommand)
	}
	st, err := d.engine.State(ctx, parent)
	if err != nil {
		return "", err
	}
	if !st.Exists {
		return "", fmt.Errorf("%w: thread %q", domain.ErrThreadNotFound, parent)
	}
	projectID = strings.TrimSpace(projectID)
	foreign := projectID != "" && projectID != st.ProjectID
	if foreign {
		// Another project has nothing to share with the parent's checkout.
		if _, err := d.projectPath(projectID); err != nil {
			return "", fmt.Errorf("%w: %v", domain.ErrInvalidCommand, err)
		}
	} else {
		// The child's branch is cut from the parent's, so the parent's worktree
		// must be live first: re-cut if it vanished. If that cannot be done, no
		// subthread is created.
		if err := d.ensureWorktree(ctx, parent, ""); err != nil {
			return "", err
		}
		if st, err = d.engine.State(ctx, parent); err != nil {
			return "", err
		}
	}

	// The spawn is validated against the parent first, so a refused subthread
	// creates nothing.
	child := d.newThreadID()
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdSubthreadSpawn, ThreadID: parent,
		Subthread: &contracts.SubthreadSpawned{ThreadID: child},
	}); err != nil {
		return "", err
	}
	create := contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: child,
		ProjectID: st.ProjectID, General: st.General, ParentThreadID: parent,
		Owner: contracts.ThreadOwnerOrchestrator,
	}
	if foreign {
		// A subthread in another project gets its own worktree there, so its
		// agents never touch that project's checkout. A project that is not a
		// repository runs on its path, as a top-level thread would. It is no
		// longer General: it belongs to that project.
		create.ProjectID = projectID
		create.General = false
		create.Worktree = d.createWorktreeRef(ctx, projectID, subthreadTitle(task), child)
	} else if len(st.Checkouts) > 0 {
		// A review of several requests: one checkout per request, each cut from
		// that request's review branch, the first one the subthread's own.
		if picks == nil {
			picks = st.ReviewRequests()
		}
		repo, err := d.projectPath(st.ProjectID)
		if err != nil {
			return "", err
		}
		cuts, err := cutRequests(ctx, repo, subthreadTitle(task), string(child), picks)
		if err != nil {
			return "", err
		}
		create.Worktree = &cuts[0].Worktree
		create.Checkouts = cuts[1:]
		task += checkoutsSection(cuts)
	} else if st.Worktree != nil {
		// A subthread in the parent's project is stacked on the parent: its own
		// worktree, on a branch cut from the parent's committed work, whose pull
		// request targets the parent's branch. A parent with no worktree (the
		// project is not a repository) leaves the child on the project path too.
		ref, err := d.stackedWorktree(ctx, st.ProjectID, subthreadTitle(task), child, st.Worktree.Branch)
		if err != nil {
			return "", err
		}
		create.Worktree = ref
	}
	if err := d.engine.Dispatch(ctx, create); err != nil {
		d.dropWorktree(ctx, create.ProjectID, create.Worktree)
		if repo, rerr := d.projectPath(create.ProjectID); rerr == nil {
			discardCheckouts(ctx, repo, create.Checkouts)
		}
		return "", err
	}
	// The first turn is what materializes the subthread in its own log.
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdTurnStart, ThreadID: child, Text: task,
	}); err != nil {
		return "", err
	}

	// The turn outlives the tool call that started it, so it must not inherit
	// that call's cancellation. Claiming the thread's turn slot lets the user
	// stop the subthread like any other thread.
	turnCtx, done, err := d.beginTurn(context.WithoutCancel(ctx), child)
	if err != nil {
		return "", err
	}
	go func() {
		defer done()
		// A subthread turn reports its own status on the same schedule as a user
		// turn; the loop stops when the turn context ends.
		stopReports := d.startStatusReports(turnCtx, child)
		defer stopReports()
		// The same gate as a user turn: if the worktree vanished since the spawn,
		// it is cut again before any agent runs.
		runErr := d.ensureWorktree(turnCtx, child, "")
		if runErr == nil {
			runErr = d.orch.RunTurn(turnCtx, child, task)
		}
		d.reportSubthread(turnCtx, parent, child, runErr)
	}()
	return child, nil
}

// reportSubthread hands a finished subthread's outcome to the parent's lead. The
// summary is the subthread's final orchestrator message; a turn that failed or
// was stopped reports that instead. The message goes through the parent's peer
// mailbox, so the lead reads it on the parent's next pass.
func (d *Dispatcher) reportSubthread(turnCtx context.Context, parent, child contracts.ThreadID, runErr error) {
	ctx := context.WithoutCancel(turnCtx)
	title := string(child)
	summary := ""
	if st, err := d.engine.State(ctx, child); err == nil {
		if st.Title != "" && st.Title != contracts.DefaultThreadTitle {
			title = st.Title
		}
		for i := len(st.Messages) - 1; i >= 0; i-- {
			if st.Messages[i].Author == "orchestrator" {
				summary = st.Messages[i].Text
				break
			}
		}
	}

	var body string
	switch {
	case runErr != nil && turnCtx.Err() != nil:
		body = fmt.Sprintf("Subthread %q was stopped before it finished.", title)
	case runErr != nil:
		body = fmt.Sprintf("Subthread %q failed: %s", title, runErr.Error())
	case strings.TrimSpace(summary) == "":
		body = fmt.Sprintf("Subthread %q finished without a summary.", title)
	default:
		body = fmt.Sprintf("Subthread %q finished. Its summary:\n%s", title, summary)
	}

	// A solo parent has no lead to read a mailbox, so the transcript is its only
	// reader and the report goes there alone.
	parentSolo := false
	if pst, err := d.engine.State(ctx, parent); err == nil {
		parentSolo = pst.Solo()
	}
	// The lead reads its mailbox only on a pass. When the parent's turn is already
	// over, the report would otherwise sit there unseen, so it always lands in the
	// transcript too, where the user can read it.
	if !parentSolo {
		if err := d.runner.PostMessage(ctx, parent, subthreadSender, "orchestrator", body); err != nil {
			// The lead has no inbox to read from (peer messaging was turned off after
			// the subthread started).
			d.auditLog("subthread.report", map[string]any{
				"threadId": string(parent), "subthreadId": string(child), "error": err.Error(),
			})
		}
	}
	_ = d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdMessageAppend, ThreadID: parent,
		Message: &contracts.MessageSent{MessageID: d.nextID(), Author: string(subthreadSender), Text: body},
	})
}

// subthreadTitle names a subthread's worktree branch after the first words of
// its task.
func subthreadTitle(task string) string {
	words := strings.Fields(task)
	if len(words) > 6 {
		words = words[:6]
	}
	return strings.Join(words, " ")
}
