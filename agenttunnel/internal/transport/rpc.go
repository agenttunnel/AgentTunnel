package transport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/actionlog"
	"github.com/agenttunnel/agenttunnel-go/internal/attachments"
	"github.com/agenttunnel/agenttunnel-go/internal/checkpoint"
	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
	"github.com/agenttunnel/agenttunnel-go/internal/knowledge"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/models"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
	"github.com/agenttunnel/agenttunnel-go/internal/sources"
	"github.com/agenttunnel/agenttunnel-go/internal/steering"
	"github.com/agenttunnel/agenttunnel-go/internal/update"
	"github.com/agenttunnel/agenttunnel-go/internal/usage"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// Request is a client->server RPC call.
type Request struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is a server->client reply or, when Method is set, a pushed event.
type Response struct {
	ID     string    `json:"id,omitempty"`
	Result any       `json:"result,omitempty"`
	Error  *RPCError `json:"error,omitempty"`
	Method string    `json:"method,omitempty"`
	Params any       `json:"params,omitempty"`
}

// RPCError is a JSON-RPC style error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// DispatcherDeps are the services an RPC dispatcher routes to.
type DispatcherDeps struct {
	Engine       *domain.Engine
	Runner       *orchestrator.Runner
	Orchestrator *orchestrator.Orchestrator
	Ledger       *usage.Ledger
	Logs         *logstore.Store
	Roles        *contracts.RoleRegistry
	Registry     *providers.Registry
	Settings     *settings.Store
	Models       *models.Service
	Steering     *steering.Box
	Audit        actionlog.Func
	Updater      *update.Updater
	// Version is the release version embedded at link time, reported by app.info.
	Version string
	// HarnessUpdates checks and upgrades the provider CLIs themselves. Nil
	// reports none; this is distinct from Updater, which updates AgentTunnel.
	HarnessUpdates *providers.HarnessUpdater
	// Limits reports subscription usage left per harness. Nil reports none.
	Limits *providers.LimitsProvider
	// Relay drives the outbound relay client. Nil when the daemon has no relay.
	Relay RelayControl
	// Attachments stores image uploads. Nil refuses image-bearing turns.
	Attachments *attachments.Store
	// Checkpoints snapshots worktrees around each turn. Nil runs turns with no
	// checkpoints, and rewind is conversation-only.
	Checkpoints *checkpoint.Store
	// Knowledge is the environment's knowledge graph; nil leaves it unavailable.
	Knowledge *knowledge.Graph
	// Workflows stores saved workflows and their runs. Nil leaves them unavailable.
	Workflows *workflow.Store
	// BaseCtx is the daemon's lifetime context. Detached turns run against it,
	// so a client socket closing cannot cancel them; only the daemon going
	// away or thread.turn.stop can. Nil falls back to context.Background.
	BaseCtx context.Context
	// Shutdown triggers a graceful daemon shutdown for the daemon.shutdown RPC.
	// The assembly sets it; nil makes the RPC a no-op acknowledgement.
	Shutdown func()
	// Remote drives WhatsApp connectivity for the Remote section. Nil reports it
	// unavailable.
	Remote RemoteControl
	// Clock and StatusTick drive the per-turn workflow status report. Nil uses
	// real time; tests inject a controllable ticker and clock.
	Clock      domain.Clock
	StatusTick StatusTicker
}

// StatusTicker returns a tick channel and a stop function for a period. It is
// the seam tests use to fire status reports without sleeping.
type StatusTicker func(time.Duration) (<-chan time.Time, func())

// RelayControl is the outbound relay client as the RPC surface drives it.
// internal/relay implements it, so the transport never imports the relay.
type RelayControl interface {
	// Status reports the relay configuration and whether a daemon socket is up.
	Status() RelayStatus
	// Enable validates a relay URL, saves it, and connects. Disable stops it.
	Enable(url string) error
	Disable() error
	// PairStart mints a pairing code the relay will accept once.
	PairStart(ctx context.Context) (PairOffer, error)
	// Devices lists the phones paired with this instance.
	Devices() []RelayDevice
	// Unpair revokes one device, or every device when all is set.
	Unpair(ctx context.Context, clientID string, all bool) error
	// StartTunnel serves a relay on the LAN inside this daemon and points the
	// relay client at it. It returns once the daemon socket is up. StopTunnel
	// closes it; TunnelStatus reports it.
	StartTunnel(ctx context.Context) (TunnelStatus, error)
	StopTunnel() error
	TunnelStatus() TunnelStatus
}

// TunnelStatus describes the in-app relay. LANURL is the address a phone dials
// and is empty when the tunnel is off.
type TunnelStatus struct {
	Listening bool   `json:"listening"`
	Port      int    `json:"port,omitempty"`
	LANURL    string `json:"lanUrl,omitempty"`
}

// RelayStatus is the relay configuration plus live connection state.
type RelayStatus struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url"`
	Connected bool   `json:"connected"`
	Instance  string `json:"instance,omitempty"`
	// LANHost is this machine's private IPv4 address, for the pairing QR when
	// the saved relay URL points at loopback. Empty when there is none.
	LANHost string `json:"lanHost,omitempty"`
}

// PairOffer is a pairing code and the time the relay stops accepting it.
type PairOffer struct {
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
}

// RelayDevice is a phone paired with this instance. The token lives only in
// the relay and on the phone; this record is the desktop's view of the pairing.
type RelayDevice struct {
	ClientID string    `json:"clientId"`
	Name     string    `json:"name"`
	PairedAt time.Time `json:"pairedAt"`
}

// Dispatcher routes RPC methods to the daemon's services.
type Dispatcher struct {
	engine         *domain.Engine
	runner         *orchestrator.Runner
	orch           *orchestrator.Orchestrator
	ledger         *usage.Ledger
	logs           *logstore.Store
	roles          *contracts.RoleRegistry
	registry       *providers.Registry
	settings       *settings.Store
	models         *models.Service
	steering       *steering.Box
	audit          actionlog.Func
	updater        *update.Updater
	version        string
	harnessUpdates *providers.HarnessUpdater
	limits         *providers.LimitsProvider
	relay          RelayControl
	remote         RemoteControl
	master         *orchestrator.Master
	attach         *attachments.Store
	checkpoints    *checkpoint.Store
	knowledge      *knowledge.Graph
	workflows      *workflow.Store
	// fetch brings url and repo sources into a thread's folder; the zero value
	// fetches public addresses only.
	fetch sources.Fetcher
	// wf runs the saved workflows; see workflow.go.
	wf               workflowRunner
	workflowNotifier func(runID string)
	prBoard          *scm.Board
	dirtyBoard       *scm.DirtyBoard
	baseCtx          context.Context
	shutdown         func()
	seq              atomic.Int64

	// handlers routes an RPC method to its answering function. One entry per
	// method; see buildHandlers.
	handlers map[string]handler

	// remoteNotifier broadcasts Remote section changes. Set after the server
	// exists, since the dispatcher is built first.
	remoteNotifier func(RemoteStatus)
	// settingsNotifier pushes the settings view after every settings.set, so
	// each open client reflects a change made in another one.
	settingsNotifier func(SettingsView)
	// clock and statusTick drive the per-turn workflow status report.
	clock      domain.Clock
	statusTick StatusTicker

	// turns gates one running turn per thread and lets clients stop it.
	turnsMu sync.Mutex
	turns   map[contracts.ThreadID]turnRun

	// watch holds the reviews clients are showing; see review_watch.go.
	watch reviewWatch

	// worktreeFailures holds, per thread, the reason its last first-worktree cut
	// failed. It only dedupes the audit line: every turn still retries the cut.
	worktreeMu       sync.Mutex
	worktreeFailures map[contracts.ThreadID]string

	// forge fetches pull request heads for review mode; the zero value means
	// the real CLIs. Only tests set it.
	forge scm.Client

	// shellStarted, when set by a test, runs once a thread.runCommand child is
	// live. Nil in production.
	shellStarted func()

	// questions holds the blocked `tool ask` calls, keyed by thread and question.
	questions *questionBroker

	// schedMu guards the thread scheduler's index: which threads are waiting
	// on which dependencies, and which have a trigger turn being started.
	schedMu     sync.Mutex
	schedArmed  map[contracts.ThreadID]map[contracts.ThreadID]bool
	schedFiring map[contracts.ThreadID]bool
}

// NewDispatcher constructs a dispatcher.
func NewDispatcher(d DispatcherDeps) *Dispatcher {
	base := d.BaseCtx
	if base == nil {
		base = context.Background()
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.StatusTick == nil {
		d.StatusTick = realStatusTick
	}
	disp := &Dispatcher{
		questions:      newQuestionBroker(),
		baseCtx:        base,
		shutdown:       d.Shutdown,
		engine:         d.Engine,
		runner:         d.Runner,
		orch:           d.Orchestrator,
		ledger:         d.Ledger,
		logs:           d.Logs,
		roles:          d.Roles,
		registry:       d.Registry,
		settings:       d.Settings,
		models:         d.Models,
		steering:       d.Steering,
		audit:          d.Audit,
		updater:        d.Updater,
		version:        d.Version,
		harnessUpdates: d.HarnessUpdates,
		limits:         d.Limits,
		relay:          d.Relay,
		remote:         d.Remote,
		attach:         d.Attachments,
		checkpoints:    d.Checkpoints,
		knowledge:      d.Knowledge,
		workflows:      d.Workflows,
		clock:          d.Clock,
		statusTick:     d.StatusTick,
		prBoard:        scm.NewBoard(scm.Fetch, prBoardTTL),
		dirtyBoard:     scm.NewDirtyBoard(scm.Dirty, dirtyBoardTTL),
	}
	disp.master = orchestrator.NewMaster(orchestrator.MasterDeps{
		Runner: d.Runner, Engine: d.Engine, Settings: d.Settings, Models: d.Models,
	})
	disp.handlers = disp.buildHandlers()
	return disp
}

// prBoardTTL bounds how stale a thread board's PR state may be. Each refresh
// is one gh call per worktree, so the board never polls faster than this.
const prBoardTTL = 60 * time.Second

// dirtyBoardTTL matches the board's 20s poll: uncommitted work should move
// columns about as fast as the poll can show it. git status is local and cheap.
const dirtyBoardTTL = 20 * time.Second

// ThreadPR is the PR a thread's worktree branch has, as the thread board shows it.
type ThreadPR struct {
	Number         int    `json:"number"`
	URL            string `json:"url"`
	State          string `json:"state"` // open | merged | closed
	Draft          bool   `json:"draft"`
	ReviewDecision string `json:"reviewDecision"` // approved | changes_requested | review_required | none
}

// ThreadState is what the thread board knows about one thread's worktree.
type ThreadState struct {
	PR *ThreadPR `json:"pr,omitempty"`
	// PRKnown reports whether the forge cache has answered for this worktree.
	// An absent PR with PRKnown false means "not fetched yet", not "no PR"; the
	// daily worktree scan waits for it before deciding a checkout has no PR.
	PRKnown bool `json:"prKnown,omitempty"`
	Dirty   bool `json:"dirty"`
}

// threadStates maps each thread with a worktree to its branch PR and dirty flag.
// workdir returns the thread's worktree directory, or "" when it has none;
// peekPR and peekDirty read the cached forge snapshot and working-tree state for
// a directory, ok=false until the first fetch lands. Unknown state reads as no
// PR and clean, so the thread lands in the PR column rather than erroring.
// Threads without a worktree are omitted.
func threadStates(
	ids []contracts.ThreadID,
	workdir func(contracts.ThreadID) string,
	peekPR func(dir string) (scm.Snapshot, bool),
	peekDirty func(dir string) (dirty bool, ok bool),
) map[contracts.ThreadID]ThreadState {
	out := make(map[contracts.ThreadID]ThreadState, len(ids))
	for _, id := range ids {
		wd := workdir(id)
		if wd == "" {
			continue
		}
		var st ThreadState
		if dirty, ok := peekDirty(wd); ok {
			st.Dirty = dirty
		}
		if snap, ok := peekPR(wd); ok {
			st.PRKnown = true
			if snap.Request != nil {
				r := snap.Request
				st.PR = &ThreadPR{Number: r.Number, URL: r.URL, State: r.State, Draft: r.Draft, ReviewDecision: r.Review}
			}
		}
		out[id] = st
	}
	return out
}

// maxSummaryPromptRunes bounds the searchable prompt in the thread list: the
// openers are short, and the list is shipped whole on every state change.
const maxSummaryPromptRunes = 200

// blankThread finds the project's newest blank thread: a top-level user
// thread nothing has happened in yet (no messages, agents, worktree, draft,
// issue or schedule), not archived. thread.open reuses it.
func (d *Dispatcher) blankThread(ctx context.Context, projectID string) (contracts.ThreadID, bool, error) {
	ids, err := d.engine.Threads(ctx)
	if err != nil {
		return "", false, err
	}
	var best contracts.ThreadID
	var bestAt time.Time
	for _, id := range ids {
		st, err := d.engine.State(ctx, id)
		if err != nil {
			return "", false, err
		}
		if st.ProjectID != projectID || st.ParentThreadID != "" || st.Archived ||
			st.Owner.Normalized() != contracts.ThreadOwnerUser ||
			len(st.Messages) > 0 || len(st.Agents) > 0 || st.Worktree != nil ||
			st.Draft || st.Issue != nil || st.Waiting != nil {
			continue
		}
		if best == "" || st.CreatedAt.After(bestAt) {
			best, bestAt = id, st.CreatedAt
		}
	}
	return best, best != "", nil
}

// firstUserPrompt returns the thread's first human message, truncated to the
// list-search budget. Threads started only by agents have none.
func firstUserPrompt(st *domain.ThreadState) string {
	for _, m := range st.Messages {
		if m.Author != "user" {
			continue
		}
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}
		r := []rune(text)
		if len(r) > maxSummaryPromptRunes {
			return string(r[:maxSummaryPromptRunes])
		}
		return text
	}
	return ""
}

// ThreadSummary is the list-row projection of a thread.
type ThreadSummary struct {
	ID        contracts.ThreadID `json:"id"`
	Title     string             `json:"title"`
	ProjectID string             `json:"projectId,omitempty"`
	General   bool               `json:"general,omitempty"`
	// FirstPrompt is the first human message, truncated so list search can
	// match against what the thread was actually asked to do.
	FirstPrompt string    `json:"firstPrompt,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt"`
	Messages    int       `json:"messages"`
	Agents      int       `json:"agents"`
	// Harness is the provider of a solo thread's only agent, so the sidebar
	// row can carry the same harness tint as the graph node. Empty otherwise.
	Harness  contracts.Harness `json:"harness,omitempty"`
	AutoMode bool              `json:"autoMode"`
	Archived bool              `json:"archived"`
	// ParentThreadID marks a subthread and names the thread that started it.
	ParentThreadID contracts.ThreadID `json:"parentThreadId,omitempty"`
	// PipelineFrom names the previous pipeline stage (the plan a build
	// implements, the build a review reads); Mode is this thread's own.
	PipelineFrom contracts.ThreadID   `json:"pipelineFrom,omitempty"`
	Mode         contracts.ThreadMode `json:"mode"`
	// Owner records who started the thread; absent means user (pre-change logs).
	Owner    contracts.ThreadOwner  `json:"owner,omitempty"`
	Worktree *contracts.WorktreeRef `json:"worktree,omitempty"`
	Draft    bool                   `json:"draft,omitempty"`
	Issue    *contracts.IssueRef    `json:"issue,omitempty"`
	// SoloRuntime is the thread's solo override; nil means orchestrator mode.
	SoloRuntime *contracts.LeadRuntime `json:"soloRuntime,omitempty"`
	// ReviewURL and ReviewBatch are the request a review opened on and the batch
	// it belongs to; empty for a thread that is not a review or a single one.
	ReviewURL   string `json:"reviewUrl,omitempty"`
	ReviewBatch string `json:"reviewBatch,omitempty"`
	// PlanRuntimes is the thread's plan panel; empty means not a plan thread.
	PlanRuntimes []contracts.LeadRuntime `json:"planRuntimes,omitempty"`
	// DesignRuntime is the thread's designer; nil means not a design thread.
	DesignRuntime *contracts.LeadRuntime `json:"designRuntime,omitempty"`

	// Staleness is derived: a thread with running agents never goes stale.
	RunningAgents     int  `json:"runningAgents"`
	StaleAfterSeconds int  `json:"staleAfterSeconds"`
	Stale             bool `json:"stale"`

	// Waiting is the thread's armed schedule, nil once it fired or was
	// cancelled; TriggeredFrom records what fired the last scheduled turn.
	Waiting       *contracts.ScheduleSpec `json:"waiting,omitempty"`
	TriggeredFrom []contracts.ThreadID    `json:"triggeredFrom,omitempty"`
	// ControlledBy names the thread that controls this one; empty means the
	// user runs it.
	ControlledBy contracts.ThreadID `json:"controlledBy,omitempty"`
	// LastSeenAt is when a user last opened the thread; nil is never. A pointer
	// keeps the zero time off the wire for never-viewed threads.
	LastSeenAt *time.Time `json:"lastSeenAt,omitempty"`
	// Unseen is derived: the newest completed turn ended after the last view.
	Unseen bool `json:"unseen"`
	// PendingQuestions counts agent questions still waiting on the human, so
	// clients can flag a thread that needs an answer without loading it.
	PendingQuestions int `json:"pendingQuestions,omitempty"`
	// FixOf names the reviews that handed this thread findings to fix, so a
	// fix thread links back to its review. Derived from each review's
	// ReviewFixes; absent on threads no review started.
	FixOf []ReviewFixOrigin `json:"fixOf,omitempty"`
}

// ReviewFixOrigin is one review a thread fixes findings for, with the
// findings it was handed (every batch from that review, oldest first).
type ReviewFixOrigin struct {
	ReviewID contracts.ThreadID        `json:"reviewId"`
	Findings []contracts.ReviewFinding `json:"findings"`
}

// fixOrigins indexes every review's fix links by the thread that fixes them.
func fixOrigins(reviews []*domain.ThreadState) map[contracts.ThreadID][]ReviewFixOrigin {
	out := map[contracts.ThreadID][]ReviewFixOrigin{}
	for _, st := range reviews {
		for _, fix := range st.ReviewFixes {
			list := out[fix.ThreadID]
			if n := len(list); n > 0 && list[n-1].ReviewID == st.ID {
				list[n-1].Findings = append(list[n-1].Findings, fix.Findings...)
			} else {
				list = append(list, ReviewFixOrigin{ReviewID: st.ID, Findings: append([]contracts.ReviewFinding(nil), fix.Findings...)})
			}
			out[fix.ThreadID] = list
		}
	}
	return out
}

// soleHarness names the harness of a thread's only agent, or "" when the
// thread has zero or several agents.
func soleHarness(st *domain.ThreadState) contracts.Harness {
	if len(st.Agents) != 1 {
		return ""
	}
	for _, a := range st.Agents {
		return a.Harness
	}
	return ""
}

// AgentView pairs an agent with its accumulated usage.
type AgentView struct {
	Agent contracts.Agent      `json:"agent"`
	Usage contracts.TokenUsage `json:"usage"`
}

type (
	createThreadParams struct {
		Title     string `json:"title"`
		ProjectID string `json:"projectId"`
		// General creates a thread with no project: no worktree, home as its
		// working directory. Sent without a projectId.
		General bool `json:"general,omitempty"`
		// Worktree cuts the thread's worktree up front instead of on its first turn.
		Worktree bool `json:"worktree"`
		// Draft creates a thread that waits for its first turn. Worktree is
		// ignored: the first turn cuts it.
		Draft       bool                `json:"draft,omitempty"`
		Description string              `json:"description,omitempty"`
		Issue       *contracts.IssueRef `json:"issue,omitempty"`
	}
	forkThreadParams struct {
		ThreadID  contracts.ThreadID `json:"threadId"`
		MessageID string             `json:"messageId"`
	}
	threadParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
	}
	turnParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Text     string             `json:"text"`
		// Attachments are workdir-relative files or folders the composer attached.
		// They reach the agent's prompt, not the transcript.
		Attachments []string `json:"attachments,omitempty"`
		// Images are attachment ids minted by a prior POST /attachments
		// upload. They render in the transcript and reach harnesses that
		// accept image input.
		Images []string `json:"images,omitempty"`
		// Detach runs the turn against the daemon's lifetime context and replies
		// at once, so a client (agenttunnel run) can exit while the work continues.
		Detach bool `json:"detach,omitempty"`
	}
	setBoolParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Enabled  bool               `json:"enabled"`
	}
	setLeadsParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Count    int                `json:"count"`
	}
	// setAutoApprovedModelsParams replaces a thread's auto-mode allowlist, keyed
	// by harness. An empty object clears it, so the thread inherits the
	// environment's lists.
	setAutoApprovedModelsParams struct {
		ThreadID contracts.ThreadID   `json:"threadId"`
		Models   *map[string][]string `json:"models"`
	}
	setLeadRuntimeParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Index    int                `json:"index"`
		Harness  contracts.Harness  `json:"harness,omitempty"`
		Model    string             `json:"model,omitempty"`
		Variant  string             `json:"variant,omitempty"`
	}
	// setSoloParams sets or clears a thread's solo runtime. An empty Harness
	// clears it: the decider and projector define that semantics.
	setSoloParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Harness  contracts.Harness  `json:"harness,omitempty"`
		Model    string             `json:"model,omitempty"`
		Variant  string             `json:"variant,omitempty"`
	}
	// setPlanParams sets or clears a thread's plan panel. An empty list clears
	// it: the decider and projector define that semantics.
	setPlanParams struct {
		ThreadID contracts.ThreadID      `json:"threadId"`
		Runtimes []contracts.LeadRuntime `json:"runtimes"`
	}
	// setDesignParams sets or clears a thread's design runtime, flat like
	// setSoloParams. An empty Harness clears it.
	setDesignParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Harness  contracts.Harness  `json:"harness,omitempty"`
		Model    string             `json:"model,omitempty"`
		Variant  string             `json:"variant,omitempty"`
	}
	// setInterviewParams turns a solo thread's PR interview on or off.
	setInterviewParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Enabled  bool               `json:"enabled"`
		// Agents is how many reviewers read the request in parallel; nil keeps
		// the thread's current count.
		Agents *int `json:"agents,omitempty"`
	}
	setRoleRuntimeParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Role     string             `json:"role"`
		Harness  contracts.Harness  `json:"harness,omitempty"`
		Model    string             `json:"model,omitempty"`
		Variant  string             `json:"variant,omitempty"`
	}
	agentParams struct {
		AgentID contracts.AgentID `json:"agentId"`
	}
	agentLogParams struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		AgentID  contracts.AgentID  `json:"agentId"`
	}
)

// threadLogTail bounds thread.logs: the desktop log box shows this many recent
// lines, so the restore never ships a whole long-running thread over the
// socket. A client that wants more pages backwards with `before`.
const threadLogTail = 400

const defaultStaleAfterSeconds = 30 * 60

// runTurn starts a user turn: it refuses master conversations (agents cannot
// run in chat history), claims the thread's turn slot first, so a busy
// thread is refused before cmd is recorded, and the turn's image attachments
// must resolve to readable files before cmd is recorded too. It then records
// cmd and runs the lead orchestrators on text. A stop from the client is
// reported as ok, not an error.
func (d *Dispatcher) runTurn(ctx context.Context, threadID contracts.ThreadID, text string, cmd contracts.Command) (any, error) {
	if err := d.refuseMasterTurn(ctx, threadID); err != nil {
		return nil, err
	}
	turnCtx, done, err := d.beginTurn(ctx, threadID)
	if err != nil {
		return nil, err
	}
	defer done()
	// The turn-start gate runs before any agent: the thread's worktree must exist
	// (cut on the first turn, restored if it vanished) or the turn does not run.
	if err := d.ensureWorktree(ctx, threadID, text); err != nil {
		return nil, err
	}
	// Attachment files resolve before the turn is recorded: a message that
	// names an image the harness cannot read would otherwise sit in the
	// transcript as if it had been delivered.
	inputs, err := d.imageInputs(threadID, cmd.Images)
	if err != nil {
		return nil, err
	}
	// The baseline is taken before the anchor is dispatched, so the turn's
	// changes start from this snapshot.
	ck := d.beginCheckpoint(ctx, threadID, &cmd)
	if err := d.engine.Dispatch(ctx, cmd); err != nil {
		ck.abandon(ctx)
		return nil, err
	}
	// Deferred after done, so the result snapshot lands before the turn slot is
	// released: the next turn's baseline cannot race it.
	defer ck.finish(ctx)
	// Status reports run beside the orchestrator, not inside its pass loop, so a
	// long pass still shows progress. The stop func joins the goroutine before
	// the turn slot is released.
	stopReports := d.startStatusReports(turnCtx, threadID)
	defer stopReports()

	if err := d.orch.RunTurn(turnCtx, threadID, text, inputs...); err != nil {
		if turnCtx.Err() != nil {
			return map[string]any{"ok": true, "stopped": true}, nil
		}
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// resolveImages decodes uploaded attachment ids into their stored meta, so a
// turn can record them in the transcript. Raw ids are never forwarded: only
// pairs the store can vouch for pass through.
func (d *Dispatcher) resolveImages(threadID contracts.ThreadID, ids []string) ([]contracts.ImageRef, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > contracts.MaxTurnImages {
		return nil, fmt.Errorf("a turn carries at most %d images", contracts.MaxTurnImages)
	}
	if d.attach == nil {
		return nil, errors.New("image attachments are unavailable")
	}
	var refs []contracts.ImageRef
	for _, id := range ids {
		if !contracts.ValidImageID(id) {
			return nil, fmt.Errorf("%q is not an attachment id", id)
		}
		ref, err := d.attach.Meta(threadID, id)
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// imageInputs maps recorded refs to the files the harnesses read. The store
// resolves each path from the thread's own directory. A ref that cannot be
// resolved is an error, never a silent drop: the transcript records the image
// the moment the turn starts, so it must be readable by then.
func (d *Dispatcher) imageInputs(threadID contracts.ThreadID, refs []contracts.ImageRef) ([]providers.ImageInput, error) {
	if d.attach == nil || len(refs) == 0 {
		return nil, nil
	}
	var inputs []providers.ImageInput
	for _, r := range refs {
		path := d.attach.Path(threadID, r.ID)
		if path == "" {
			return nil, fmt.Errorf("attachment %s is not readable", r.ID)
		}
		inputs = append(inputs, providers.ImageInput{Path: path, Mime: r.Mime, Name: r.Name})
	}
	return inputs, nil
}

// startDetachedTurn claims the thread's turn slot against the daemon's lifetime
// context and runs the turn in the background, replying at once. The caller's
// socket closing cannot cancel it — only thread.turn.stop or daemon shutdown
// can. The slot is released when the goroutine finishes, so a stopped turn
// keeps it until it unwinds, exactly like a foreground turn.
func (d *Dispatcher) startDetachedTurn(ctx context.Context, threadID contracts.ThreadID, text string, cmd contracts.Command) (any, error) {
	if d.orch == nil || d.engine == nil {
		return nil, errors.New("detached turns are unavailable")
	}
	if err := d.refuseMasterTurn(ctx, threadID); err != nil {
		return nil, err
	}
	// A caller with no daemon context (a bare dispatcher in a test) still gets
	// a turn that outlives its socket. A daemon context that is already
	// cancelled is respected: shutdown must not start new work.
	base := d.baseCtx
	if base == nil {
		base = context.WithoutCancel(ctx)
	}
	turnCtx, done, err := d.beginTurn(base, threadID)
	if err != nil {
		return nil, err
	}
	// Image attachments must resolve before cmd is recorded: a detached
	// turn that cannot deliver them leaves no transcript entry either.
	inputs, err := d.imageInputs(threadID, cmd.Images)
	if err != nil {
		done()
		return nil, err
	}
	go func() {
		defer done()
		if err := d.ensureWorktree(base, threadID, text); err != nil {
			d.auditLog("turn.detached.failed", map[string]any{"threadId": string(threadID), "error": err.Error()})
			return
		}
		ck := d.beginCheckpoint(base, threadID, &cmd)
		if err := d.engine.Dispatch(base, cmd); err != nil {
			ck.abandon(base)
			d.auditLog("turn.detached.failed", map[string]any{"threadId": string(threadID), "error": err.Error()})
			return
		}
		defer ck.finish(base)
		if err := d.orch.RunTurn(turnCtx, threadID, text, inputs...); err != nil {
			if turnCtx.Err() != nil {
				d.auditLog("turn.detached.stopped", map[string]any{"threadId": string(threadID)})
				return
			}
			d.auditLog("turn.detached.failed", map[string]any{"threadId": string(threadID), "error": err.Error()})
		}
	}()
	return map[string]any{"ok": true, "detached": true, "threadId": string(threadID)}, nil
}

// Shutdown asks the daemon assembly to shut down gracefully. It is called by
// the server after the daemon.shutdown reply is written.
func (d *Dispatcher) Shutdown() {
	if d.shutdown != nil {
		d.shutdown()
	}
}

// realStatusTick is the production status ticker.
func realStatusTick(period time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(period)
	return t.C, t.Stop
}

// startStatusReports starts a thread's per-turn status ticker. A thread with no
// configured period starts nothing. The returned stop function ends the loop and
// waits for it to exit, so no report can land after the turn is done.
func (d *Dispatcher) startStatusReports(ctx context.Context, threadID contracts.ThreadID) func() {
	if d.engine == nil || d.clock == nil || d.statusTick == nil {
		return func() {}
	}
	period := d.statusPeriod(ctx, threadID)
	if period <= 0 {
		return func() {}
	}
	tick, stopTick := d.statusTick(time.Duration(period) * time.Second)
	reportCtx, cancel := context.WithCancel(ctx)
	start := d.clock()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-reportCtx.Done():
				return
			case _, ok := <-tick:
				if !ok {
					return
				}
				d.postStatusReport(reportCtx, threadID, start)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			stopTick()
			<-finished
		})
	}
}

// statusPeriod reads the thread's configured report period.
func (d *Dispatcher) statusPeriod(ctx context.Context, threadID contracts.ThreadID) int {
	st, err := d.engine.State(ctx, threadID)
	if err != nil || st == nil {
		return 0
	}
	return st.StatusPeriodSeconds
}

// postStatusReport records one workflow status message. It is authored by
// AuthorStatus, never "user", so it does not open a turn or move the spend
// window; the message joins the running turn in the transcript.
func (d *Dispatcher) postStatusReport(ctx context.Context, threadID contracts.ThreadID, start time.Time) {
	st, err := d.engine.State(ctx, threadID)
	if err != nil || st == nil || !st.Exists || st.Deleted {
		return
	}
	text := statusReportText(st, d.clock().Sub(start))
	_ = d.engine.Dispatch(ctx, contracts.Command{
		ID:       d.nextID(),
		Type:     contracts.CmdMessageAppend,
		ThreadID: threadID,
		Message:  &contracts.MessageSent{MessageID: d.nextID(), Author: contracts.AuthorStatus, Text: text},
	})
}

// statusReportText renders a workflow status: what is done, what is still open,
// and what needs the human's attention. Tasks and agents are read in one pass
// each; the report is built in a single builder.
func statusReportText(st *domain.ThreadState, elapsed time.Duration) string {
	if elapsed < 0 {
		elapsed = 0
	}
	var (
		doneLines, todoLines, worthLines []string
		doneTasks                        int
		settled                          = map[contracts.AgentStatus]int{}
	)
	for _, t := range st.Tasks {
		label := strings.TrimSpace(t.Title)
		if label == "" {
			label = t.Name
		}
		if t.Status == contracts.TaskDone {
			doneTasks++
			doneLines = append(doneLines, "- task "+label)
			continue
		}
		todoLines = append(todoLines, fmt.Sprintf("- task %s (%s)", label, t.Status))
	}
	for _, id := range st.AgentOrder {
		a := st.Agents[id]
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = string(id)
		}
		switch a.Status {
		case contracts.AgentSucceeded:
			settled[a.Status]++
			doneLines = append(doneLines, "- agent "+name+" succeeded")
		case contracts.AgentFailed, contracts.AgentCancelled:
			settled[a.Status]++
			line := "- agent " + name + " " + string(a.Status)
			if reason := oneLine(a.Reason); reason != "" {
				line += ": " + reason
			}
			worthLines = append(worthLines, line)
		default:
			role := string(a.Role)
			if role == "" {
				role = "agent"
			}
			todoLines = append(todoLines, fmt.Sprintf("- agent %s (%s): %s", name, role, a.Status))
		}
	}
	for _, q := range st.Questions {
		if q.Status == domain.QuestionPending {
			worthLines = append(worthLines, "- question waiting: "+oneLine(q.Question))
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Workflow status · %s elapsed\n", elapsed.Truncate(time.Second))
	writeReportSection(&b, "Done so far", doneLines)
	writeReportSection(&b, "Still to do", todoLines)
	writeReportSection(&b, "Worth knowing", worthLines)
	if len(settled) > 0 {
		total := 0
		var parts []string
		for _, status := range []contracts.AgentStatus{contracts.AgentSucceeded, contracts.AgentFailed, contracts.AgentCancelled} {
			if n := settled[status]; n > 0 {
				total += n
				parts = append(parts, fmt.Sprintf("%d %s", n, status))
			}
		}
		fmt.Fprintf(&b, "Settled: %d (%s)\n", total, strings.Join(parts, ", "))
	}
	fmt.Fprintf(&b, "Tasks: %d/%d done", doneTasks, len(st.Tasks))
	return b.String()
}

// writeReportSection writes a titled list, skipping the section when empty.
func writeReportSection(b *strings.Builder, title string, lines []string) {
	if len(lines) == 0 {
		return
	}
	b.WriteString(title + ":\n")
	for _, line := range lines {
		b.WriteString(line + "\n")
	}
}

// oneLine collapses whitespace so a multi-line reason or question stays on one
// report line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// promptWithAttachments appends the composer's attached files and folders to
// a prompt. The transcript keeps the typed text; only the agent sees the
// context block. Paths resolve inside the thread's workdir.
func (d *Dispatcher) promptWithAttachments(ctx context.Context, id contracts.ThreadID, text string, attachments []string) (string, error) {
	if len(attachments) == 0 {
		return text, nil
	}
	wd := d.threadWorkdir(ctx, id)
	if wd == "" {
		return "", errors.New("thread has no working directory for attachments")
	}
	block, err := files.AttachmentBlock(wd, attachments)
	if err != nil {
		return "", err
	}
	return text + "\n\n" + block, nil
}

// beginTurn claims a thread's turn slot, returning a context that ends when the
// turn is stopped. The second call for the same thread fails; turns are serial
// per thread.
func (d *Dispatcher) beginTurn(ctx context.Context, threadID contracts.ThreadID) (context.Context, func(), error) {
	d.turnsMu.Lock()
	defer d.turnsMu.Unlock()
	if d.turns == nil {
		d.turns = map[contracts.ThreadID]turnRun{}
	}
	if _, running := d.turns[threadID]; running {
		return nil, nil, fmt.Errorf("a turn is already running on thread %s", threadID)
	}
	turnCtx, cancel := context.WithCancel(ctx)
	d.turns[threadID] = turnRun{ctx: turnCtx, cancel: cancel}
	return turnCtx, func() {
		cancel()
		// Nothing is left to hear an answer once the turn is over.
		d.closeOpenQuestions(threadID, "turn ended")
		d.turnsMu.Lock()
		defer d.turnsMu.Unlock()
		// The slot is released only here, never in stopTurn: a stopped turn
		// holds the slot until it actually exits, so a new turn cannot begin
		// while the old one is winding down.
		delete(d.turns, threadID)
	}, nil
}

// stopTurn cancels a running turn and reports whether one was found. The
// thread's turn slot stays taken until the turn finishes unwinding.
func (d *Dispatcher) stopTurn(threadID contracts.ThreadID) bool {
	d.turnsMu.Lock()
	run, running := d.turns[threadID]
	d.turnsMu.Unlock()
	if running {
		run.cancel()
	}
	return running
}

// CancelStaleAgents ends every agent a previous daemon run left pending or
// running. Their processes died with it, so nothing would ever finish them and
// the thread would show a turn working forever that Stop cannot reach. Call
// it once, before the daemon serves.
func (d *Dispatcher) CancelStaleAgents(ctx context.Context) error {
	threads, err := d.engine.Threads(ctx)
	if err != nil {
		return err
	}
	for _, threadID := range threads {
		st, err := d.engine.State(ctx, threadID)
		if err != nil {
			return err
		}
		for _, id := range st.AgentOrder {
			a := st.Agents[id]
			if a.Status != contracts.AgentRunning && a.Status != contracts.AgentPending {
				continue
			}
			if err := d.engine.Dispatch(ctx, contracts.Command{
				ID: d.nextID(), Type: contracts.CmdAgentStatusSet, ThreadID: threadID,
				Status: &contracts.AgentStatusChanged{AgentID: id, Status: contracts.AgentCancelled, Reason: orchestrator.RestartReason},
			}); err != nil {
				return fmt.Errorf("cancel stale agent %s: %w", id, err)
			}
			// A subagent that was running leaves a result saying so; one still
			// pending never started and has nothing to report, and a lead's
			// text is not kept as a result.
			if a.Status == contracts.AgentRunning && !a.IsOrchestrator() && d.runner != nil {
				d.runner.RecordInterrupted(ctx, threadID, a)
			}
		}
	}
	return nil
}

// turnRun is a thread's claimed turn slot: its context ends when the turn is
// stopped or finishes, and cancel ends it.
type turnRun struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// recordShell writes a finished command into the thread log, so the command and
// its output show in the chat. Author "shell" keeps it from counting as a turn.
func (d *Dispatcher) recordShell(ctx context.Context, threadID contracts.ThreadID, command string, res shellResult) error {
	return d.engine.Dispatch(ctx, contracts.Command{
		ID:       d.nextID(),
		Type:     contracts.CmdMessageAppend,
		ThreadID: threadID,
		Message:  &contracts.MessageSent{MessageID: d.nextID(), Author: "shell", Text: shellMessage(command, res)},
	})
}

// toolContext returns a context for a tool call's shell: it ends when the
// thread's running turn is stopped, or when the calling process goes away. With
// no turn running on the thread, only the caller's disconnect ends it.
func (d *Dispatcher) toolContext(reqCtx context.Context, threadID contracts.ThreadID) (context.Context, context.CancelFunc) {
	base := reqCtx
	d.turnsMu.Lock()
	if run, running := d.turns[threadID]; running {
		base = run.ctx
	}
	d.turnsMu.Unlock()
	ctx, cancel := context.WithCancel(base)
	stop := context.AfterFunc(reqCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// Handle executes one RPC method, recording it in the action log.
func (d *Dispatcher) Handle(ctx context.Context, req Request) (any, error) {
	start := time.Now()
	result, err := d.handle(ctx, req)
	d.auditLog("rpc", map[string]any{
		"method": req.Method,
		"ms":     time.Since(start).Milliseconds(),
		"error":  errText(err),
	})
	return result, err
}

func (d *Dispatcher) auditLog(kind string, fields map[string]any) {
	if d.audit != nil {
		d.audit(kind, fields)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// handler answers one RPC method.
type handler func(ctx context.Context, req Request) (any, error)

func (d *Dispatcher) handle(ctx context.Context, req Request) (any, error) {
	h, ok := d.handlers[req.Method]
	if !ok {
		return nil, fmt.Errorf("unknown method %q", req.Method)
	}
	return h(ctx, req)
}

// buildHandlers assembles the RPC registry once, when the dispatcher is
// constructed. Each domain file registers its own methods; addHandler rejects
// a duplicate, standing in for the uniqueness the single method switch got
// from the compiler.
func (d *Dispatcher) buildHandlers() map[string]handler {
	m := make(map[string]handler, 160)
	d.registerHarnessHandlers(m)
	d.registerThreadHandlers(m)
	d.registerTurnHandlers(m)
	d.registerThreadSettingHandlers(m)
	d.registerCheckpointHandlers(m)
	d.registerAgentHandlers(m)
	d.registerQuestionHandlers(m)
	d.registerScheduleHandlers(m)
	d.registerMasterHandlers(m)
	d.registerMasterHistoryHandlers(m)
	d.registerReviewHandlers(m)
	d.registerReviewWatchHandlers(m)
	d.registerPipelineHandlers(m)
	d.registerWorkflowHandlers(m)
	d.registerPullRequestHandlers(m)
	d.registerWorktreeHandlers(m)
	d.registerProjectHandlers(m)
	d.registerFileHandlers(m)
	d.registerDeliverableHandlers(m)
	d.registerSettingsHandlers(m)
	d.registerContextHandlers(m)
	d.registerKnowledgeHandlers(m)
	d.registerNotesHandlers(m)
	d.registerRemoteHandlers(m)
	d.registerRelayHandlers(m)
	d.registerAppHandlers(m)
	return m
}

func addHandler(m map[string]handler, method string, h handler) {
	if _, dup := m[method]; dup {
		panic(fmt.Sprintf("rpc handler for %q registered twice", method))
	}
	m[method] = h
}

// registerWorkflowHandlers routes the workflow.* methods to workflow_rpc.go,
// which owns their dispatch.
func (d *Dispatcher) registerWorkflowHandlers(m map[string]handler) {
	for _, method := range []string{
		"workflow.list", "workflow.get", "workflow.save", "workflow.delete", "workflow.duplicate",
		"workflow.run", "workflow.runs", "workflow.runGet", "workflow.decide", "workflow.stop",
	} {
		addHandler(m, method, d.rpcWorkflow)
	}
}

func (d *Dispatcher) rpcWorkflow(ctx context.Context, req Request) (any, error) {
	return d.workflowRPC(ctx, req.Method, req.Params)
}

// ProjectView is a project plus the number of threads that belong to it.
type ProjectView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Threads int    `json:"threads"`
}

// threadWorkdir resolves a thread's working directory: its worktree when it has
// one on disk, otherwise its project's path. Mirrors the orchestrator's
// workdirFor so diffs and file trees show the same checkout the agents use.
func (d *Dispatcher) threadWorkdir(ctx context.Context, id contracts.ThreadID) string {
	if d.settings == nil {
		return ""
	}
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return d.settings.Workdir()
	}
	return d.stateWorkdir(st)
}

// isGeneral reports whether a thread is a General thread. The guarded RPCs
// use it to skip scanning the home folder when a client sent no workdir.
func (d *Dispatcher) isGeneral(ctx context.Context, id contracts.ThreadID) bool {
	st, err := d.engine.State(ctx, id)
	return err == nil && st.General
}

// threadRoot is threadWorkdir for callers that must not guess: an unknown
// thread is an error, never the daemon default. engine.State returns an empty
// state rather than failing for an id it has never seen, so Exists is the test.
func (d *Dispatcher) threadRoot(ctx context.Context, id contracts.ThreadID) (string, error) {
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return "", err
	}
	if !st.Exists {
		return "", fmt.Errorf("thread %q does not exist", id)
	}
	return d.stateWorkdir(st), nil
}

// stateWorkdir picks the checkout for a thread's state: its worktree when it
// declares one, otherwise its project's path, otherwise the daemon default.
func (d *Dispatcher) stateWorkdir(st *domain.ThreadState) string {
	if d.settings == nil {
		return ""
	}
	base := d.settings.Workdir()
	if st.General {
		base = orchestrator.GeneralWorkdir(base)
	}
	if st.ProjectID != "" {
		if project, ok := d.settings.Project(st.ProjectID); ok && project.Path != "" {
			base = project.Path
		}
	}
	return worktree.Resolve(st.Worktree, base)
}

// threadBusy reports whether a thread has a turn in flight or an agent that
// has not finished. Both thread.delete and the lead's thread-delete refuse it.
func (d *Dispatcher) threadBusy(id contracts.ThreadID, st *domain.ThreadState) bool {
	if d.threadRunning(id) {
		return true
	}
	for _, a := range st.Agents {
		if !a.Status.Terminal() {
			return true
		}
	}
	return false
}

// deleteThread tombstones a thread, and with removeWorktree also removes the
// thread's own worktree before the tombstone. The running check and the dirty
// check (worktreeRemove refuses a dirty tree) both run before anything is
// removed, so those refusals keep the worktree. The decider is the last gate and
// runs after the removal, so a turn or agent that starts between the running
// check and the dispatch can still get the delete refused, leaving the thread
// with its worktree already gone. The window is one engine round-trip. Closing it
// would need worktree removal inside the decider, which the engine does not do.
// setArchived archives or restores a thread. Archiving a busy thread is refused
// with the same message delete uses, so the user sees what to do. The decider
// still enforces the rule for races that land after this check.
func (d *Dispatcher) setArchived(ctx context.Context, id contracts.ThreadID, archived bool) error {
	if archived {
		st, err := d.engine.State(ctx, id)
		if err != nil {
			return err
		}
		if st.Exists && d.threadBusy(id, st) {
			return fmt.Errorf("%w: thread %q is running; stop it first", domain.ErrInvalidCommand, id)
		}
	}
	return d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdArchiveSet, ThreadID: id, Archived: &archived,
	})
}

func (d *Dispatcher) deleteThread(ctx context.Context, id contracts.ThreadID, removeWorktree bool) error {
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return err
	}
	if !st.Exists {
		return fmt.Errorf("thread %q does not exist: %w", id, domain.ErrThreadNotFound)
	}
	if d.threadBusy(id, st) {
		return fmt.Errorf("%w: thread %q is running; stop it first", domain.ErrInvalidCommand, id)
	}
	if removeWorktree && st.Worktree != nil && !st.Worktree.Inherited {
		if _, err := d.worktreeRemove(ctx, st.ProjectID, st.Worktree.Path, false); err != nil {
			return err
		}
		// Checkpoint refs live in the repository, not the worktree, so they
		// outlive the directory. Only removing the worktree drops them.
		d.dropCheckpointRefs(ctx, st, id)
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadDelete, ThreadID: id,
	}); err != nil {
		return err
	}
	// The tombstone landed, so its claim on the threads it controlled cannot
	// be honest anymore: release them. The scan is engine-wide, like the
	// scheduler's index maintenance — the decider, which sees one thread at
	// a time, has no way to notice the controller is gone.
	d.releaseControlledThreads(ctx, id)
	// The tombstone is the point of no return: the thread's shared notes go
	// with it, so a later thread with the same id starts empty.
	if d.runner != nil {
		d.runner.DropNotebook(id)
	}
	return nil
}

func (d *Dispatcher) projectList(ctx context.Context) []ProjectView {
	counts := map[string]int{}
	if ids, err := d.engine.Threads(ctx); err == nil {
		for _, id := range ids {
			st, err := d.engine.State(ctx, id)
			if err != nil {
				continue
			}
			counts[st.ProjectID]++
		}
	}

	out := []ProjectView{}
	if d.settings != nil {
		for _, p := range d.settings.Projects() {
			out = append(out, ProjectView{ID: p.ID, Name: p.Name, Path: p.Path, Threads: counts[p.ID]})
		}
	}
	return out
}

func (d *Dispatcher) newProjectID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "proj_" + hex.EncodeToString(b[:])
}

// forkThread starts a new top-level thread from the source's transcript up to
// and including messageID. Message ids are the stable key: they are unique per
// thread and survive the copy. The source is only read. The fork has no
// worktree yet; its first turn cuts one from the project base like any new
// thread. Provider sessions are per turn, so the copied messages reach the
// agent through the transcript prompt section, not a resume id.
func (d *Dispatcher) forkThread(ctx context.Context, p forkThreadParams) (any, error) {
	if p.MessageID == "" {
		return nil, errors.New("messageId is required")
	}
	src, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if !src.Exists {
		return nil, fmt.Errorf("thread %q does not exist", p.ThreadID)
	}
	// A fork copies a transcript into a fresh work thread; master
	// conversations are chat history, not a branch source.
	if src.Owner.Normalized() == contracts.ThreadOwnerMaster {
		return nil, fmt.Errorf("thread %q is a master conversation", p.ThreadID)
	}
	end := -1
	for i, m := range src.Messages {
		if m.ID == p.MessageID {
			end = i
			break
		}
	}
	if end < 0 {
		return nil, fmt.Errorf("message %q is not in thread %q", p.MessageID, p.ThreadID)
	}
	transcript := make([]contracts.MessageSent, 0, end+1)
	for _, m := range src.Messages[:end+1] {
		transcript = append(transcript, contracts.MessageSent{MessageID: m.ID, Author: m.Author, Text: m.Text})
	}
	id := d.newThreadID()
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadFork, ThreadID: id,
		Title: src.Title + " (branch)", ProjectID: src.ProjectID, General: src.General, Transcript: transcript,
	}); err != nil {
		return nil, err
	}
	d.auditLog("thread.forked", map[string]any{
		"threadId": string(id), "from": string(p.ThreadID), "messages": len(transcript),
	})
	return map[string]any{"threadId": id}, nil
}

func (d *Dispatcher) newThreadID() contracts.ThreadID {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return contracts.ThreadID("th_" + hex.EncodeToString(b[:]))
}

func (d *Dispatcher) nextID() string { return fmt.Sprintf("rpc-%d", d.seq.Add(1)) }

// inherited returns the runner's inherited-context store, if wired.
func (d *Dispatcher) inherited() *contextstore.InheritedContext {
	if d.runner == nil {
		return nil
	}
	return d.runner.Inherited()
}

// notebookEntryParams addresses one entry of a thread's shared notebook.
type notebookEntryParams struct {
	ThreadID contracts.ThreadID `json:"threadId"`
	Key      string             `json:"key"`
	Index    int                `json:"index"`
	Value    string             `json:"value"`
	// Author and Card are set by thread.context.entry.insert, which restores a
	// deleted entry: its original author, and whether its key was a shared card.
	Author string `json:"author,omitempty"`
	Card   bool   `json:"card,omitempty"`
}

// notebook returns a thread's shared notebook: the context the orchestrator,
// the context agent, and subagents read on every dispatch.
func (d *Dispatcher) notebook(id contracts.ThreadID) (*contextstore.Notebook, error) {
	if d.runner == nil {
		return nil, errors.New("thread context is unavailable")
	}
	return d.runner.Notebook(id), nil
}

// notebookView lists a notebook's keys in first-write order, with each entry's
// position so an edit or delete can address it.
// notebookView lists the notebook's keys. A key in shared is a card: the thread
// shares it as context, so deleting its entries also changes the card.
func notebookView(nb *contextstore.Notebook, shared map[string]string) []notebookKeyView {
	keys := nb.Keys()
	out := make([]notebookKeyView, 0, len(keys))
	for _, k := range keys {
		entries := nb.Get(k)
		if len(entries) == 0 {
			continue
		}
		_, card := shared[k]
		view := notebookKeyView{Key: k, Card: card, Entries: make([]notebookEntryView, len(entries))}
		for i, e := range entries {
			view.Entries[i] = notebookEntryView{Index: i, Author: e.Author, At: e.At, Value: e.Value}
		}
		out = append(out, view)
	}
	return out
}

type notebookKeyView struct {
	Key     string              `json:"key"`
	Card    bool                `json:"card"`
	Entries []notebookEntryView `json:"entries"`
}

type notebookEntryView struct {
	Index  int       `json:"index"`
	Author string    `json:"author"`
	At     time.Time `json:"at"`
	Value  string    `json:"value"`
}

func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}

// RoleConfigView is a role's effective runtime for the settings screen.
type RoleConfigView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Variant string `json:"variant"`
	Builtin bool   `json:"builtin"`
	// Enabled is the effective usability: required roles are always enabled.
	Enabled      bool `json:"enabled"`
	Required     bool `json:"required"`
	Experimental bool `json:"experimental"`
}

// LeadRuntimeView is the master orchestrator's configured runtime override.
// Empty fields inherit the Orchestrator role's defaults, and a thread's
// per-lead override still wins over it.
type LeadRuntimeView struct {
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Variant string `json:"variant"`
}

// SettingsView is the settings screen's payload.
type SettingsView struct {
	Workdir  string `json:"workdir"`
	AutoMode bool   `json:"autoMode"`
	// ApprovedModels is the union across harnesses, kept for clients that
	// predate ApprovedByHarness.
	ApprovedModels []string `json:"approvedModels"`
	// ApprovedByHarness lists each harness's own allowlist; every valid
	// harness is present, with [] when it has none.
	ApprovedByHarness map[string][]string `json:"approvedByHarness"`
	Roles             []RoleConfigView    `json:"roles"`
	Lead              LeadRuntimeView     `json:"lead"`
	ConfigPath        string              `json:"configPath"`
	StaleAfterMinutes int                 `json:"staleAfterMinutes"`
	ExperimentalRoles bool                `json:"experimentalRoles"`
	// FluidUI lets agents answer with HTML the desktop renders in the thread.
	FluidUI bool `json:"fluidUI"`
	// Workflows shows the experimental workflow builder and lets it save and run.
	Workflows bool `json:"workflows"`
	// ReviewRules are the user's standing rules for every review-mode pass.
	ReviewRules string `json:"reviewRules"`
	// Autopilot is the experimental decision-model setup.
	Autopilot contracts.AutopilotConfig `json:"autopilot"`
}

type settingsPatch struct {
	Workdir  *string `json:"workdir"`
	AutoMode *bool   `json:"autoMode"`
	// ApprovedModels is the legacy flat form: it replaces every harness's
	// allowlist. ApprovedByHarness replaces only the harnesses it names, and
	// is applied after ApprovedModels when both are sent.
	ApprovedModels    *[]string            `json:"approvedModels"`
	ApprovedByHarness *map[string][]string `json:"approvedByHarness"`
	StaleAfterMinutes *int                 `json:"staleAfterMinutes"`
	Role              *struct {
		ID      string `json:"id"`
		Harness string `json:"harness"`
		Model   string `json:"model"`
		Variant string `json:"variant"`
	} `json:"role"`
	// Lead pins the master orchestrator's runtime; it is stored as the
	// Orchestrator role's runtime, so unset fields keep inheriting it.
	Lead    *LeadRuntimeView `json:"lead"`
	Harness *struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	} `json:"harness"`
	RoleEnabled *struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	} `json:"roleEnabled"`
	ExperimentalRoles *bool   `json:"experimentalRoles"`
	FluidUI           *bool   `json:"fluidUI"`
	Workflows         *bool   `json:"workflows"`
	ReviewRules       *string `json:"reviewRules"`
	// Autopilot replaces the whole setup.
	Autopilot *contracts.AutopilotConfig `json:"autopilot"`
}

// SetSettingsNotifier installs the broadcast that pushes settings changes to
// every client. Call it after the server exists.
func (d *Dispatcher) SetSettingsNotifier(f func(SettingsView)) { d.settingsNotifier = f }

func (d *Dispatcher) settingsView() SettingsView {
	var view SettingsView
	if d.settings != nil {
		view.Workdir = d.settings.Workdir()
		view.AutoMode = d.settings.AutoMode()
		view.ConfigPath = d.settings.Path()
		view.StaleAfterMinutes = d.settings.StaleAfterMinutes()
		view.ExperimentalRoles = d.settings.ExperimentalRoles()
		view.FluidUI = d.settings.FluidUI()
		view.Workflows = d.settings.Workflows()
		view.ReviewRules = d.settings.ReviewRules()
		view.Autopilot = d.settings.Autopilot()
		for m := range d.settings.ApprovedModels() {
			view.ApprovedModels = append(view.ApprovedModels, m)
		}
		sort.Strings(view.ApprovedModels)
		view.ApprovedByHarness = map[string][]string{}
		for _, h := range contracts.AllHarnesses() {
			list := []string{}
			for m := range d.settings.ApprovedModelsFor(h) {
				list = append(list, m)
			}
			sort.Strings(list)
			view.ApprovedByHarness[string(h)] = list
		}
		if cfg, ok := d.settings.RoleConfig(contracts.RoleOrchestrator); ok {
			view.Lead.Model = cfg.Model
			view.Lead.Variant = cfg.Variant
			if cfg.Harness.Valid() {
				view.Lead.Harness = string(cfg.Harness)
			}
		}
	}
	for _, role := range d.roles.List() {
		harness, model, variant := role.DefaultHarness, role.DefaultModel, role.DefaultVariant
		if d.settings != nil {
			if cfg, ok := d.settings.RoleConfig(role.ID); ok {
				if cfg.Harness.Valid() {
					harness = cfg.Harness
				}
				if cfg.Model != "" {
					model = cfg.Model
				}
				if cfg.Variant != "" {
					variant = cfg.Variant
				}
			}
		}
		enabled := true
		if d.settings != nil {
			enabled = role.Required || d.settings.RoleEnabled(role.ID)
		}
		view.Roles = append(view.Roles, RoleConfigView{
			ID:           string(role.ID),
			Name:         role.Name,
			Harness:      string(harness),
			Model:        model,
			Variant:      variant,
			Builtin:      role.Builtin,
			Enabled:      enabled,
			Required:     role.Required,
			Experimental: role.Experimental,
		})
	}
	return view
}

// resolveDirPath normalizes a project directory for comparison: absolute, and
// symlink-free when the path exists. A stored project path that no longer
// exists still resolves to its absolute form, so lookup stays stable.
func resolveDirPath(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return filepath.Clean(dir)
}

// graphEventTypes are the only events the agent graph's replay folds. Everything
// else (chat text, shared context, reviews, output) stays out of the payload.
var graphEventTypes = map[contracts.EventType]bool{
	contracts.EvtTaskDispatched:     true,
	contracts.EvtAgentStatusChanged: true,
	contracts.EvtUsageRecorded:      true,
	contracts.EvtMailboxPosted:      true,
	contracts.EvtMessageSent:        true,
	contracts.EvtSteeringInjected:   true,
}

// graphBodyMax bounds the mailbox body echoed into replay frames. Full bodies
// are already in thread.get's mailbox; replay only needs the edges.
const graphBodyMax = 280

// graphEvent is the slim wire shape of one graph-relevant event. Message-sent
// carries only its author: it marks turn boundaries and its text is not needed.
type graphEvent struct {
	Seq     int64               `json:"seq"`
	Type    contracts.EventType `json:"type"`
	At      time.Time           `json:"at"`
	Payload any                 `json:"payload"`
}

func graphEvents(events []contracts.Event) []graphEvent {
	out := make([]graphEvent, 0, len(events))
	for _, ev := range events {
		if !graphEventTypes[ev.Type()] {
			continue
		}
		var payload any = ev.Payload
		switch p := ev.Payload.(type) {
		case contracts.MailboxPosted:
			p.Body = clipRunes(p.Body, graphBodyMax)
			payload = p
		case contracts.MessageSent:
			payload = struct {
				Author string `json:"author"`
			}{p.Author}
		}
		out = append(out, graphEvent{Seq: ev.Seq, Type: ev.Type(), At: ev.At, Payload: payload})
	}
	return out
}

func clipRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
