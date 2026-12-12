package transport

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

// prURLPattern matches the path of a GitHub pull request or a GitLab merge
// request, capturing its number.
var prURLPattern = regexp.MustCompile(`/(?:pull|merge_requests)/([0-9]+)/?$`)

// parsePullRequestURL turns a pasted or agent-supplied link into the ref a
// thread tracks. The link must be an http(s) URL to a pull or merge request;
// the query and fragment are dropped so one request has one key.
func parsePullRequestURL(raw string) (contracts.PullRequestRef, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return contracts.PullRequestRef{}, errors.New("url must be a full link to a pull or merge request")
	}
	m := prURLPattern.FindStringSubmatch(u.Path)
	if m == nil {
		return contracts.PullRequestRef{}, fmt.Errorf("%q is not a pull or merge request link", raw)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return contracts.PullRequestRef{}, fmt.Errorf("%q has no request number", raw)
	}
	u.RawQuery, u.Fragment = "", ""
	return contracts.PullRequestRef{Number: n, URL: u.String()}, nil
}

// attachPullRequest records a pull request on the thread. Attaching a link the
// thread already tracks is a no-op. The forge is not read here: pr.list reads
// each tracked request on demand, so an attach stays cheap.
func (d *Dispatcher) attachPullRequest(ctx context.Context, threadID contracts.ThreadID, rawURL string) (contracts.PullRequestRef, error) {
	ref, err := parsePullRequestURL(rawURL)
	if err != nil {
		return ref, fmt.Errorf("%w: %v", domain.ErrInvalidCommand, err)
	}
	err = d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdPRTrack, ThreadID: threadID, PullRequest: &ref,
	})
	return ref, err
}

// prAttach answers pr.attach: the user attaches a request from the Pull Requests
// panel. It replies with the attached ref; the panel then reloads pr.list.
func (d *Dispatcher) prAttach(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		URL      string             `json:"url"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.ThreadID == "" {
		return nil, errors.New("threadId is required")
	}
	ref, err := d.attachPullRequest(ctx, p.ThreadID, p.URL)
	if err != nil {
		return nil, err
	}
	return ref, nil
}

// handlePRAttachCall serves `tool pr-attach --url`: an agent that opened a pull
// or merge request attaches it to its thread. It answers at once, so a bad link
// is refused in the same pass.
func (s *Server) handlePRAttachCall(w http.ResponseWriter, r *http.Request, req toolCallRequest) {
	ref, err := s.disp.attachPullRequest(r.Context(), req.ThreadID, req.URL)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, domain.ErrInvalidCommand) || errors.Is(err, domain.ErrThreadNotFound) {
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}
	s.disp.auditLog("tool", map[string]any{
		"kind": string(toolbox.KindPRAttach), "agentId": string(req.AgentID), "threadId": string(req.ThreadID),
		"url": ref.URL,
	})
	writeToolJSON(w, map[string]any{"ok": true, "number": ref.Number, "url": ref.URL})
}

// prList answers pr.list for a thread. It records every pull request the forge
// shows for the thread's branch that the thread does not track yet, so earlier
// requests stay tracked when a later one opens, then reads each tracked request.
func (d *Dispatcher) prList(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.ThreadID == "" {
		return nil, errors.New("threadId is required")
	}
	wd := d.threadWorkdir(ctx, p.ThreadID)
	if wd == "" {
		return nil, errors.New("thread has no workdir")
	}

	c := scm.Live()
	list, found := c.Discover(ctx, wd)
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if list.Status == scm.StatusReady {
		for _, ref := range found {
			if st.HasPullRequest(ref.URL) {
				continue
			}
			if err := d.engine.Dispatch(ctx, contracts.Command{
				ID: d.nextID(), Type: contracts.CmdPRTrack, ThreadID: p.ThreadID, PullRequest: &ref,
			}); err != nil {
				return nil, err
			}
		}
		if st, err = d.engine.State(ctx, p.ThreadID); err != nil {
			return nil, err
		}
	}
	return c.Details(ctx, wd, list, st.PullRequests), nil
}

// registerPullRequestHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerPullRequestHandlers(m map[string]handler) {
	addHandler(m, "pr.status", d.rpcPrStatus)
	addHandler(m, "pr.list", d.prList)
	addHandler(m, "pr.attach", d.prAttach)
	addHandler(m, "pr.states", d.rpcPrStates)
	addHandler(m, "pr.commit", d.prAction)
	addHandler(m, "pr.push", d.prAction)
	addHandler(m, "pr.pull", d.prAction)
	addHandler(m, "pr.create", d.prAction)
	addHandler(m, "pr.ready", d.prAction)
	addHandler(m, "pr.merge", d.prAction)
}

func (d *Dispatcher) rpcPrStatus(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Workdir  string             `json:"workdir"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	wd := p.Workdir
	if wd == "" {
		wd = d.threadWorkdir(ctx, p.ThreadID)
	}
	return scm.Fetch(ctx, wd), nil
}

func (d *Dispatcher) rpcPrStates(ctx context.Context, req Request) (any, error) {
	// Takes thread ids, never directories: the daemon resolves each thread's
	// own worktree, so a client cannot point gh at an arbitrary path.
	var p struct {
		ThreadIDs []contracts.ThreadID `json:"threadIds"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return threadStates(p.ThreadIDs, func(id contracts.ThreadID) string {
		st, err := d.engine.State(ctx, id)
		if err != nil || st.Worktree == nil {
			return ""
		}
		return d.threadWorkdir(ctx, id)
	}, d.prBoard.Peek, d.dirtyBoard.Peek), nil
}

// prAction runs one git or forge write from the PR tab in the thread's worktree.
// It takes only a threadId, never a workdir: a write must not land in a
// directory the client chose. Agent tool calls do not reach it.
func (d *Dispatcher) prAction(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Message  string             `json:"message"`
		All      bool               `json:"all"`
		Title    string             `json:"title"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.ThreadID == "" {
		return nil, errors.New("threadId is required")
	}
	wd := d.threadWorkdir(ctx, p.ThreadID)
	if wd == "" {
		return nil, errors.New("thread has no workdir")
	}
	c := scm.Live()
	var (
		msg string
		err error
	)
	switch req.Method {
	case "pr.commit":
		msg, err = c.Commit(ctx, wd, p.Message, p.All)
	case "pr.push":
		msg, err = c.Push(ctx, wd)
	case "pr.pull":
		msg, err = c.Pull(ctx, wd)
	case "pr.create":
		msg, err = c.CreateRequest(ctx, wd, p.Title)
	case "pr.ready":
		msg, err = c.MarkReady(ctx, wd)
	case "pr.merge":
		msg, err = c.Merge(ctx, wd)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"message": msg}, nil
}
