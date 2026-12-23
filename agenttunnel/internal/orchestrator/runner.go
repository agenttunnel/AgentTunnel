package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/agenttunnel/agenttunnel-go/internal/knowledge"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/actionlog"
	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/autopilot"
	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/gitguard"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/models"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
	"github.com/agenttunnel/agenttunnel-go/internal/steering"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
	"github.com/agenttunnel/agenttunnel-go/internal/usage"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// Config controls how a runner schedules and executes work.
type Config struct {
	MaxPasses      int
	MaxConcurrency int
}

// LaunchThreadTurnFunc launches a turn on a thread from inside another
// thread's turn — the relaunch path. It claims the target's turn slot
// synchronously, so a busy target is refused before anything is recorded;
// runs record while the claim is held, so the control claim and the turn's
// opener land in the caller's own drain and the agent that asked learns the
// outcome in the same pass; then runs the turn in the background on the
// claimed context and hands the ended turn, whatever its outcome, to finish.
// The transport layer installs the real one — turn slots, first-worktree
// cuts, and per-turn status reports live in the dispatcher. A Runner with
// none (an orchestrator-level harness) records directly and runs the turn
// itself, detached from the caller's turn context.
type LaunchThreadTurnFunc func(ctx context.Context, target contracts.ThreadID, text string, record func() error, finish func(turnCtx context.Context)) error

// Deps are the collaborators a runner needs.
type Deps struct {
	Engine    *domain.Engine
	Registry  *providers.Registry
	Roles     *contracts.RoleRegistry
	Logs      *logstore.Store
	Ledger    *usage.Ledger
	Mailbox   *contextstore.Mailbox
	Inherited *contextstore.InheritedContext
	Settings  *settings.Store
	Models    *models.Service
	Tools     *toolbox.Box
	Steering  *steering.Box
	Audit     actionlog.Func
	ToolPath  string
	Token     string
	Endpoint  func() string
	Clock     domain.Clock
	Cfg       Config
	// Notebooks persists each thread's shared notebook. Nil keeps notebooks
	// in memory only.
	Notebooks *contextstore.NotebookStore
	// ImagePath is where a thread's attached image is stored, for writing the
	// thread out as a harness session. Nil leaves images out of it.
	ImagePath func(contracts.ThreadID, string) string
	// LaunchThreadTurn runs turns the Runner starts on other threads. Nil
	// falls back to the Runner's own orchestrator.
	LaunchThreadTurn LaunchThreadTurnFunc
	// Limits reports subscription quota, which Autopilot weighs. Nil means no
	// quota is known.
	Limits *providers.LimitsProvider
	// Catalog prices usage a harness reported at $0 (codex never reports a
	// cost) against the shared model catalog. Nil leaves costs as reported.
	Catalog *providers.ModelCatalogProvider
	// Workflows lists the saved workflows Autopilot may hand a request to. Nil
	// offers none.
	Workflows func() []autopilot.Workflow
	// Knowledge is the environment's knowledge graph, where each turn's
	// output is filed as a card. Nil files nothing.
	Knowledge *knowledge.Graph
	// Artifacts is the ledger of stage artifacts. Nil leaves the project
	// artifacts section of a thread's first prompt empty.
	Artifacts *artifact.Store
}

// Runner executes dispatched tasks with dependency-aware, bounded concurrency,
// and records status, usage, logs, and findings as it goes.
type Runner struct {
	imagePath func(contracts.ThreadID, string) string

	engine    *domain.Engine
	registry  *providers.Registry
	roles     *contracts.RoleRegistry
	logs      *logstore.Store
	ledger    *usage.Ledger
	mailbox   *contextstore.Mailbox
	inherited *contextstore.InheritedContext
	settings  *settings.Store
	knowledge *knowledge.Graph
	models    *models.Service
	catalog   *providers.ModelCatalogProvider
	tools     *toolbox.Box
	steering  *steering.Box
	audit     actionlog.Func
	toolPath  string
	token     string
	endpoint  func() string
	clock     domain.Clock
	cfg       Config
	seq       atomic.Int64

	// cancels tracks the live cancel func of every running agent so a single
	// agent can be stopped from the UI without touching its siblings.
	cancelMu sync.Mutex
	cancels  map[contracts.AgentID]*trackedCancel

	spawns *spawnStore

	// turnRequests holds each running turn's request, so its subagents see what
	// this turn was asked even after the user steers or another message lands.
	turnMu       sync.Mutex
	turnRequests map[contracts.ThreadID]string
	// turnImages holds the images that request, and the steering since, came with.
	turnImages map[contracts.ThreadID][]providers.ImageInput

	// steers holds the team lead's steers to subagents, read when each
	// subagent's next run prompt is built.
	steers *steerQueue

	// notebooks holds each thread's shared notebook. A thread's context is its
	// own: a subthread running beside its parent must not read or write the
	// parent's notes.
	notebookMu    sync.Mutex
	notebooks     map[contracts.ThreadID]*notebookSlot
	notebookStore *contextstore.NotebookStore

	// babysitMu guards pairs, the babysitter pairings of the batch currently
	// running per thread, keyed by thread then by the babysittered agent's
	// roster name. A pairing is coordination, not scheduling: it never
	// becomes a dependency, so the pair runs concurrently and neither waits
	// on the other.
	babysitMu sync.Mutex
	pairs     map[contracts.ThreadID]map[string]contracts.DispatchTask

	// btwSessions holds each thread's /btw side-conversation memory. The
	// runner is shared daemon-wide, so a session is keyed by thread ID, never
	// by agent: agent ids are thread-agnostic and would collide across
	// threads.
	btwMu       sync.Mutex
	btwSessions map[contracts.ThreadID]*btwSession

	// wfAskSessions holds each workflow run's remembered questions, keyed by
	// run id. The lock is never held across a model call.
	wfAskMu       sync.Mutex
	wfAskSessions map[string][]btwExchange

	// curator single-flights the auto context manager per thread.
	curator contextCurator

	// titleTails chains each thread's off-turn title reviews, so they run in
	// turn order and an older turn's review cannot overwrite a newer title.
	// titleCtx is cancelled and titleWG joined by Close so no title session
	// outlives the runner.
	titleMu     sync.Mutex
	titleTails  map[contracts.ThreadID]chan struct{}
	titleClosed bool
	titleCtx    context.Context
	titleCancel context.CancelFunc
	titleWG     sync.WaitGroup

	// launchTurn runs turns this Runner starts on other threads (see
	// LaunchThreadTurnFunc); nil uses background below.
	launchTurn LaunchThreadTurnFunc

	// background is the orchestrator that runs turns the Runner itself
	// starts — a relaunch with no transport launcher. One instance, kept for
	// the Runner's lifetime, keeps its dispatch sequence growing like any
	// other orchestrator.
	background *Orchestrator

	limits    *providers.LimitsProvider
	workflows func() []autopilot.Workflow
	artifacts *artifact.Store

	// pilot is Autopilot's memory between decisions.
	pilot autopilotState
}

// NewRunner wires a runner from its dependencies.
func NewRunner(d Deps) *Runner {
	if d.Clock == nil {
		d.Clock = time.Now
	}
	r := &Runner{
		limits:        d.Limits,
		catalog:       d.Catalog,
		workflows:     d.Workflows,
		artifacts:     d.Artifacts,
		engine:        d.Engine,
		registry:      d.Registry,
		roles:         d.Roles,
		logs:          d.Logs,
		ledger:        d.Ledger,
		mailbox:       d.Mailbox,
		inherited:     d.Inherited,
		settings:      d.Settings,
		knowledge:     d.Knowledge,
		models:        d.Models,
		tools:         d.Tools,
		steering:      d.Steering,
		audit:         d.Audit,
		toolPath:      d.ToolPath,
		token:         d.Token,
		endpoint:      d.Endpoint,
		clock:         d.Clock,
		cfg:           d.Cfg,
		imagePath:     d.ImagePath,
		spawns:        newSpawnStore(),
		steers:        newSteerQueue(),
		notebooks:     map[contracts.ThreadID]*notebookSlot{},
		notebookStore: d.Notebooks,
		pairs:         map[contracts.ThreadID]map[string]contracts.DispatchTask{},
		btwSessions:   map[contracts.ThreadID]*btwSession{},
		wfAskSessions: map[string][]btwExchange{},
		launchTurn:    d.LaunchThreadTurn,
	}
	r.titleCtx, r.titleCancel = context.WithCancel(context.Background())
	r.background = New(r)
	return r
}

// Ledger exposes the environment usage ledger.
func (r *Runner) Ledger() *usage.Ledger { return r.ledger }

// Inherited exposes the environment's inherited context store.
func (r *Runner) Inherited() *contextstore.InheritedContext { return r.inherited }

// Notebook exposes a thread's shared notebook.
func (r *Runner) Notebook(threadID contracts.ThreadID) *contextstore.Notebook {
	return r.notebookFor(threadID)
}

// notebookSlot is one thread's notebook. Its mutex serialises that thread's
// open and drop; notebookMu only guards the map, so disk IO never blocks
// another thread.
type notebookSlot struct {
	mu      sync.Mutex
	nb      *contextstore.Notebook
	dropped bool
}

// notebookFor returns the thread's notebook, loading it on first use. Concurrent
// first callers for one thread share one slot and therefore one object.
func (r *Runner) notebookFor(threadID contracts.ThreadID) *contextstore.Notebook {
	for {
		slot := r.slotFor(threadID)
		slot.mu.Lock()
		if slot.dropped {
			// Dropped after the lookup. DropNotebook has already removed the slot
			// from the map, so the next lookup creates a fresh one.
			slot.mu.Unlock()
			continue
		}
		if slot.nb == nil {
			slot.nb = r.openNotebook(threadID)
		}
		nb := slot.nb
		slot.mu.Unlock()
		return nb
	}
}

// slotFor returns the thread's slot, inserting an empty one if needed. It holds
// notebookMu only for the map access.
func (r *Runner) slotFor(threadID contracts.ThreadID) *notebookSlot {
	r.notebookMu.Lock()
	defer r.notebookMu.Unlock()
	slot, ok := r.notebooks[threadID]
	if !ok {
		slot = &notebookSlot{}
		r.notebooks[threadID] = slot
	}
	return slot
}

// openNotebook loads a thread's persisted notebook, or makes a memory-only one
// when the Runner has no store. The first write failure of each loaded notebook
// is also posted to the thread's transcript, so the user sees it. The turn
// keeps running either way.
func (r *Runner) openNotebook(threadID contracts.ThreadID) *contextstore.Notebook {
	if r.notebookStore == nil {
		return contextstore.NewNotebook()
	}
	var notice sync.Once
	return r.notebookStore.Open(string(threadID), func(err error) {
		r.auditLog("notebook.error", map[string]any{"thread": string(threadID), "error": err.Error()})
		notice.Do(func() { r.postNotebookNotice(threadID, err) })
	})
}

// postNotebookNotice records a transcript status line for a notes failure. It is
// authored by AuthorStatus, never "user", so it does not open a turn. It is best
// effort: a failed dispatch is ignored.
func (r *Runner) postNotebookNotice(threadID contracts.ThreadID, err error) {
	_ = r.engine.Dispatch(context.Background(), contracts.Command{
		ID:       r.nextID(),
		Type:     contracts.CmdMessageAppend,
		ThreadID: threadID,
		Message: &contracts.MessageSent{
			MessageID: r.nextID(),
			Author:    contracts.AuthorStatus,
			Text:      "Shared notes for this thread could not be saved to disk, so they will not survive a restart: " + err.Error(),
		},
	})
}

// DropNotebook forgets a deleted thread's notebook, both the cached object and
// its file. A later thread with the same id starts with an empty notebook.
//
// The file is removed before the slot leaves the map, so a lookup that races
// this drop cannot reload the old notes. No other thread waits on the disk IO.
func (r *Runner) DropNotebook(threadID contracts.ThreadID) {
	slot := r.slotFor(threadID)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	slot.dropped = true
	if slot.nb != nil {
		slot.nb.Discard()
	}
	if r.notebookStore != nil {
		if err := r.notebookStore.Remove(string(threadID)); err != nil {
			r.auditLog("notebook.error", map[string]any{"thread": string(threadID), "error": err.Error()})
		}
	}
	r.notebookMu.Lock()
	if r.notebooks[threadID] == slot {
		delete(r.notebooks, threadID)
	}
	r.notebookMu.Unlock()
}

// Mailbox exposes the runtime peer mailbox.
func (r *Runner) Mailbox() *contextstore.Mailbox { return r.mailbox }

// Logs exposes the per-agent log store.
func (r *Runner) Logs() *logstore.Store { return r.logs }

// ensureBabysitterMailbox turns the thread's peer mailbox on before a paired
// babysitter runs, so its tips and the executor's questions can flow. The
// durable CmdPeerMailboxSet is recorded only when the thread has it off, so a
// restart does not replay a redundant enable and a thread that opted out
// explicitly is the only one whose flag flips.
func (r *Runner) ensureBabysitterMailbox(ctx context.Context, threadID contracts.ThreadID, tasks []contracts.DispatchTask) {
	for _, t := range tasks {
		if t.Role != contracts.RoleBabysitter || strings.TrimSpace(t.Babysit) == "" {
			continue
		}
		if r.peerMailboxFor(ctx, threadID) {
			return
		}
		on := true
		if err := r.engine.Dispatch(context.WithoutCancel(ctx), contracts.Command{
			ID: r.nextID(), Type: contracts.CmdPeerMailboxSet, ThreadID: threadID, PeerMailbox: &on,
		}); err != nil {
			r.auditLog("babysitter.mailbox-enable-failed", map[string]any{
				"threadId": string(threadID), "babysitter": t.Name, "babysit": t.Babysit, "error": err.Error(),
			})
			continue
		}
		r.auditLog("babysitter.mailbox-enabled", map[string]any{
			"threadId": string(threadID), "babysitter": t.Name, "babysit": t.Babysit,
		})
		return
	}
}

// registerPairs merges a batch's babysitter pairings into the thread's live
// roster for the prompts of the runs it starts, and returns the cleanup that
// forgets this batch's entries when the batch ends. Merging (rather than
// replacing the roster) keeps two overlapping batches on one thread from
// stealing each other's pairings: each cleanup removes only its own keys, so
// completion order between batches does not matter. A key both batches claim
// (the same babysit ref) belongs to the later registration until its cleanup
// removes it; the earlier batch's pairing for that ref is gone with it, which
// only matters if one thread runs two babysitters over one executor at once.
// The batch's tasks are the roster a pairing resolves against, so both sides
// of a pair read the same batch.
func (r *Runner) registerPairs(threadID contracts.ThreadID, tasks []contracts.DispatchTask) func() {
	roster := make(map[string]contracts.DispatchTask, len(tasks))
	for _, t := range tasks {
		if t.Role == contracts.RoleBabysitter && strings.TrimSpace(t.Babysit) != "" {
			roster[t.Babysit] = t
		}
	}
	if len(roster) == 0 {
		return func() {}
	}
	r.babysitMu.Lock()
	if r.pairs == nil {
		r.pairs = map[contracts.ThreadID]map[string]contracts.DispatchTask{}
	}
	live, ok := r.pairs[threadID]
	if !ok {
		live = map[string]contracts.DispatchTask{}
		r.pairs[threadID] = live
	}
	for key, t := range roster {
		live[key] = t
	}
	r.babysitMu.Unlock()
	keys := make([]string, 0, len(roster))
	for key := range roster {
		keys = append(keys, key)
	}
	return func() {
		r.babysitMu.Lock()
		defer r.babysitMu.Unlock()
		current, ok := r.pairs[threadID]
		if !ok {
			return
		}
		for _, key := range keys {
			delete(current, key)
		}
		if len(current) == 0 {
			delete(r.pairs, threadID)
		}
	}
}

// babysitterRoster snapshots the pairings of the batch running on a thread.
func (r *Runner) babysitterRoster(threadID contracts.ThreadID) map[string]contracts.DispatchTask {
	r.babysitMu.Lock()
	defer r.babysitMu.Unlock()
	out := make(map[string]contracts.DispatchTask, len(r.pairs[threadID]))
	for name, t := range r.pairs[threadID] {
		out[name] = t
	}
	return out
}

// promptBabysitterRoster is the appendix roster for one run: the live batch
// roster merged with the pairings recorded on the thread's projected agent
// rows, batch-wins-over-projected, both halves keyed by the paired
// executor's canonical ref (the babysitter's Babysit); projected rows only
// fill keys the batch does not already claim. That is what lets an executor
// re-run or a revived agent in a later pass — with its pair absent from the
// batch — still get its appendix. Because the shared key is the executor,
// not the babysitter, two babysitters on one executor do collide here:
// dispatch refuses that within a batch, but a second pairing made in a
// later pass collapses onto whichever projected row AgentOrder visits
// first, while the projector's executor row records the newest babysitter
// — so this roster and projected state can disagree on which babysitter a
// pair names.
func (r *Runner) promptBabysitterRoster(ctx context.Context, threadID contracts.ThreadID) map[string]contracts.DispatchTask {
	out := r.babysitterRoster(threadID)
	if r.engine == nil {
		return out
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st == nil || !st.Exists {
		return out
	}
	for _, id := range st.AgentOrder {
		a := st.Agents[id]
		if a.Role != contracts.RoleBabysitter || strings.TrimSpace(a.Babysit) == "" {
			continue
		}
		ref := strings.TrimSpace(a.Babysit)
		// The batch roster key for this babysitter is its ref; only fill keys
		// the batch does not already claim, so the live run wins.
		if _, claimed := out[ref]; claimed {
			continue
		}
		out[ref] = contracts.DispatchTask{AgentID: a.ID, Name: a.Name, Role: a.Role, Babysit: a.Babysit}
	}
	return out
}

// Dispatch registers each task as an agent in the engine (creating the agent
// records) before execution.
func (r *Runner) Dispatch(ctx context.Context, threadID contracts.ThreadID, tasks []contracts.DispatchTask) error {
	r.ensureBabysitterMailbox(ctx, threadID, tasks)
	for _, t := range tasks {
		task := t
		if task.Harness == "" {
			task.Harness = r.dispatchHarness(ctx, threadID, task.Role)
		}
		if err := r.engine.Dispatch(ctx, contracts.Command{
			ID:       r.nextID(),
			Type:     contracts.CmdTaskDispatch,
			ThreadID: threadID,
			Dispatch: &task,
		}); err != nil {
			return err
		}
	}
	return nil
}

// dispatchHarness is the harness a task with none requested will run on, so the
// agent record names it instead of reading as unknown in harness stats. It is the
// same role runtime run uses, so the recorded harness matches what executes.
func (r *Runner) dispatchHarness(ctx context.Context, threadID contracts.ThreadID, role contracts.RoleID) contracts.Harness {
	if r.roles == nil {
		return ""
	}
	if role == "" {
		role = contracts.RoleExecutor
	}
	rl, ok := r.roles.Get(role)
	if !ok {
		return ""
	}
	h, _, _ := r.roleRuntimeFor(ctx, threadID, rl)
	return h
}

// Run executes dispatched tasks and reports error only. Collect results with
// RunCollect when the caller needs what each agent produced.
func (r *Runner) Run(ctx context.Context, threadID contracts.ThreadID, tasks []contracts.DispatchTask) error {
	_, err := r.RunCollect(ctx, threadID, tasks)
	return err
}

// taskDone is one finished task, handed from its goroutine to the scheduler.
type taskDone struct {
	task     contracts.DispatchTask
	findings string
	err      error
}

// RunCollect executes the tasks with dependency-aware, bounded concurrency and
// returns each task's final text, keyed by task name. A task starts the moment
// its dependencies have succeeded, not when its whole wave has finished. A task
// whose dependency failed or was cancelled is cancelled at once, saying which;
// tasks left blocked (a dependency cycle) are cancelled too. Tasks whose agent
// produced no text are absent from the map.
func (r *Runner) RunCollect(ctx context.Context, threadID contracts.ThreadID, tasks []contracts.DispatchTask) (map[string]string, error) {
	results := map[string]string{}
	if len(tasks) == 0 {
		return results, nil
	}
	defer r.registerPairs(threadID, tasks)()
	status := r.threadStatuses(ctx, threadID, tasks)
	for _, t := range tasks {
		status[t.Name] = contracts.AgentPending
	}
	tasks = resolveDependencies(tasks, status)

	cancelPending := func(reason func(contracts.DispatchTask) string) {
		for _, t := range tasks {
			if status[t.Name] == contracts.AgentPending {
				status[t.Name] = contracts.AgentCancelled
				r.setStatus(ctx, threadID, t.AgentID, contracts.AgentCancelled, reason(t))
			}
		}
	}
	finish := func(d taskDone) {
		t := d.task
		switch {
		case errors.Is(d.err, context.Canceled):
			status[t.Name] = contracts.AgentCancelled
			r.setStatus(ctx, threadID, t.AgentID, contracts.AgentCancelled, "stopped")
		case d.err != nil:
			status[t.Name] = contracts.AgentFailed
			r.setStatus(ctx, threadID, t.AgentID, contracts.AgentFailed, d.err.Error())
		default:
			// A clean exit is not a finished task: the agent's own report decides.
			if reason := unfinishedReport(t.Role, d.findings); reason != "" {
				status[t.Name] = contracts.AgentFailed
				r.setStatus(ctx, threadID, t.AgentID, contracts.AgentFailed, reason)
			} else {
				status[t.Name] = contracts.AgentSucceeded
				r.setStatus(ctx, threadID, t.AgentID, contracts.AgentSucceeded, "")
			}
			if d.findings != "" {
				results[t.Name] = d.findings
			}
		}
		if d.err == nil && t.Role != contracts.RoleContextManager {
			r.requestCuration(ctx, threadID)
		}
	}

	done := make(chan taskDone)
	sem := make(chan struct{}, r.concurrency())
	inflight := 0
	for {
		// A stopped turn must not start new work; mark the rest cancelled and
		// let what is running end.
		if ctx.Err() != nil {
			cancelPending(func(contracts.DispatchTask) string { return "turn stopped" })
			for ; inflight > 0; inflight-- {
				finish(<-done)
			}
			return results, ctx.Err()
		}
		// Settle every pending task that can no longer run, then start the ones
		// that can. Cancelling one task can strand its own dependents, so this
		// repeats until nothing changes.
		var ready []contracts.DispatchTask
		for changed := true; changed; {
			changed, ready = false, ready[:0]
			for _, t := range tasks {
				if status[t.Name] != contracts.AgentPending {
					continue
				}
				if d, ok := unknownDependency(t.DependsOn, status); ok {
					status[t.Name] = contracts.AgentCancelled
					r.setStatus(ctx, threadID, t.AgentID, contracts.AgentCancelled, "unknown dependency "+d)
					changed = true
					continue
				}
				if d, s, ok := brokenDependency(t.DependsOn, status); ok {
					status[t.Name] = contracts.AgentCancelled
					r.setStatus(ctx, threadID, t.AgentID, contracts.AgentCancelled, fmt.Sprintf("dependency %s %s", d, s))
					changed = true
					continue
				}
				if depsSucceeded(t.DependsOn, status) {
					ready = append(ready, t)
				}
			}
		}
		for _, t := range ready {
			status[t.Name] = contracts.AgentRunning
			inflight++
			go func(t contracts.DispatchTask) {
				sem <- struct{}{}
				defer func() { <-sem }()
				findings, err := r.runTask(ctx, threadID, t, false)
				done <- taskDone{task: t, findings: findings, err: err}
			}(t)
		}
		if inflight == 0 {
			// Nothing running and nothing startable: what is left waits on a
			// dependency that will never succeed.
			cancelPending(func(t contracts.DispatchTask) string {
				return "blocked: " + blockedBy(t.DependsOn, status)
			})
			return results, nil
		}
		finish(<-done)
		inflight--
	}
}

// trackedCancel is heap-allocated per registration so identity survives the
// func-comparison restriction: an old unregister must never drop a newer one.
type trackedCancel struct{ cancel context.CancelFunc }

// trackCancel remembers an agent's cancel func so StopAgent can target it.
func (r *Runner) trackCancel(id contracts.AgentID, cancel context.CancelFunc) *trackedCancel {
	tc := &trackedCancel{cancel: cancel}
	r.cancelMu.Lock()
	defer r.cancelMu.Unlock()
	if r.cancels == nil {
		r.cancels = map[contracts.AgentID]*trackedCancel{}
	}
	r.cancels[id] = tc
	return tc
}

// untrackCancel forgets a registration if it is still the live one.
func (r *Runner) untrackCancel(id contracts.AgentID, tc *trackedCancel) {
	r.cancelMu.Lock()
	defer r.cancelMu.Unlock()
	if r.cancels[id] == tc {
		delete(r.cancels, id)
	}
}

// StopAgent cancels one running agent and reports whether it was found. The
// agent records a cancelled status; the rest of the turn continues.
func (r *Runner) StopAgent(id contracts.AgentID) bool {
	r.cancelMu.Lock()
	tc, ok := r.cancels[id]
	r.cancelMu.Unlock()
	if ok && tc != nil {
		tc.cancel()
	}
	return ok
}

// runOutcome is what one agent run left behind. produced reports whether the
// run said or did anything, so a failed resume can be told from one that worked.
type runOutcome struct {
	summary  string
	produced bool
	werr     error
}

// noOutputMsg is the failure for a harness that exits cleanly having said
// nothing. A resumed run reports it so the caller retries it fresh.
const noOutputMsg = "harness exited without any output (check its auth or quota)"

// stdoutOutput reports whether ev is text or a tool line the run's stdout
// produced. A stderr diagnostic is logged, but it is not a result.
func stdoutOutput(ev providers.Event) bool {
	if ev.Stderr {
		return false
	}
	return ev.Kind == contracts.LogTool || ev.Kind == contracts.LogText && strings.TrimSpace(ev.Text) != ""
}

// runAgent starts spec and streams its output into the agent's log. The error
// is a run with no outcome (it never started, or printed nothing); werr is the
// process's exit error after output.
func (r *Runner) runAgent(ctx context.Context, threadID contracts.ThreadID, t contracts.DispatchTask, spec providers.SessionSpec) (runOutcome, error) {
	adapter, err := r.registry.NewAdapter(spec)
	if err != nil {
		return runOutcome{}, err
	}
	r.auditLog("agent.spawn", map[string]any{
		"agentId": string(t.AgentID), "role": string(t.Role), "harness": string(spec.Harness),
		"model": spec.Model, "workdir": spec.Workdir, "task": t.Task, "brief": clip(t.Brief, 500),
		"promptBytes": len(spec.Prompt),
	})
	if err := adapter.Start(ctx, spec); err != nil {
		r.auditLog("agent.error", map[string]any{"agentId": string(t.AgentID), "error": err.Error()})
		return runOutcome{}, err
	}
	events, err := adapter.Stream(ctx)
	if err != nil {
		return runOutcome{}, err
	}

	var text replyText
	var tail failureTail
	produced := false
	var session string
stream:
	for {
		// A cancelled run stops reading at once. A harness's pipes can stay open
		// after the harness dies (a grandchild that left its process group), so
		// waiting for the stream to close could hang the run, and the turn that
		// waits on a curator run with it. The rest drains in the background so
		// the adapter can still unwind.
		var ev providers.Event
		select {
		case <-ctx.Done():
			go func() {
				for range events {
				}
			}()
			break stream
		case e, ok := <-events:
			if !ok {
				break stream
			}
			ev = e
		}
		tail.add(ev)
		r.captureSession(ctx, threadID, t.AgentID, spec, ev, "", &session)
		if stdoutOutput(ev) {
			produced = true
		}
		r.recordEvent(ctx, threadID, t.AgentID, ev)
		if ev.Usage != nil {
			r.recordUsage(ctx, threadID, t.AgentID, t.Role, false, *ev.Usage, spec.Harness, usageModel(ev, spec.Model))
		}
		if ev.Kind == contracts.LogText && strings.TrimSpace(ev.Text) != "" {
			// A protocol action frame is a tool call, not a finding: routes
			// through the inbox like a printed command line.
			if frame, ok := ParseToolLine(ev.Text); ok {
				if call, ok := frameCall(frame); ok {
					if !ev.Stderr {
						produced = true
					}
					r.postAgentCall(threadID, t.AgentID, call)
					text.toolCall()
					continue
				}
			}
		}
		text.add(ev)
	}
	werr := adapter.Wait(ctx)
	r.auditLog("agent.exit", map[string]any{
		"agentId": string(t.AgentID), "status": statusWord(werr), "error": errString(werr),
	})
	// A steer that arrived during this run has no run left to read it. Say so
	// in the agent's log rather than let it vanish.
	if late := r.steers.Drain(threadID, t.AgentID); len(late) > 0 {
		msg := fmt.Sprintf("%d steer(s) from the team lead arrived during this run and were not delivered: the agent has no further run", len(late))
		_ = r.logs.Append(threadID, contracts.LogEntry{AgentID: t.AgentID, Kind: contracts.LogError, Text: msg, At: r.clock()})
		r.publishOutput(threadID, t.AgentID, contracts.LogError, msg)
	}

	// A harness that exits cleanly having said nothing on stdout is a silent
	// failure — a dead API key, a swallowed quota error printed to stderr —
	// and must not read as an empty, green agent. Its stderr is logged but is
	// no result, so the caller retries it fresh.
	if werr == nil && !produced {
		msg := noOutputMsg
		_ = r.logs.Append(threadID, contracts.LogEntry{AgentID: t.AgentID, Kind: contracts.LogError, Text: msg, At: r.clock()})
		r.publishOutput(threadID, t.AgentID, contracts.LogError, msg)
		return runOutcome{}, tail.wrap(ctx, errors.New(msg))
	}
	werr = tail.wrap(ctx, werr)

	// Some harnesses print the `$AT_TOOL tool …` command instead of executing
	// it with their shell. Route the action kinds through the tool inbox,
	// attributed to this agent, so the next pass handles them like a real
	// call; everything else stays the agent's findings. Text deltas are
	// arbitrary chunks, so a printed command can straddle two events — join
	// without separators, the real newlines are already in the deltas.
	raw := text.String()
	var findings []string
	for _, line := range strings.Split(raw, "\n") {
		if call, ok := toolbox.ParseCommandLine(line); ok && routedPrintedKind(call.Kind) {
			if call.Kind.IsReview() {
				r.applyPrintedReview(ctx, threadID, t.AgentID, call)
			} else {
				r.postAgentCall(threadID, t.AgentID, call)
			}
			continue
		}
		findings = append(findings, line)
	}

	// A summary of only whitespace is no result at all; the trailing split of
	// a stream ending in a newline must not become one either.
	summary := strings.TrimSpace(strings.Join(findings, "\n"))
	return runOutcome{summary: summary, produced: produced, werr: werr}, nil
}

// runTask runs one agent to completion. curate marks the auto context-manager
// run: its input is the clipped notebook and its summary replaces the context
// key instead of writing result_*.
func (r *Runner) runTask(ctx context.Context, threadID contracts.ThreadID, t contracts.DispatchTask, curate bool) (string, error) {
	// A cancellation here targets only this agent: either the turn ended or
	// the user stopped the agent specifically. Both map to a cancelled status.
	ctx, cancel := context.WithCancel(ctx)
	tc := r.trackCancel(t.AgentID, cancel)
	defer r.untrackCancel(t.AgentID, tc)

	role, ok := r.roles.Get(t.Role)
	if !ok {
		return "", fmt.Errorf("unknown role %q", t.Role)
	}
	if !r.roleUsable(t.Role) {
		return "", fmt.Errorf("role %q is disabled", t.Role)
	}
	// A wildcard agent is the lead's definition: its brief is the system
	// prompt. role is a copy of the registered value, so the registry keeps the
	// fallback prompt.
	if t.Role == contracts.RoleWildcard {
		if strings.TrimSpace(t.Brief) == "" {
			return "", fmt.Errorf("role %q needs a brief", t.Role)
		}
		role.SystemPrompt = strings.TrimSpace(t.Brief)
	}
	auto := r.autoModeFor(ctx, threadID)
	// An explicit user choice (council membership) is honored regardless of
	// auto mode; an orchestrator pick still needs auto mode to override.
	overrideRuntime := auto || t.Override
	roleHarness, _, roleVariant := r.roleRuntimeFor(ctx, threadID, role)
	// In auto mode the orchestrator picks the runtime per task: a requested
	// harness wins when it is known and enabled, mirroring how resolveModel
	// treats requested models. Otherwise the role's configured harness stands.
	// A variant belongs to the role's harness, so it never follows a switch.
	harness, variant := roleHarness, roleVariant
	if overrideRuntime && t.Harness.Valid() && t.Harness != roleHarness && r.harnessAllowed(t.Harness) {
		harness, variant = t.Harness, ""
	}
	if !r.harnessAllowed(harness) {
		return "", fmt.Errorf("harness %q is disabled", harness)
	}
	model := r.resolveModelFor(ctx, threadID, role, harness, t.Model, auto, t.Override)
	r.setStatus(ctx, threadID, t.AgentID, contracts.AgentRunning, "")

	inherited, _ := r.inherited.Render()
	peerMailbox := r.peerMailboxFor(ctx, threadID)
	reviews := r.openReviewsFor(ctx, threadID, t.Role)
	var shared string
	var curatedTo time.Time
	var images []providers.ImageInput
	if curate {
		shared, curatedTo = curatorInput(r.notebookFor(threadID))
	} else {
		shared = r.sharedFor(threadID, t.DependsOn)
		images = r.turnImagesFor(threadID)
	}
	steering := r.steers.Drain(threadID, t.AgentID)
	prompt := BuildSubagentPrompt(role, t.Task, r.userRequestFor(ctx, threadID), inherited, shared, reviews, peerMailbox, r.teammateMessages(threadID, t.AgentID, peerMailbox), steering)
	prompt += babysitterAppendix(t, r.promptBabysitterRoster(ctx, threadID))
	prompt += r.generalAppendix(ctx, threadID, false)
	if r.fluidUI() {
		prompt += "\n\n## Fluid UI\n" + fluidUIHelp + fluidUISubagent
	}

	env := r.toolEnv(threadID, t.AgentID)
	env = append(env, "AT_ROLE="+string(t.Role), "AT_TASK="+t.Task)
	env = append(env, subagentGitEnv(role)...)
	spec := providers.SessionSpec{
		AgentID:  t.AgentID,
		ThreadID: threadID,
		Role:     t.Role,
		Harness:  harness,
		Model:    model,
		Variant:  variant,
		Prompt:   prompt,
		Workdir:  r.workdirFor(ctx, threadID),
		Env:      env,
	}
	fresh := spec
	if prior := t.Resume; prior != nil && prior.ID != "" && t.ResumePrompt != "" && prior.Harness == harness && prior.Model == model {
		spec.SessionID, spec.Resume, spec.Prompt = prior.ID, true, t.ResumePrompt
	}
	var out runOutcome
	var err error
	run := func(rt contracts.LeadRuntime, note string) error {
		if note == "" {
			out, err = r.runSubagent(ctx, threadID, t, r.withImages(spec, images), r.withImages(fresh, images))
		} else {
			again := fresh
			again.Harness, again.Model, again.Variant = rt.Harness, rt.Model, rt.Variant
			again.Prompt += note
			out, err = r.runAgent(ctx, threadID, t, r.withImages(again, images))
		}
		return cmp.Or(err, out.werr)
	}
	// A curator run is housekeeping; it is not worth a retry.
	if curate {
		_ = run(contracts.LeadRuntime{}, "")
	} else {
		_, _ = r.recovering(ctx, threadID, t.AgentID, t.Task, contracts.LeadRuntime{Harness: harness, Model: model, Variant: variant}, run)
	}
	if err != nil {
		// A failed rerun must replace an earlier run's result under this name,
		// or the lead reads the stale one as this run's outcome.
		if !curate {
			r.storeResult(ctx, threadID, t, "[failed: "+err.Error()+"]")
		}
		return "", err
	}
	summary, werr := out.summary, out.werr

	if curate {
		if summary != "" {
			r.notebookFor(threadID).SetAt(ContextKey, summary, string(t.AgentID), curatedTo)
			r.setSharedContext(ctx, threadID, ContextKey, summary, t.AgentID)
		}
	} else if summary != "" || werr != nil {
		// A crashed agent's partial output must not read as a clean result.
		stored := clipResult(summary)
		if werr != nil {
			stored = "[failed: " + werr.Error() + "] " + stored
		}
		r.storeResult(ctx, threadID, t, stored)
	}
	return summary, werr
}

// sharedFor renders the thread's notebook for an agent's prompt. The results of
// the tasks it depends on are always in it, and the notes and results the
// curated summary already covers are left to the summary.
func (r *Runner) sharedFor(threadID contracts.ThreadID, dependsOn []string) string {
	always := make([]string, len(dependsOn))
	for i, name := range dependsOn {
		always[i] = resultKeyPrefix + name
	}
	return r.notebookFor(threadID).RenderWith(contextstore.RenderOptions{
		Always: always,
		Fold:   func(key string) bool { return key == notesKey || strings.HasPrefix(key, resultKeyPrefix) },
	})
}

// withImages gives a run the turn's images: natively, and as a path note too
// when its harness may not take them.
func (r *Runner) withImages(spec providers.SessionSpec, images []providers.ImageInput) providers.SessionSpec {
	spec.Images = images
	if r.registry.ImageSupport(spec.Harness) != providers.ImagesSupported {
		spec.Prompt += imagesNote(images)
	}
	return spec
}

// reportStatus matches the STATUS field of the report executors and testers end
// with, whether it has its own line or follows the other fields.
var reportStatus = regexp.MustCompile("\\bSTATUS[\\s*_`]*:[\\s*_`]*([A-Za-z]+)([^\\n]*)")

// unfinishedReport is why an agent that exited cleanly did not finish its task,
// by its own report: the last STATUS it gave says blocked, partial or failed.
// "" when it finished, gave no status, or has a role that reports none.
func unfinishedReport(role contracts.RoleID, findings string) string {
	if role != contracts.RoleExecutor && role != contracts.RoleTester {
		return ""
	}
	all := reportStatus.FindAllStringSubmatch(findings, -1)
	if len(all) == 0 {
		return ""
	}
	last := all[len(all)-1]
	switch strings.ToLower(last[1]) {
	case "blocked", "partial", "partially", "incomplete", "fail", "failed":
		return clip("reported "+last[1]+last[2], rosterReasonBytes)
	}
	return ""
}

// storeResult records a task's result_<name>. A rerun under the same name
// (revive, retry) supersedes the old result; keeping both would put a stale or
// failed one in every later prompt.
func (r *Runner) storeResult(ctx context.Context, threadID contracts.ThreadID, t contracts.DispatchTask, stored string) {
	key := resultKeyPrefix + t.Name
	r.notebookFor(threadID).Set(key, stored, string(t.AgentID))
	r.setSharedContext(ctx, threadID, key, stored, t.AgentID)
}

// runSubagent runs spec, retrying once from fresh when it fails before doing
// anything.
func (r *Runner) runSubagent(ctx context.Context, threadID contracts.ThreadID, t contracts.DispatchTask, spec, fresh providers.SessionSpec) (runOutcome, error) {
	out, err := r.runAgent(ctx, threadID, t, spec)
	if (err != nil || out.werr != nil) && !out.produced && ctx.Err() == nil {
		// A run that fails before doing anything — a stale resumed session, a
		// harness that would not start, a transient auth or quota blip — is
		// retried once fresh, with the full task. Nothing it did is repeated.
		reason := err
		if reason == nil {
			reason = out.werr
		}
		r.auditLog("session.fallback", map[string]any{"agentId": string(t.AgentID), "resume": spec.Resume, "error": errString(reason)})
		out, err = r.runAgent(ctx, threadID, t, fresh)
	}
	return out, err
}

// postAgentCall queues one tool call pulled out of an agent's stream — a
// printed command line or a protocol frame — attributed to that agent, so the
// next toolTasks drain handles it like a real call: a message forwards through
// the mailbox, a subagent's dispatch or spawn becomes a gated spawn request,
// and the lead's spawn or decision runs directly.
func (r *Runner) postAgentCall(threadID contracts.ThreadID, from contracts.AgentID, call toolbox.Call) {
	call.AgentID = from
	if r.tools == nil {
		return
	}
	r.tools.Post(threadID, call)
	line := "tool " + string(call.Kind)
	_ = r.logs.Append(threadID, contracts.LogEntry{AgentID: from, Kind: contracts.LogTool, Text: line, At: r.clock()})
	r.publishOutput(threadID, from, contracts.LogTool, line)
}

// routedPrintedKind reports whether a printed tool command from a subagent is
// an action to route rather than findings. Dispatch and spawn become gated
// spawn requests in the drain, and approve/reject from a non-lead are ignored
// with an audit; message forwards through the mailbox. Inbox rides the queue
// so the drain can refuse it where the caller reads it — a printed line can
// never read mid-run. Review calls apply at once rather than queueing. Every
// other kind a subagent prints stays its findings.
func routedPrintedKind(k toolbox.Kind) bool {
	switch k {
	case toolbox.KindMessage, toolbox.KindDispatch, toolbox.KindSpawn, toolbox.KindApprove, toolbox.KindReject, toolbox.KindInbox,
		toolbox.KindReviewComment, toolbox.KindReviewReply, toolbox.KindReviewResolve:
		return true
	default:
		return false
	}
}

// leadRuntime resolves lead i's harness, model and variant: the orchestrator
// role's runtime, with the thread's per-lead override on top. Overriding the
// harness drops the role's model, which belongs to the role's harness.
func (r *Runner) leadRuntime(ctx context.Context, threadID contracts.ThreadID, lead int, role contracts.Role) (contracts.Harness, string, string) {
	if rt, ok := r.movedLead(threadID, leadAgentID(lead)); ok {
		return rt.Harness, rt.Model, rt.Variant
	}
	harness, model, variant := r.roleRuntimeFor(ctx, threadID, role)
	if r.engine == nil {
		return harness, model, variant
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return harness, model, variant
	}
	ov := st.LeadRuntimeFor(lead)
	if ov.Harness.Valid() && ov.Harness != harness {
		harness, model, variant = ov.Harness, "", ""
	}
	if ov.Model != "" {
		model = ov.Model
	}
	if ov.Variant != "" {
		variant = ov.Variant
	}
	return harness, model, variant
}

// runOrchestratorPass runs one orchestrator process for lead `lead` and collects
// its text output and tool calls. Usage from the orchestrator is attributed as
// orchestrator.
func (r *Runner) runOrchestratorPass(ctx context.Context, threadID contracts.ThreadID, lead int, agentID contracts.AgentID, role contracts.Role, prompt SplitPrompt, pass int, images []providers.ImageInput) (string, []ToolCall, error) {
	ctx, cancel := context.WithCancel(ctx)
	tc := r.trackCancel(agentID, cancel)
	defer r.untrackCancel(agentID, tc)

	harness, model, variant := r.leadRuntime(ctx, threadID, lead, role)
	var text string
	var calls []ToolCall
	start := contracts.LeadRuntime{Harness: harness, Model: model, Variant: variant}
	rt, err := r.recovering(ctx, threadID, agentID, r.userRequestFor(ctx, threadID), start,
		func(rt contracts.LeadRuntime, note string) (err error) {
			attempt := prompt
			if note != "" {
				// The move lasts the turn, so later passes stay off the failed model.
				r.moveLead(threadID, agentID, rt)
				attempt.add(note + " Anything you already dispatched is queued; do not dispatch it again.")
			}
			text, calls, err = r.orchestratorAttempt(ctx, threadID, lead, agentID, role, attempt, pass, images)
			return err
		})
	if rt != start {
		r.keepSwitch(ctx, threadID, contracts.Command{Type: contracts.CmdLeadRuntimeSet, LeadRuntime: &contracts.LeadRuntimeSet{Index: lead, Runtime: rt}})
	}
	return text, calls, err
}

// orchestratorAttempt is one try at a lead's pass on its current runtime.
func (r *Runner) orchestratorAttempt(ctx context.Context, threadID contracts.ThreadID, lead int, agentID contracts.AgentID, role contracts.Role, prompt SplitPrompt, pass int, images []providers.ImageInput) (string, []ToolCall, error) {
	harness, model, variant := r.leadRuntime(ctx, threadID, lead, role)
	if !r.harnessAllowed(harness) {
		return "", nil, fmt.Errorf("harness %q is disabled", harness)
	}
	if rules, listing := r.generalPrompt(ctx, threadID, true); rules != "" {
		prompt.Static += "\n" + rules
		prompt.add("\n" + listing)
	}
	env := r.toolEnv(threadID, agentID)
	env = append(env, "AT_ROLE=orchestrator", "AT_PASS="+strconv.Itoa(pass))
	base := providers.SessionSpec{
		AgentID:  agentID,
		ThreadID: threadID,
		Role:     contracts.RoleOrchestrator,
		Harness:  harness,
		Model:    model,
		Variant:  variant,
		Images:   images,
		Workdir:  r.workdirFor(ctx, threadID),
		Env:      env,
	}
	spec := passSpec(base, r.priorSession(ctx, threadID, agentID), prompt)
	fp := staticFingerprint(prompt.Static)
	text, calls, produced, err := r.orchestratorRun(ctx, threadID, agentID, pass, spec, fp)
	if err != nil && !produced && ctx.Err() == nil {
		// A pass that fails before saying anything — a stale resumed session,
		// a harness that would not start, a transient auth or quota blip — is
		// retried once fresh, with the full prompt.
		r.auditLog("session.fallback", map[string]any{"agentId": string(agentID), "pass": pass, "resume": spec.Resume, "error": err.Error()})
		text, calls, produced, err = r.orchestratorRun(ctx, threadID, agentID, pass, passSpec(base, nil, prompt), fp)
	}
	if err != nil && produced && ctx.Err() == nil && !r.autopilotTakes(ctx, threadID, err, calls) {
		// A pass that spoke or dispatched before its harness exited badly
		// keeps what it did: failing the turn would throw away the lead's
		// dispatches and the work behind them. The lead sees the error in its
		// log, and the turn carries on.
		line := "lead pass ended with an error after its output; keeping what it did: " + err.Error()
		_ = r.logs.Append(threadID, contracts.LogEntry{AgentID: agentID, Kind: contracts.LogError, Text: line, At: r.clock()})
		r.publishOutput(threadID, agentID, contracts.LogError, line)
		err = nil
	}
	return text, calls, err
}

// orchestratorRun runs one orchestrator process for spec and collects its text
// and tool calls. produced reports whether the run said or did anything before
// it ended, so a failed resume can be told from one that did work.
func (r *Runner) orchestratorRun(ctx context.Context, threadID contracts.ThreadID, agentID contracts.AgentID, pass int, spec providers.SessionSpec, fp string) (string, []ToolCall, bool, error) {
	adapter, err := r.registry.NewAdapter(spec)
	if err != nil {
		return "", nil, false, err
	}
	r.auditLog("agent.spawn", map[string]any{
		"agentId": string(agentID), "role": "orchestrator", "pass": pass,
		"harness": string(spec.Harness), "model": spec.Model, "workdir": spec.Workdir, "promptBytes": len(spec.Prompt),
	})
	if err := adapter.Start(ctx, spec); err != nil {
		r.auditLog("agent.error", map[string]any{"agentId": string(agentID), "error": err.Error()})
		return "", nil, false, err
	}
	events, err := adapter.Stream(ctx)
	if err != nil {
		return "", nil, false, err
	}

	var text replyText
	var calls []ToolCall
	var tail failureTail
	produced := false
	var session string
	for ev := range events {
		tail.add(ev)
		r.captureSession(ctx, threadID, agentID, spec, ev, fp, &session)
		if stdoutOutput(ev) {
			produced = true
		}
		if call, ok := ParseToolLine(ev.Text); ok {
			if !ev.Stderr {
				produced = true
			}
			text.toolCall()
			// A protocol action frame is delivered through the same inbox
			// drain as a printed command line; only dispatch frames are
			// minted directly into the pass's task set here.
			if routed, ok := frameCall(call); ok && call.Name != "dispatch_task" {
				r.postAgentCall(threadID, agentID, routed)
				continue
			}
			calls = append(calls, *call)
			_ = r.logs.Append(threadID, contracts.LogEntry{AgentID: agentID, Kind: contracts.LogTool, Text: ev.Text, At: r.clock()})
			r.publishOutput(threadID, agentID, contracts.LogTool, ev.Text)
			continue
		}
		r.recordEvent(ctx, threadID, agentID, ev)
		if ev.Usage != nil {
			r.recordUsage(ctx, threadID, agentID, contracts.RoleOrchestrator, true, *ev.Usage, spec.Harness, usageModel(ev, spec.Model))
		}
		text.add(ev)
	}
	werr := adapter.Wait(ctx)
	if werr == nil && spec.Resume && !produced {
		// A resumed session that exits cleanly with nothing on stdout is a
		// stale or swallowed resume. Fail it so the caller retries it fresh.
		// A quiet fresh pass is legitimate: a later pass may have nothing to
		// add.
		werr = errors.New(noOutputMsg)
	}
	r.auditLog("agent.exit", map[string]any{
		"agentId": string(agentID), "role": "orchestrator", "pass": pass,
		"status": statusWord(werr), "error": errString(werr),
	})
	werr = tail.wrap(ctx, werr)

	// Some harnesses print the `$AT_TOOL tool …` command instead of executing it
	// with their shell tool. Treat those lines as real calls so dispatch still
	// works, and keep them out of the user-facing summary. The inbox dedupes a
	// call that was both executed and printed.
	// Text deltas are arbitrary chunks, so a command can straddle two events.
	// Join without adding separators; real newlines are already in the deltas.
	raw := text.String()
	var kept []string
	for _, line := range strings.Split(raw, "\n") {
		if call, ok := toolbox.ParseCommandLine(line); ok {
			if call.Kind.IsReview() {
				r.applyPrintedReview(ctx, threadID, agentID, call)
				continue
			}
			call.AgentID = agentID
			if r.tools != nil {
				r.tools.Post(threadID, call)
			}
			_ = r.logs.Append(threadID, contracts.LogEntry{
				AgentID: agentID, Kind: contracts.LogTool,
				Text: "tool " + string(call.Kind), At: r.clock(),
			})
			r.publishOutput(threadID, agentID, contracts.LogTool, "tool "+string(call.Kind))
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), calls, produced, werr
}

// sessionRun is what a one-shot session continues from and leaves behind.
type sessionRun struct {
	// resume names the harness session to continue; empty starts one.
	resume string
	// system is static text for a harness with a system-prompt channel, and
	// fingerprint names the static text the session has been given.
	system      string
	fingerprint string

	// session is the id the harness reported, and produced whether the run
	// said or did anything.
	session  string
	produced bool
}

// runSoloPass runs one one-shot session of a solo thread's single agent and
// returns its text. There is no orchestrator protocol: every text line is
// conversation, no tool lines are parsed or routed, and the spec carries no
// AT_* environment at all — the solo agent has lead git parity and the
// process adapter scrubs ambient AT_* regardless.
func (r *Runner) runSoloPass(ctx context.Context, threadID contracts.ThreadID, agentID contracts.AgentID, rt contracts.LeadRuntime, prompt string, images []providers.ImageInput, pass int, run *sessionRun) (string, error) {
	return r.runSession(ctx, threadID, agentID, contracts.RoleOrchestrator, soloName, rt, prompt, images, pass, run)
}

// runSession is the one-shot session behind solo passes and plan drafts: an
// agent on an explicit runtime that runs outside the orchestrator protocol.
// The role names the agent's standing — the orchestrator role is a lead with
// full git and steering hooks, any other role is confined to read-only git.
// label is how the session reads in the audit log.
func (r *Runner) runSession(ctx context.Context, threadID contracts.ThreadID, agentID contracts.AgentID, role contracts.RoleID, label string, rt contracts.LeadRuntime, prompt string, images []providers.ImageInput, pass int, run *sessionRun) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	tc := r.trackCancel(agentID, cancel)
	defer r.untrackCancel(agentID, tc)

	lead := role == contracts.RoleOrchestrator
	if !rt.Harness.Valid() {
		return "", fmt.Errorf("%s harness %q is not set", label, rt.Harness)
	}
	if !r.harnessAllowed(rt.Harness) {
		return "", fmt.Errorf("harness %q is disabled", rt.Harness)
	}
	prompt += r.generalAppendix(ctx, threadID, lead)
	spec := providers.SessionSpec{
		AgentID:  agentID,
		ThreadID: threadID,
		Role:     role,
		Harness:  rt.Harness,
		Model:    rt.Model,
		Variant:  rt.Variant,
		Prompt:   prompt,
		Images:   images,
		Workdir:  r.workdirFor(ctx, threadID),
		Env:      r.toolEnv(threadID, agentID),

		SystemPrompt: run.system,
		SessionID:    run.resume,
		Resume:       run.resume != "",
	}
	if !lead {
		spec.Env = append(spec.Env, gitguard.Env()...)
	}
	// Steering between tool calls needs the hook's call-back environment, so a
	// lead's pass gets that environment only when the daemon can answer the hook.
	if lead && r.toolPath != "" && r.endpoint != nil && r.steering != nil {
		spec.ToolSteering = true
	}
	adapter, err := r.registry.NewAdapter(spec)
	if err != nil {
		return "", err
	}
	r.auditLog("agent.spawn", map[string]any{
		"agentId": string(agentID), "role": label, "pass": pass,
		"harness": string(rt.Harness), "model": spec.Model, "workdir": spec.Workdir, "promptBytes": len(spec.Prompt),
	})
	if err := adapter.Start(ctx, spec); err != nil {
		r.auditLog("agent.error", map[string]any{"agentId": string(agentID), "error": err.Error()})
		return "", err
	}
	events, err := adapter.Stream(ctx)
	if err != nil {
		return "", err
	}

	var text replyText
	var tail failureTail
	emitted := false
	var session string
	for ev := range events {
		emitted = true
		tail.add(ev)
		r.captureSession(ctx, threadID, agentID, spec, ev, run.fingerprint, &session)
		if ev.HarnessSession != "" {
			run.session = ev.HarnessSession
		}
		run.produced = run.produced || stdoutOutput(ev)
		r.recordEvent(ctx, threadID, agentID, ev)
		if ev.Usage != nil {
			r.recordUsage(ctx, threadID, agentID, role, lead, *ev.Usage, spec.Harness, usageModel(ev, spec.Model))
		}
		text.add(ev)
	}
	werr := adapter.Wait(ctx)
	r.auditLog("agent.exit", map[string]any{
		"agentId": string(agentID), "role": label, "pass": pass,
		"status": statusWord(werr), "error": errString(werr),
	})

	// A harness that exits cleanly but emitted nothing is a silent failure —
	// the same guard runTask applies — and must not read as a green, empty
	// result.
	if werr == nil && (!emitted || spec.Resume && !run.produced) {
		msg := "harness exited without any output (check its auth or quota)"
		_ = r.logs.Append(threadID, contracts.LogEntry{AgentID: agentID, Kind: contracts.LogError, Text: msg, At: r.clock()})
		r.publishOutput(threadID, agentID, contracts.LogError, msg)
		return "", tail.wrap(ctx, errors.New(msg))
	}

	return strings.TrimSpace(text.String()), tail.wrap(ctx, werr)
}

// replyText collects an agent's prose. Text deltas are arbitrary chunks of one
// block, so back-to-back chunks join without separators (real newlines are
// already in them). A tool call ends the block: the text after it is a new
// block (Claude sends each one whole) and starts a new paragraph instead of
// running into the last sentence.
//
// A harness's stderr is a diagnostic — a warning, a progress note — and never
// the agent's answer, so it is logged but kept out of the reply. Folding it in
// put the CLI's words in the agent's mouth: a Command Code turn cap reads as
// "Warning: Reached maximum conversation turns…" followed by the reply it cut
// off, as if the agent had said both.
type replyText struct {
	parts []string
	gap   bool
}

func (t *replyText) add(ev providers.Event) {
	switch {
	case ev.Stderr:
		return
	case ev.Kind == contracts.LogTool:
		t.toolCall()
	case ev.Kind == contracts.LogText && strings.TrimSpace(ev.Text) != "":
		if t.gap {
			t.parts = append(t.parts, "\n\n")
		}
		t.gap = false
		t.parts = append(t.parts, ev.Text)
	}
}

// toolCall ends the current text block.
func (t *replyText) toolCall() { t.gap = len(t.parts) > 0 }

func (t *replyText) String() string { return strings.Join(t.parts, "") }

// auditLog records one action for post-hoc debugging.
func (r *Runner) auditLog(kind string, fields map[string]any) {
	if r.audit != nil {
		r.audit(kind, fields)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func statusWord(err error) string {
	if err == nil {
		return "ok"
	}
	return "failed"
}

// Roster renders every subagent in the thread with its status, so the team lead
// can see what it has already dispatched.
func (r *Runner) Roster(state *domain.ThreadState) string {
	var subs []contracts.Agent
	for _, id := range state.AgentOrder {
		if a := state.Agents[id]; !a.IsOrchestrator() {
			subs = append(subs, a)
		}
	}
	var b strings.Builder
	// A long-lived thread would otherwise list every agent it ever ran in every
	// lead prompt. The oldest finished agents drop out of the list, never one
	// still working; their results stay in the notebook.
	excess := len(subs) - rosterMaxAgents
	if excess > 0 {
		kept, omitted := subs[:0:0], 0
		for _, a := range subs {
			if excess > omitted && a.Status.Terminal() {
				omitted++
				continue
			}
			kept = append(kept, a)
		}
		subs = kept
		if omitted > 0 {
			fmt.Fprintf(&b, "- (%d earlier finished agents omitted; read one with tool agent-logs --to <name>)\n", omitted)
		}
	}
	for _, a := range subs {
		fmt.Fprintf(&b, "- %s (%s): %s [%s]", a.Name, a.Role, clip(a.Task, rosterTaskBytes), a.Status)
		if (a.Status == contracts.AgentFailed || a.Status == contracts.AgentCancelled) && strings.TrimSpace(a.Reason) != "" {
			b.WriteString(" — " + clip(a.Reason, rosterReasonBytes))
			if a.Reason == RestartReason {
				b.WriteString("; it may have been cut off mid-run, so read its log and check what it already did before repeating its work")
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

// RestartReason is the reason on an agent the daemon ended because the process
// that was running it died with the previous daemon.
const RestartReason = "daemon restarted"

// RecordInterrupted leaves a result for an agent a restart cut off, so a lead
// reading the notebook sees that the work was interrupted rather than finding
// no result at all. It replaces any result from an earlier run of that name.
func (r *Runner) RecordInterrupted(ctx context.Context, threadID contracts.ThreadID, a contracts.Agent) {
	key := "result_" + a.Name
	stored := "[interrupted: the daemon restarted while this agent was running; whatever it printed before then is in its log, readable with tool agent-logs]"
	r.notebookFor(threadID).Set(key, stored, string(a.ID))
	r.setSharedContext(ctx, threadID, key, stored, a.ID)
}

const (
	rosterMaxAgents   = 60
	rosterTaskBytes   = 300
	rosterReasonBytes = 200
	// resultNotebookBytes caps one stored result_<name> entry; the full output
	// stays in the agent's log.
	resultNotebookBytes = 4096
)

// clipResult keeps the head and the tail of a long result and says how to read
// the rest. The tail stays because the verdict (CHECKS/CHANGED/STATUS) is the
// last thing an agent prints.
func clipResult(s string) string {
	if len(s) <= resultNotebookBytes {
		return s
	}
	return contextstore.ClipMiddle(s, resultNotebookBytes) + fmt.Sprintf("\n[%d bytes total; read the full log with tool agent-logs]", len(s))
}

// projectChoices lists the environment's projects, one "- id: name (path)"
// line each, for a lead that may start a subthread in another project. Empty
// when there is no other project to choose.
func (r *Runner) projectChoices() string {
	if r.settings == nil {
		return ""
	}
	projects := r.settings.Projects()
	if len(projects) < 2 {
		return ""
	}
	var b strings.Builder
	for _, p := range projects {
		fmt.Fprintf(&b, "- %s: %s (%s)\n", p.ID, p.Name, p.Path)
	}
	return b.String()
}

// workdir is the fallback directory handed to agents.
func (r *Runner) workdir() string {
	if r.settings == nil {
		return ""
	}
	return r.settings.Workdir()
}

// workdirFor resolves a thread's working directory: its worktree when it has one
// on disk, otherwise its project's path, falling back to the environment default
// when the thread has no project.
func (r *Runner) workdirFor(ctx context.Context, threadID contracts.ThreadID) string {
	if r.settings == nil {
		return ""
	}
	base := r.settings.Workdir()
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return base
	}
	if st.General {
		base = GeneralWorkdir(base)
	}
	if st.ProjectID != "" {
		if project, ok := r.settings.Project(st.ProjectID); ok && project.Path != "" {
			base = project.Path
		}
	}
	return worktree.Resolve(st.Worktree, base)
}

// roleRuntimeFor resolves a role's runtime for one thread: the thread's
// thread-scoped override wins over the daemon-wide settings, over the role's
// built-in default. It reads the engine snapshot, never a shared mutable map, so
// concurrent turns running different jobs do not see each other's overrides.
// Empty override fields inherit the lower layer.
func (r *Runner) roleRuntimeFor(ctx context.Context, threadID contracts.ThreadID, role contracts.Role) (contracts.Harness, string, string) {
	harness, model, variant := r.roleRuntime(role)
	if r.engine == nil || threadID == "" {
		return harness, model, variant
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return harness, model, variant
	}
	ov, ok := st.RoleRuntimeFor(role.ID)
	if !ok {
		return harness, model, variant
	}
	// Overriding the harness drops the inherited model and variant, which
	// belong to the harness they were configured for. Mirror leadRuntime: a
	// harness-only override must not send the old harness's model to the new
	// one.
	if ov.Harness.Valid() && ov.Harness != harness {
		harness, model, variant = ov.Harness, "", ""
	}
	if ov.Model != "" {
		model = ov.Model
	}
	if ov.Variant != "" {
		variant = ov.Variant
	}
	return harness, model, variant
}

// roleRuntime resolves a role's harness/model/variant from settings and the
// role's built-in default, ignoring any thread-scoped override.
func (r *Runner) roleRuntime(role contracts.Role) (contracts.Harness, string, string) {
	harness, model, variant := role.DefaultHarness, role.DefaultModel, role.DefaultVariant
	if r.settings == nil {
		return harness, model, variant
	}
	cfg, ok := r.settings.RoleConfig(role.ID)
	if !ok {
		return harness, model, variant
	}
	if cfg.Harness.Valid() {
		harness = cfg.Harness
	}
	if cfg.Model != "" {
		model = cfg.Model
	}
	if cfg.Variant != "" {
		variant = cfg.Variant
	}
	return harness, model, variant
}

// harnessAllowed reports whether a harness is enabled in settings.
func (r *Runner) harnessAllowed(h contracts.Harness) bool {
	return r.settings == nil || r.settings.HarnessEnabled(h)
}

// roleUsable reports whether a role may run. Required roles always run, even if
// a hand-edited settings file disables them. An unknown role is never usable.
func (r *Runner) roleUsable(id contracts.RoleID) bool {
	role, ok := r.roles.Get(id)
	if !ok {
		return false
	}
	if role.Required {
		return true
	}
	if r.settings == nil {
		return !role.Experimental
	}
	return r.settings.RoleEnabled(id) && (!role.Experimental || r.settings.ExperimentalRoles())
}

// experimentalRoles reports whether the user opted into experimental roles.
func (r *Runner) experimentalRoles() bool {
	return r.settings != nil && r.settings.ExperimentalRoles()
}

// fluidUI reports whether the user turned on the experimental fluid UI.
func (r *Runner) fluidUI() bool {
	return r.settings != nil && r.settings.FluidUI()
}

// roleChoices splits the registry into the roles the lead may dispatch and the
// non-required roles that are off, rendered for the lead's prompt. The lead's
// own role and the facilitator are left out: the facilitator is dispatched only
// by the council machinery, never by the lead.
func (r *Runner) roleChoices() (usable, disabled string) {
	var on, off []string
	for _, role := range r.roles.List() {
		if role.ID == contracts.RoleOrchestrator || role.ID == contracts.RoleFacilitator {
			continue
		}
		if r.roleUsable(role.ID) {
			on = append(on, string(role.ID))
		} else {
			off = append(off, string(role.ID))
		}
	}
	return strings.Join(on, "|"), strings.Join(off, ", ")
}

// runtimeChoices renders the harness/model options the orchestrator may pick
// from in auto mode: enabled harnesses with every model each reports, so any
// listed model can be requested.
func (r *Runner) runtimeChoices() string {
	if r.registry == nil {
		return ""
	}
	var b strings.Builder
	for _, harness := range r.harnessList() {
		if r.settings != nil && !r.settings.HarnessEnabled(harness) {
			continue
		}
		var models []string
		if r.models != nil {
			models = r.models.List(harness)
		}
		fmt.Fprintf(&b, "- %s", harness)
		if len(models) > 0 {
			b.WriteString(": " + strings.Join(models, ", "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// harnessList returns the harnesses worth offering: known to the registry.
func (r *Runner) harnessList() []contracts.Harness {
	return []contracts.Harness{
		contracts.HarnessOpenCode,
		contracts.HarnessClaude,
		contracts.HarnessCodex,
		contracts.HarnessPi,
		contracts.HarnessCommandCode,
	}
}

// autoModeFor reports whether the orchestrator picks per-task runtimes for a
// thread: the environment default, or the thread's own toggle.
func (r *Runner) autoModeFor(ctx context.Context, threadID contracts.ThreadID) bool {
	if r.settings != nil && r.settings.AutoMode() {
		return true
	}
	if r.engine == nil {
		return false
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st == nil {
		return false
	}
	return st.AutoMode
}

func (r *Runner) setTurnRequest(threadID contracts.ThreadID, text string) {
	r.turnMu.Lock()
	defer r.turnMu.Unlock()
	if r.turnRequests == nil {
		r.turnRequests = map[contracts.ThreadID]string{}
	}
	r.turnRequests[threadID] = text
}

// addTurnImages adds images the user attached to the running turn, its steering
// included, to what its subagents are shown.
func (r *Runner) addTurnImages(threadID contracts.ThreadID, images []providers.ImageInput) {
	if len(images) == 0 {
		return
	}
	r.turnMu.Lock()
	defer r.turnMu.Unlock()
	if r.turnImages == nil {
		r.turnImages = map[contracts.ThreadID][]providers.ImageInput{}
	}
	r.turnImages[threadID] = append(r.turnImages[threadID], images...)
}

func (r *Runner) turnImagesFor(threadID contracts.ThreadID) []providers.ImageInput {
	r.turnMu.Lock()
	defer r.turnMu.Unlock()
	return slices.Clone(r.turnImages[threadID])
}

func (r *Runner) clearTurnRequest(threadID contracts.ThreadID) {
	r.turnMu.Lock()
	defer r.turnMu.Unlock()
	delete(r.turnRequests, threadID)
	delete(r.turnImages, threadID)
}

// userRequestFor is the request a subagent's task is judged against: the
// running turn's own request, else the thread's latest user-authored message,
// else its controller's (a relaunched thread's opener has no user author). ""
// when there is none.
func (r *Runner) userRequestFor(ctx context.Context, threadID contracts.ThreadID) string {
	r.turnMu.Lock()
	text, ok := r.turnRequests[threadID]
	r.turnMu.Unlock()
	if ok && strings.TrimSpace(text) != "" {
		return text
	}
	if r.engine == nil {
		return ""
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st == nil {
		return ""
	}
	for i := len(st.Messages) - 1; i >= 0; i-- {
		if a := st.Messages[i].Author; a == "user" || (st.ControlledBy != "" && a == string(st.ControlledBy)) {
			return st.Messages[i].Text
		}
	}
	return ""
}

// peerMailboxFor reports whether peer messaging is on for a thread, reading the
// durable thread state the same way auto mode is read.
func (r *Runner) peerMailboxFor(ctx context.Context, threadID contracts.ThreadID) bool {
	if r.engine == nil {
		return false
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st == nil {
		return false
	}
	return st.PeerMailbox
}

// teammateMessages drains the agent's runtime inbox at the moment its prompt is
// built. An agent waiting behind a dependency receives the peer traffic that
// arrived while it waited directly in its first prompt; draining keeps the
// lead's next-pass relay from repeating what was already delivered here.
func (r *Runner) teammateMessages(threadID contracts.ThreadID, id contracts.AgentID, peerMailbox bool) []contracts.MailboxPosted {
	if !peerMailbox || r.mailbox == nil {
		return nil
	}
	return r.mailbox.Drain(threadID, id)
}

// resolveModel picks the model a role runs on for the harness it will run on.
// Priority:
//
//  1. No request: the role's configured model, if the harness is the role's own.
//  2. A harness other than the role's never takes the role's model. Only an
//     explicit override (council membership) or an auto-mode request the
//     chosen harness allows is used; otherwise the model is empty and the
//     harness runs its own default.
//  3. A role with no configured model trusts the request (the settings UI
//     feeds per-role models through here).
//  4. An explicit user override (council membership) runs exactly what was
//     asked for.
//  5. Auto mode may pick another model, bounded by the thread's own approved
//     list, else the harness's environment list, when one is configured. With
//     neither, any model the harness actually reports is allowed — enabling
//     auto mode is the opt-in.
//
// Anything else falls back to the role's model.
func (r *Runner) resolveModel(role contracts.Role, harness contracts.Harness, requested string, auto, override bool) string {
	roleHarness, model, _ := r.roleRuntime(role)
	resolved, _ := r.resolveModelAgainst(context.Background(), "", roleHarness, model, harness, requested, auto, override)
	return resolved
}

// resolveModelFor is resolveModel with the thread's role override applied. When
// the requested model is dropped for the role or harness default, it leaves one
// model.fallback audit line so the choice can be read back later.
func (r *Runner) resolveModelFor(ctx context.Context, threadID contracts.ThreadID, role contracts.Role, harness contracts.Harness, requested string, auto, override bool) string {
	roleHarness, model, _ := r.roleRuntimeFor(ctx, threadID, role)
	resolved, reason := r.resolveModelAgainst(ctx, threadID, roleHarness, model, harness, requested, auto, override)
	if reason != "" && requested != "" && resolved != requested {
		shown := resolved
		if shown == "" {
			shown = "harness default"
		}
		r.auditLog("model.fallback", map[string]any{
			"threadId": string(threadID), "role": string(role.ID), "harness": string(harness),
			"requested": requested, "resolved": shown, "reason": reason,
		})
	}
	return resolved
}

// resolveModelAgainst returns the model to run and, when it is not the one
// requested, the reason it was dropped. An empty result means the harness default.
func (r *Runner) resolveModelAgainst(ctx context.Context, threadID contracts.ThreadID, roleHarness contracts.Harness, model string, harness contracts.Harness, requested string, auto, override bool) (string, string) {
	sameHarness := harness == roleHarness
	if !sameHarness {
		model = ""
	}
	if requested == "" {
		return model, ""
	}
	if override {
		return requested, ""
	}
	if !sameHarness {
		if !auto {
			return "", "auto mode off"
		}
		if r.autoAllowed(ctx, threadID, harness, requested) {
			return requested, ""
		}
		return "", "model not allowed in auto mode"
	}
	if model == "" {
		return requested, ""
	}
	if !auto {
		return model, "auto mode off"
	}
	if !r.autoAllowed(ctx, threadID, harness, requested) {
		return model, "model not allowed in auto mode"
	}
	return requested, ""
}

// autoAllowed reports whether a model may run in auto mode on a harness: a
// thread's own allowlist wins when it has one; otherwise inside that harness's
// approved list when it has one, otherwise any model the harness actually reports.
func (r *Runner) autoAllowed(ctx context.Context, threadID contracts.ThreadID, harness contracts.Harness, requested string) bool {
	if threadID != "" && r.engine != nil {
		if st, err := r.engine.State(ctx, threadID); err == nil && st != nil && len(st.AutoApprovedModels) > 0 {
			for _, m := range st.AutoApprovedModels[string(harness)] {
				if m == requested {
					return true
				}
			}
			return false
		}
	}
	if r.settings == nil {
		return true
	}
	if approved := r.settings.ApprovedModelsFor(harness); len(approved) > 0 {
		_, ok := approved[requested]
		return ok
	}
	if r.models == nil {
		return true
	}
	for _, m := range r.models.List(harness) {
		if m == requested {
			return true
		}
	}
	return false
}

// recordUsage ledgers one usage frame and appends it to the thread log.
// harness and model name the run that produced it; a frame-reported model
// (ev.Model) wins over the requested one when the caller passes it through
// model. When the harness reported no cost — codex never does — the spend
// is priced from the model catalog, so it does not read as $0.0000. A cost
// the harness did report is authoritative and never recomputed.
func (r *Runner) recordUsage(ctx context.Context, threadID contracts.ThreadID, agent contracts.AgentID, role contracts.RoleID, orchestrator bool, u contracts.TokenUsage, harness contracts.Harness, model string) {
	if u.CostUSD == 0 && r.catalog != nil && model != "" {
		if price := r.catalog.Price(ctx, harness, model); price != nil {
			u.CostUSD = price.CostUSD(u)
		}
	}
	r.ledger.Record(agent, role, orchestrator, u)

	// Stamp the spend with the turn it belongs to, so usage can be read per turn.
	turn, _ := r.engine.Turn(ctx, threadID)

	_ = r.engine.Dispatch(ctx, contracts.Command{
		ID:       r.nextID(),
		Type:     contracts.CmdUsageRecord,
		ThreadID: threadID,
		Usage:    &contracts.UsageRecorded{AgentID: agent, Role: role, Usage: u, Turn: turn},
	})
}

// usageModel is the model a usage frame prices against: the model the
// harness reported running, when a frame names one, else the model the
// run was asked for.
func usageModel(ev providers.Event, requested string) string {
	if ev.Model != "" {
		return ev.Model
	}
	return requested
}

// recordModel stores the model a harness reported for an agent. The decider
// drops repeats, so a model repeated on every frame costs no extra events.
func (r *Runner) recordModel(ctx context.Context, threadID contracts.ThreadID, agent contracts.AgentID, model string) {
	_ = r.engine.Dispatch(ctx, contracts.Command{
		ID:            r.nextID(),
		Type:          contracts.CmdAgentModelObserve,
		ThreadID:      threadID,
		ModelObserved: &contracts.AgentModelObserved{AgentID: agent, Model: model},
	})
}

// ResumeCommand is the shell line that continues an agent's latest run in its
// harness CLI: cd to the thread's working directory, then resume the session.
// Claude keys its sessions by directory, so the cd is part of the command.
func (r *Runner) ResumeCommand(ctx context.Context, threadID contracts.ThreadID, agentID contracts.AgentID) (string, error) {
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return "", err
	}
	if !st.Exists {
		return "", fmt.Errorf("thread %q does not exist", threadID)
	}
	a, ok := st.Agents[agentID]
	if !ok {
		return "", fmt.Errorf("agent %q is not in thread %q", agentID, threadID)
	}
	// The session belongs to the harness it ran on, which a later dispatch may
	// have switched away from.
	harness := a.Harness
	if a.SessionHarness != "" {
		harness = a.SessionHarness
	}
	argv, ok := providers.ResumeArgv(harness, a.HarnessSession)
	if !ok {
		return "", errors.New("no resumable session: the agent has not run yet, or its harness keeps no session")
	}
	line := strings.Join(argv, " ")
	if wd := r.workdirFor(ctx, threadID); wd != "" {
		line = "cd " + shellQuote(wd) + " && " + line
	}
	return line, nil
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (r *Runner) setStatus(ctx context.Context, threadID contracts.ThreadID, agent contracts.AgentID, status contracts.AgentStatus, reason string) {
	// Status writes must survive the turn ending: a cancelled turn still owes
	// the thread its terminal status, so detach from the caller's context.
	_ = r.engine.Dispatch(context.WithoutCancel(ctx), contracts.Command{
		ID:       r.nextID(),
		Type:     contracts.CmdAgentStatusSet,
		ThreadID: threadID,
		Status:   &contracts.AgentStatusChanged{AgentID: agent, Status: status, Reason: reason},
	})
}

func (r *Runner) setSharedContext(ctx context.Context, threadID contracts.ThreadID, key, value string, author contracts.AgentID) {
	_ = r.engine.Dispatch(ctx, contracts.Command{
		ID:            r.nextID(),
		Type:          contracts.CmdSharedContextSet,
		ThreadID:      threadID,
		SharedContext: &contracts.SharedContextSet{Key: key, Value: value, AuthorID: author},
	})
}

func (r *Runner) nextID() string { return fmt.Sprintf("cmd-%d", r.seq.Add(1)) }

// publishOutput streams one agent output line to the thread's subscribers. Only
// human-meaningful kinds are streamed; usage and raw frames stay in the log.
func (r *Runner) publishOutput(threadID contracts.ThreadID, agent contracts.AgentID, kind contracts.LogKind, text string) {
	r.publishAgentOutput(threadID, contracts.AgentOutput{AgentID: agent, Kind: kind, Text: text})
}

func (r *Runner) publishAgentOutput(threadID contracts.ThreadID, out contracts.AgentOutput) {
	if out.Text == "" {
		return
	}
	switch out.Kind {
	case contracts.LogText, contracts.LogReasoning, contracts.LogTool, contracts.LogRaw, contracts.LogError:
	default:
		return
	}
	r.engine.Publish(threadID, out)
}

// recordEvent logs one adapter event and streams it, keeping its structured
// tool call on both.
//
// A stderr line is a diagnostic from the harness, not the agent's prose: it is
// logged as raw so no client renders it as the reply being written. Command
// Code prints its turn-cap warning there, and as "text" it showed up above the
// cut-off answer as if the agent had said it.
func (r *Runner) recordEvent(ctx context.Context, threadID contracts.ThreadID, agent contracts.AgentID, ev providers.Event) {
	if ev.Model != "" {
		r.recordModel(ctx, threadID, agent, ev.Model)
	}
	if ev.Kind == "" {
		return
	}
	kind := ev.Kind
	if ev.Stderr && kind == contracts.LogText {
		kind = contracts.LogRaw
	}
	_ = r.logs.Append(threadID, contracts.LogEntry{AgentID: agent, Kind: kind, Text: ev.Text, Tool: ev.Tool, At: r.clock()})
	r.publishAgentOutput(threadID, contracts.AgentOutput{AgentID: agent, Kind: kind, Text: ev.Text, Tool: ev.Tool})
}

// toolEnv is the environment that lets an agent call back through `atd tool`.
func (r *Runner) toolEnv(threadID contracts.ThreadID, agentID contracts.AgentID) []string {
	env := []string{
		"AT_THREAD_ID=" + string(threadID),
		"AT_AGENT_ID=" + string(agentID),
	}
	if r.toolPath != "" {
		env = append(env, "AT_TOOL="+r.toolPath)
	}
	if r.endpoint != nil {
		if url := r.endpoint(); url != "" {
			env = append(env, "AT_DAEMON_URL="+url)
		}
	}
	if r.token != "" {
		env = append(env, "AT_TOKEN="+r.token)
	}
	return env
}

// subagentGitEnv confines a subagent to read-only git. The lead keeps the full
// git so it can commit, branch, and merge the work its agents produced.
func subagentGitEnv(role contracts.Role) []string {
	if role.ID == contracts.RoleOrchestrator {
		return nil
	}
	return gitguard.Env()
}

// DrainTools returns and clears the tool calls posted for a thread.
func (r *Runner) DrainTools(threadID contracts.ThreadID) []toolbox.Call {
	if r.tools == nil {
		return nil
	}
	return r.tools.Drain(threadID)
}

// DrainSteering returns and clears the user's pending mid-run steering messages.
func (r *Runner) DrainSteering(threadID contracts.ThreadID) []steering.Entry {
	if r.steering == nil {
		return nil
	}
	return r.steering.Drain(threadID)
}

// recordSteeringTaken records that the agent took these steering messages: the
// injected count for the pending style, and the consumed ids so the transcript
// marks them. Both the solo pass loop and the tool-call hook call it.
func (r *Runner) recordSteeringTaken(ctx context.Context, threadID contracts.ThreadID, entries []steering.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	consumed := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.MessageID != "" {
			consumed = append(consumed, entry.MessageID)
		}
	}
	if err := r.engine.Dispatch(ctx, contracts.Command{
		ID:       r.nextID(),
		Type:     contracts.CmdSteeringInjected,
		ThreadID: threadID,
		Injected: &contracts.SteeringInjected{Count: len(entries)},
	}); err != nil {
		return err
	}
	if len(consumed) == 0 {
		return nil
	}
	return r.engine.Dispatch(ctx, contracts.Command{
		ID:              r.nextID(),
		Type:            contracts.CmdSteeringConsume,
		ThreadID:        threadID,
		SteeringConsume: &contracts.SteeringConsumed{MessageIDs: consumed},
	})
}

// HasSteering reports whether steering arrived for a thread.
func (r *Runner) HasSteering(threadID contracts.ThreadID) bool {
	return r.steering != nil && r.steering.Has(threadID)
}

// titleRuntimeFor is generateTitle's runtime resolution: the thread's solo
// runtime when set — a solo thread names itself on its own harness instead of
// quietly running the orchestrator role's — or its first planner's or its
// designer's, falling back to the role's.
func (r *Runner) titleRuntimeFor(ctx context.Context, threadID contracts.ThreadID, role contracts.Role) (contracts.Harness, string, string) {
	if r.engine != nil {
		if st, err := r.engine.State(ctx, threadID); err == nil && st != nil {
			if st.SoloRuntime != nil {
				rt := *st.SoloRuntime
				return rt.Harness, rt.Model, rt.Variant
			}
			// A plan thread names itself on its first planner's runtime.
			if st.Planning() {
				rt := st.PlanRuntimes[0]
				return rt.Harness, rt.Model, rt.Variant
			}
			// A design thread names itself on its designer's runtime.
			if st.DesignRuntime != nil {
				rt := *st.DesignRuntime
				return rt.Harness, rt.Model, rt.Variant
			}
		}
	}
	return r.roleRuntimeFor(ctx, threadID, role)
}

// generateTitle asks the orchestrator's model to name the session, or to
// review its current title once it has one. It runs off the turn so it cannot
// delay the reply. A review that keeps the current title dispatches no rename.
func (r *Runner) generateTitle(ctx context.Context, threadID contracts.ThreadID, role contracts.Role, currentTitle, userMessage, summary string) {
	harness, model, variant := r.titleRuntimeFor(ctx, threadID, role)
	if !r.harnessAllowed(harness) {
		return
	}

	prompt := BuildTitlePrompt(userMessage, summary)
	if !isDefaultTitle(currentTitle) {
		prompt = BuildTitleReviewPrompt(currentTitle, userMessage, summary)
	}
	const orchAgent = contracts.AgentID("agent-orchestrator")
	spec := providers.SessionSpec{
		AgentID:  orchAgent,
		ThreadID: threadID,
		Role:     contracts.RoleOrchestrator,
		Harness:  harness,
		Model:    model,
		Variant:  variant,
		Prompt:   prompt,
		Workdir:  r.workdirFor(ctx, threadID),
		Env:      r.toolEnv(threadID, orchAgent),
	}

	adapter, err := r.registry.NewAdapter(spec)
	if err != nil {
		return
	}
	if err := adapter.Start(ctx, spec); err != nil {
		return
	}
	events, err := adapter.Stream(ctx)
	if err != nil {
		return
	}

	var text []string
	for ev := range events {
		if ev.Usage != nil {
			r.recordUsage(ctx, threadID, orchAgent, contracts.RoleOrchestrator, true, *ev.Usage, spec.Harness, usageModel(ev, spec.Model))
		}
		if ev.Kind == contracts.LogText && strings.TrimSpace(ev.Text) != "" {
			text = append(text, ev.Text)
		}
	}
	_ = adapter.Wait(ctx)

	title := cleanTitle(strings.Join(text, "\n"))
	if title == "" || title == contracts.DefaultThreadTitle {
		return
	}
	if title == strings.TrimSpace(currentTitle) {
		return
	}
	// The user may have renamed the thread while the model was answering; the
	// earlier title decision must not overwrite that rename.
	if state, err := r.engine.State(ctx, threadID); err == nil && state != nil && state.Title != strings.TrimSpace(currentTitle) {
		return
	}
	_ = r.engine.Dispatch(ctx, contracts.Command{
		ID:       r.nextID(),
		Type:     contracts.CmdThreadRename,
		ThreadID: threadID,
		Title:    title,
	})
}

// reviewTitle reads the thread's latest title and asks the model to review it
// against the completed turn.
func (r *Runner) reviewTitle(ctx context.Context, threadID contracts.ThreadID, role contracts.Role, userMessage, summary string) {
	current := ""
	if state, err := r.engine.State(ctx, threadID); err == nil && state != nil {
		current = state.Title
	}
	r.generateTitle(ctx, threadID, role, current, userMessage, summary)
}

// startTitleTask runs one background title session, tracked so Close can
// cancel and join it. It reports false once the runner is closing.
func (r *Runner) startTitleTask(fn func(context.Context)) bool {
	r.titleMu.Lock()
	if r.titleClosed {
		r.titleMu.Unlock()
		return false
	}
	if r.titleCtx == nil {
		r.titleCtx, r.titleCancel = context.WithCancel(context.Background())
	}
	ctx := r.titleCtx
	r.titleWG.Add(1)
	r.titleMu.Unlock()
	go func() {
		defer r.titleWG.Done()
		fn(ctx)
	}()
	return true
}

// queueTitleReview runs a title review in the background. wait, when set, is
// the provisional start-of-turn naming; reviews for the same thread also wait
// for the previous review, so they apply in turn order.
func (r *Runner) queueTitleReview(threadID contracts.ThreadID, wait <-chan struct{}, run func(context.Context)) {
	r.titleMu.Lock()
	if r.titleClosed {
		r.titleMu.Unlock()
		return
	}
	if r.titleCtx == nil {
		r.titleCtx, r.titleCancel = context.WithCancel(context.Background())
	}
	if r.titleTails == nil {
		r.titleTails = map[contracts.ThreadID]chan struct{}{}
	}
	prev := r.titleTails[threadID]
	done := make(chan struct{})
	r.titleTails[threadID] = done
	ctx := r.titleCtx
	r.titleWG.Add(1)
	r.titleMu.Unlock()

	go func() {
		defer r.titleWG.Done()
		defer func() {
			close(done)
			r.titleMu.Lock()
			if r.titleTails[threadID] == done {
				delete(r.titleTails, threadID)
			}
			r.titleMu.Unlock()
		}()
		if wait != nil {
			select {
			case <-wait:
			case <-ctx.Done():
				return
			}
		}
		if prev != nil {
			select {
			case <-prev:
			case <-ctx.Done():
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		run(ctx)
	}()
}

// Close cancels and joins pending title sessions so none outlives the runner.
func (r *Runner) Close() {
	r.titleMu.Lock()
	r.titleClosed = true
	cancel := r.titleCancel
	r.titleMu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.titleWG.Wait()
}

// cleanTitle reduces a model reply to a single short title.
func cleanTitle(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.Trim(line, "`\"'*#")
		line = strings.TrimSpace(line)
		if lower := strings.ToLower(line); strings.HasPrefix(lower, "title:") {
			line = strings.TrimSpace(line[len("title:"):])
		}
		line = strings.Join(strings.Fields(line), " ")
		if len(line) > 60 {
			line = strings.TrimSpace(line[:60])
		}
		if line != "" {
			return line
		}
	}
	return ""
}

// isDefaultTitle reports whether a thread still carries the placeholder name.
func isDefaultTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || t == contracts.DefaultThreadTitle
}

// concurrency is the maximum number of tasks run at once.
func (r *Runner) concurrency() int {
	if r.cfg.MaxConcurrency > 0 {
		return r.cfg.MaxConcurrency
	}
	return 4
}

func (r *Runner) maxPasses() int {
	if r.cfg.MaxPasses > 0 {
		return r.cfg.MaxPasses
	}
	return 3
}

// threadStatuses seeds the scheduler with the thread's agents from earlier
// passes (latest per name wins), skipping the batch itself. An earlier agent
// still pending or running never changes during this batch, so a dependent on
// it is cancelled like any other unsatisfied dependency.
func (r *Runner) threadStatuses(ctx context.Context, threadID contracts.ThreadID, tasks []contracts.DispatchTask) map[string]contracts.AgentStatus {
	status := make(map[string]contracts.AgentStatus, len(tasks))
	if r.engine == nil {
		return status
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st == nil {
		return status
	}
	batch := make(map[contracts.AgentID]bool, len(tasks))
	for _, t := range tasks {
		batch[t.AgentID] = true
	}
	for _, id := range st.AgentOrder {
		a := st.Agents[id]
		if batch[id] || a.IsOrchestrator() {
			continue
		}
		status[a.Name] = a.Status
	}
	return status
}

// unknownDependency names the first dependency that is in neither the batch
// nor the thread, so a typo cannot read as satisfied.
func unknownDependency(deps []string, status map[string]contracts.AgentStatus) (string, bool) {
	for _, d := range deps {
		if _, ok := status[d]; !ok {
			return d, true
		}
	}
	return "", false
}

// resolveDependencies maps each dependency to the task name it means. A task's
// own name goes through safeName ("Build API" is named "Build-API"), so the
// model's spelling of a dependency must too, or the dependent is cancelled as
// unknown. An exact match wins, so names that were never sanitised (protocol
// task ids) still resolve. The caller's tasks are not changed.
func resolveDependencies(tasks []contracts.DispatchTask, known map[string]contracts.AgentStatus) []contracts.DispatchTask {
	out := make([]contracts.DispatchTask, len(tasks))
	copy(out, tasks)
	for i, t := range out {
		if len(t.DependsOn) == 0 {
			continue
		}
		deps := make([]string, 0, len(t.DependsOn))
		for _, d := range t.DependsOn {
			d = strings.TrimSpace(d)
			if d == "" {
				continue
			}
			if _, ok := known[d]; !ok {
				if _, ok := known[safeName(d)]; ok {
					d = safeName(d)
				}
			}
			deps = append(deps, d)
		}
		out[i].DependsOn = deps
	}
	return out
}

// brokenDependency names the first dependency that ended failed or cancelled,
// so its dependents are cancelled at once instead of waiting for the batch to
// stall.
func brokenDependency(deps []string, status map[string]contracts.AgentStatus) (string, contracts.AgentStatus, bool) {
	for _, d := range deps {
		if s := status[d]; s == contracts.AgentFailed || s == contracts.AgentCancelled {
			return d, s, true
		}
	}
	return "", "", false
}

// blockedBy names the first dependency that has not succeeded, with its state.
func blockedBy(deps []string, status map[string]contracts.AgentStatus) string {
	for _, d := range deps {
		if status[d] != contracts.AgentSucceeded {
			return fmt.Sprintf("dependency %s is %s (a cycle, or an agent that never ran)", d, status[d])
		}
	}
	return "unsatisfied dependencies"
}

func depsSucceeded(deps []string, status map[string]contracts.AgentStatus) bool {
	for _, d := range deps {
		if status[d] != contracts.AgentSucceeded {
			return false
		}
	}
	return true
}
