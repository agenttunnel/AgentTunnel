package transport

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/autopilot"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// The workflow runner carries out the actions the workflow state machine asks
// for. Each stage is an ordinary thread, opened through the pipeline helpers,
// so worktrees, the pipeline bar and knowledge cards keep working.
//
// A runner pass is level-triggered: every wake re-reads each running node's
// thread and decides from the state. A missed event therefore costs latency,
// never a stuck run. Events only wake the worker; the engine subscription
// never waits on it, so a dispatch from the worker cannot block the stream.

// workflowRunner owns the in-memory copy of every active run. mu serializes
// every change to a run, whether the worker or an RPC makes it.
type workflowRunner struct {
	mu   sync.Mutex
	runs map[string]*workflow.Run
	wake chan struct{}
	// ctx bounds the autopilot asks the runner starts; asking holds the ask
	// out for each autopilot node, by run and node, as the node's turn.
	ctx    context.Context
	asking map[string]int
	// ask replaces the decision model in tests.
	ask autopilot.Ask
	// reviews are the threads whose replies may have ended a pipeline review turn.
	reviewMu sync.Mutex
	reviews  map[contracts.ThreadID]bool
}

// SetWorkflowNotifier installs the callback the daemon uses to tell clients a
// run changed. The argument is the run id. The runner reads it under its lock,
// so the write takes the lock too.
func (d *Dispatcher) SetWorkflowNotifier(fn func(runID string)) {
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	d.workflowNotifier = fn
}

// StartWorkflows subscribes the runner to the engine, loads every active run
// and drives it forward. It returns a function that stops the runner and waits
// for it to finish. Nothing runs when the daemon has no workflow store.
func (d *Dispatcher) StartWorkflows(ctx context.Context) func() {
	if d.workflows == nil || d.engine == nil || d.artifacts == nil {
		return func() {}
	}
	events, unsub := d.engine.SubscribeAll()
	loopCtx, cancel := context.WithCancel(ctx)
	wake := make(chan struct{}, 1)
	// The wake channel is read under the runner lock elsewhere (wfWake), so
	// the write takes it too.
	d.wf.mu.Lock()
	d.wf.wake, d.wf.ctx = wake, loopCtx
	d.wf.mu.Unlock()
	d.wfLoad()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-loopCtx.Done():
				return
			case ev := <-events:
				if wfEventWakes(ev) {
					d.wf.noteReview(ev.ThreadID)
					select {
					case wake <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-wake:
				d.wfScan(loopCtx)
				d.recordReviews(loopCtx)
			}
		}
	}()
	// The boot scan recovers runs whose nodes finished while the daemon was down.
	select {
	case wake <- struct{}{}:
	default:
	}
	return func() {
		cancel()
		unsub()
		wg.Wait()
	}
}

// wfEventWakes reports whether an event may have finished a stage: an agent
// reached a terminal status, or a thread was deleted (a deleted stage fails).
func wfEventWakes(ev contracts.Event) bool {
	switch p := ev.Payload.(type) {
	case contracts.AgentStatusChanged:
		return p.Status.Terminal()
	case contracts.MessageSent:
		// A reply is recorded after its agent turns terminal; this is the wake that follows it.
		return true
	case contracts.ThreadDeleted:
		return true
	}
	return false
}

// wfReplied reports whether a finished turn's reply is in the transcript, or
// whether there is none to wait for: an agent that failed or was cancelled. The
// orchestrator marks its agent succeeded before it posts the reply, so a settle
// that reads the turn in between would take an empty result.
func wfReplied(st *domain.ThreadState) bool {
	for _, a := range st.Agents {
		if a.Status != contracts.AgentSucceeded {
			return true
		}
	}
	for _, m := range finalTurnMessages(st) {
		if m.Author != "user" {
			return true
		}
	}
	return false
}

// wfLoad reads every active run from the store into memory.
func (d *Dispatcher) wfLoad() {
	runs, err := d.workflows.Runs()
	if err != nil {
		d.auditLog("workflow.load.failed", map[string]any{"error": err.Error()})
		return
	}
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	if d.wf.runs == nil {
		d.wf.runs = map[string]*workflow.Run{}
	}
	for _, r := range runs {
		if r.Status == workflow.RunActive {
			d.wf.runs[r.ID] = r
		}
	}
}

// wfScan advances every active run once.
func (d *Dispatcher) wfScan(ctx context.Context) {
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	for _, r := range d.wf.runs {
		d.wfResumeDecisions(r)
		d.wfSettle(ctx, r)
	}
}

// wfSettle checks each running node's thread. A node whose turn has ended is
// handed its outcome; the actions that follow run before the next node is
// looked at, so a node the machine just restarted is never read as finished.
// The pass repeats while it changes anything.
func (d *Dispatcher) wfSettle(ctx context.Context, r *workflow.Run) {
	if err := d.wfBackfill(ctx, r); err != nil {
		d.auditLog("workflow.backfill.failed", map[string]any{"runId": r.ID, "error": err.Error()})
		return
	}
	changed := true
	for changed && r.Status == workflow.RunActive {
		changed = false
		for _, n := range r.Def.Nodes {
			nr := r.Nodes[n.ID]
			if nr == nil || nr.Status != workflow.StatusRunning || nr.ThreadID == "" {
				continue
			}
			st, err := d.engine.State(ctx, contracts.ThreadID(nr.ThreadID))
			if err != nil {
				continue
			}
			var out workflow.Outcome
			switch {
			case !st.Exists:
				out = workflow.Outcome{Failed: true}
			case st.Turn < nr.Turn || !scheduleDepFinished(st) || !wfReplied(st):
				continue
			default:
				out = d.wfOutcome(ctx, r, &n, st)
			}
			before := nr.Status
			d.wfDrain(ctx, r, workflow.StageDone(r, n.ID, out))
			if nr.Status != before {
				changed = true
			}
		}
	}
	d.wfPersist(r)
}

// wfDrain carries out actions in order. A start that cannot be sent fails its
// node, and the failure is itself an outcome the machine handles.
func (d *Dispatcher) wfDrain(ctx context.Context, r *workflow.Run, acts []workflow.Action) {
	queue := acts
	for len(queue) > 0 {
		a := queue[0]
		queue = queue[1:]
		if a.Kind != workflow.ActStart && a.Kind != workflow.ActRevise {
			continue
		}
		if n := r.NodeDef(a.Node); n != nil && n.Kind == workflow.KindAutopilot {
			d.wfDecide(r, a.Node)
			continue
		}
		if err := d.wfStart(ctx, r, a.Node, a.Feedback); err != nil {
			d.auditLog("workflow.node.failed", map[string]any{"runId": r.ID, "node": a.Node, "error": err.Error()})
			queue = append(queue, workflow.StageDone(r, a.Node, workflow.Outcome{Failed: true})...)
			r.Nodes[a.Node].Note = err.Error()
		}
	}
}

// wfPersist saves a run after a change, drops it from memory once it ends,
// and tells the clients.
func (d *Dispatcher) wfPersist(r *workflow.Run) {
	// The ledger head is saved with the run, so an audit can tell when the tail
	// of the ledger was cut after the save.
	if d.artifacts != nil {
		if head, err := d.artifacts.Head(r.ID); err == nil {
			r.LedgerHead = head
		}
	}
	if err := d.workflows.SaveRun(r); err != nil {
		d.auditLog("workflow.save.failed", map[string]any{"runId": r.ID, "error": err.Error()})
	}
	if r.Status != workflow.RunActive {
		delete(d.wf.runs, r.ID)
	}
	if d.workflowNotifier != nil {
		d.workflowNotifier(r.ID)
	}
}

// wfStart runs a node's turn. The first visit opens the node's thread; later
// visits send a turn to it. Feedback is the findings a later stage sent back.
// After the turn is sent, its delivery is recorded: the artifacts it carried.
func (d *Dispatcher) wfStart(ctx context.Context, r *workflow.Run, nodeID, feedback string) error {
	if d.artifacts == nil {
		return errors.New("artifacts are unavailable")
	}
	n := r.NodeDef(nodeID)
	nr := r.Nodes[nodeID]
	if n == nil || nr == nil {
		return fmt.Errorf("node %q is not in this run", nodeID)
	}
	if nr.ThreadID == "" {
		id, err := d.wfOpenThread(ctx, r, n)
		if err != nil {
			return err
		}
		nr.ThreadID = string(id)
		d.wfFetchSources(ctx, r, n.ID, id)
		// The checkout must exist before the turn is written, since the
		// deliverables the turn names go into it.
		if err := d.ensureWorktree(ctx, id, ""); err != nil {
			return err
		}
		// The run's task belongs to the first thread a run opens, so every
		// artifact has a thread. Later stages read the same record.
		if err := d.wfRecordTask(ctx, r, id); err != nil {
			return err
		}
		text, arts, err := d.workflowTurn(ctx, r, n, feedback)
		if err != nil {
			return err
		}
		// The delivery is recorded before the turn is sent: if it cannot be
		// written, nothing is sent and the node fails.
		if _, err := d.recordDelivery(ctx, r.ID, string(id), text, arts); err != nil {
			return err
		}
		if _, err := d.pipelineSend(ctx, id, text, true); err != nil {
			return err
		}
		nr.Turn = 1
		return nil
	}
	id := contracts.ThreadID(nr.ThreadID)
	st, err := d.engine.State(ctx, id)
	if err != nil {
		return err
	}
	if !st.Exists {
		return fmt.Errorf("the thread for %q was deleted", n.Label)
	}
	if err := d.ensureWorktree(ctx, id, ""); err != nil {
		return err
	}
	text, arts, err := d.workflowTurn(ctx, r, n, feedback)
	if err != nil {
		return err
	}
	if _, err := d.recordDelivery(ctx, r.ID, string(id), text, arts); err != nil {
		return err
	}
	prev := st.Turn
	out, err := d.pipelineSend(ctx, id, text, false)
	if err != nil {
		return err
	}
	if steered, _ := out.(map[string]any)["steered"].(bool); steered {
		// A steer joins the turn already running, which is the one to wait on.
		nr.Turn = prev
	} else {
		nr.Turn = prev + 1
	}
	return nil
}

// wfOpenThread creates a node's thread. A node downstream of a stage stacks on
// the stage's thread; one fed by the prompt alone starts a fresh thread in the
// run's project.
func (d *Dispatcher) wfOpenThread(ctx context.Context, r *workflow.Run, n *workflow.Node) (contracts.ThreadID, error) {
	from, err := d.wfUpstream(ctx, r, n.ID)
	if err != nil {
		return "", err
	}
	if n.Kind == workflow.KindReview && from == nil {
		return "", errors.New("a review needs a stage before it to review")
	}
	title := wfTitle(r, n)
	var id contracts.ThreadID
	switch n.Kind {
	case workflow.KindReview:
		// Reviewing a build reads its checkout as a PR interview, the way a
		// pipeline review does. Reviewing text (a design or a plan) is a plain
		// solo turn over the upstream's reply.
		codeReview := from.Mode() == contracts.ModeImplement
		if codeReview {
			if err := d.ensureWorktree(ctx, from.ID, ""); err != nil {
				return "", err
			}
			if from, err = d.engine.State(ctx, from.ID); err != nil {
				return "", err
			}
		}
		rt, err := d.wfReviewRuntime(from, n)
		if err != nil {
			return "", err
		}
		if id, err = d.wfCreate(ctx, r, from, title, codeReview); err != nil {
			return "", err
		}
		cmds := []contracts.Command{
			{Type: contracts.CmdSoloRuntimeSet, SoloRuntime: &contracts.SoloRuntimeSet{Runtime: rt}},
		}
		if codeReview {
			cmds = append(cmds, contracts.Command{Type: contracts.CmdInterviewSet, Interview: wfBool(true)})
		}
		return id, d.wfDispatchAll(ctx, id, cmds...)

	case workflow.KindDesign:
		rt, err := d.wfRuntime(n, contracts.RoleDesigner)
		if err != nil {
			return "", err
		}
		if id, err = d.wfCreate(ctx, r, from, title, false); err != nil {
			return "", err
		}
		return id, d.wfDispatchAll(ctx, id,
			contracts.Command{Type: contracts.CmdDesignRuntimeSet, DesignRuntime: &contracts.DesignRuntimeSet{Runtime: rt}})

	case workflow.KindPlan:
		panel := n.Runtimes
		if len(panel) == 0 {
			rt, err := d.wfRuntime(n, contracts.RolePlanner)
			if err != nil {
				return "", err
			}
			panel = []contracts.LeadRuntime{rt}
		}
		if id, err = d.wfCreate(ctx, r, from, title, false); err != nil {
			return "", err
		}
		return id, d.wfDispatchAll(ctx, id,
			contracts.Command{Type: contracts.CmdPlanRuntimeSet, PlanRuntime: &contracts.PlanRuntimeSet{Runtimes: panel}})

	case workflow.KindCompare:
		if from == nil {
			return "", errors.New("a compare has no candidate to start from")
		}
		if n.Mode == workflow.ModeMerge {
			// A merge is a build stacked on the first candidate: it brings the
			// others into its own branch.
			if id, err = d.wfCreate(ctx, r, from, title, false); err != nil {
				return "", err
			}
			if rt, err := d.wfRuntime(n, contracts.RoleExecutor); err == nil {
				return id, d.wfDispatchAll(ctx, id,
					contracts.Command{Type: contracts.CmdSoloRuntimeSet, SoloRuntime: &contracts.SoloRuntimeSet{Runtime: rt}})
			}
			return id, nil
		}
		// A pick reads the first candidate's checkout as an interview, the way a
		// build review does, and names the others in its turn to read them too.
		if err := d.ensureWorktree(ctx, from.ID, ""); err != nil {
			return "", err
		}
		if from, err = d.engine.State(ctx, from.ID); err != nil {
			return "", err
		}
		rt, err := d.wfReviewRuntime(from, n)
		if err != nil {
			return "", err
		}
		if id, err = d.wfCreate(ctx, r, from, title, true); err != nil {
			return "", err
		}
		return id, d.wfDispatchAll(ctx, id,
			contracts.Command{Type: contracts.CmdSoloRuntimeSet, SoloRuntime: &contracts.SoloRuntimeSet{Runtime: rt}},
			contracts.Command{Type: contracts.CmdInterviewSet, Interview: wfBool(true)})

	case workflow.KindImplement:
		if id, err = d.wfCreate(ctx, r, from, title, false); err != nil {
			return "", err
		}
		if n.Team {
			if len(n.Runtimes) == 0 {
				return "", errors.New("a team implement needs at least one lead harness")
			}
			var cmds []contracts.Command
			for i, rt := range n.Runtimes {
				cmds = append(cmds, contracts.Command{Type: contracts.CmdLeadRuntimeSet,
					LeadRuntime: &contracts.LeadRuntimeSet{Index: i, Runtime: rt}})
			}
			return id, d.wfDispatchAll(ctx, id, cmds...)
		}
		// A solo build with no harness of its own takes the executor role's;
		// with neither, the thread runs as an orchestrator team, as any thread does.
		if rt, err := d.wfRuntime(n, contracts.RoleExecutor); err == nil {
			return id, d.wfDispatchAll(ctx, id,
				contracts.Command{Type: contracts.CmdSoloRuntimeSet, SoloRuntime: &contracts.SoloRuntimeSet{Runtime: rt}})
		}
		return id, nil
	}
	return "", fmt.Errorf("a %s node cannot open a thread", n.Kind)
}

// wfFetchSources brings the url and repo sources feeding a node into the
// thread's own folder, before its first turn. A source that cannot be fetched
// stays a link in the turn, so a failed fetch never stops the run.
func (d *Dispatcher) wfFetchSources(ctx context.Context, r *workflow.Run, nodeID string, id contracts.ThreadID) {
	var srcs []*workflow.Source
	for _, e := range r.Def.Edges {
		if e.Revise || e.To != nodeID {
			continue
		}
		if c := r.NodeDef(e.From); c != nil && c.Kind == workflow.KindContext && c.Source != nil &&
			(c.Source.Type == "url" || c.Source.Type == "repo") {
			srcs = append(srcs, c.Source)
		}
	}
	if len(srcs) == 0 {
		return
	}
	if err := d.ensureWorktree(ctx, id, ""); err != nil {
		return
	}
	st, err := d.engine.State(ctx, id)
	if err != nil || !st.Exists {
		return
	}
	dir := wfSourcesDir(d.stateWorkdir(st), id)
	if dir == "" {
		return
	}
	for _, src := range srcs {
		switch src.Type {
		case "url":
			_, _ = d.fetch.URL(ctx, src.Ref, dir)
		case "repo":
			_, _ = d.fetch.Repo(ctx, src.Ref, dir)
		}
	}
}

// threadRuntimes is the runtime actually used by a thread's turns, read from
// the state its mode commands recorded: the designer, the plan panel, the solo
// override, or each lead's sparse override laid over the orchestrator role's
// runtime.
func (d *Dispatcher) threadRuntimes(st *domain.ThreadState) []contracts.LeadRuntime {
	if st == nil {
		return d.roleRuntimes(nil, contracts.RoleOrchestrator)
	}
	if st.DesignRuntime != nil && st.DesignRuntime.Harness != "" {
		return []contracts.LeadRuntime{*st.DesignRuntime}
	}
	if len(st.PlanRuntimes) > 0 {
		return slices.Clone(st.PlanRuntimes)
	}
	if st.SoloRuntime != nil && st.SoloRuntime.Harness != "" {
		return []contracts.LeadRuntime{*st.SoloRuntime}
	}
	var base contracts.LeadRuntime
	if roles := d.roleRuntimes(st, contracts.RoleOrchestrator); len(roles) > 0 {
		base = roles[0]
	}
	var leads []contracts.LeadRuntime
	for i := 0; i < st.LeadCount(); i++ {
		rt := applyRuntimeOverride(base, st.LeadRuntimeFor(i))
		if rt.Harness != "" || rt.Model != "" || rt.Variant != "" {
			leads = append(leads, rt)
		}
	}
	return leads
}

// applyRuntimeOverride lays an override over rt, the way the runner's lead and
// role resolution does: overriding the harness drops the inherited model and
// variant, which belong to the harness they were configured for.
func applyRuntimeOverride(rt, ov contracts.LeadRuntime) contracts.LeadRuntime {
	if ov.Harness.Valid() && ov.Harness != rt.Harness {
		rt.Harness, rt.Model, rt.Variant = ov.Harness, "", ""
	}
	if ov.Model != "" {
		rt.Model = ov.Model
	}
	if ov.Variant != "" {
		rt.Variant = ov.Variant
	}
	return rt
}

// roleRuntimes is the runtime a role runs on: its built-in default with
// settings overrides applied, then the thread's own override for the role.
func (d *Dispatcher) roleRuntimes(st *domain.ThreadState, id contracts.RoleID) []contracts.LeadRuntime {
	var rt contracts.LeadRuntime
	for _, role := range contracts.BuiltinRoles() {
		if role.ID == id {
			rt = contracts.LeadRuntime{Harness: role.DefaultHarness, Model: role.DefaultModel, Variant: role.DefaultVariant}
			break
		}
	}
	if d.settings != nil {
		if cfg, ok := d.settings.RoleConfig(id); ok {
			if cfg.Harness.Valid() {
				rt.Harness, rt.Model, rt.Variant = cfg.Harness, "", ""
			}
			if cfg.Model != "" {
				rt.Model = cfg.Model
			}
			if cfg.Variant != "" {
				rt.Variant = cfg.Variant
			}
		}
	}
	if st != nil {
		if ov, ok := st.RoleRuntimeFor(id); ok {
			rt = applyRuntimeOverride(rt, ov)
		}
	}
	if rt.Harness == "" && rt.Model == "" && rt.Variant == "" {
		return nil
	}
	return []contracts.LeadRuntime{rt}
}

// wfRuntime is the harness a node runs on: its first own runtime, else the
// role's configured harness. A node with neither cannot start.
func (d *Dispatcher) wfRuntime(n *workflow.Node, role contracts.RoleID) (contracts.LeadRuntime, error) {
	if len(n.Runtimes) > 0 {
		return n.Runtimes[0], nil
	}
	if d.settings != nil {
		if cfg, ok := d.settings.RoleConfig(role); ok && cfg.Harness != "" {
			return contracts.LeadRuntime{Harness: cfg.Harness, Model: cfg.Model, Variant: cfg.Variant}, nil
		}
	}
	return contracts.LeadRuntime{}, fmt.Errorf("%s has no harness; pick one for it", n.Label)
}

// wfReviewRuntime is the reviewer a review node runs on: the node's own harness,
// else the pipeline's choice for a build.
func (d *Dispatcher) wfReviewRuntime(from *domain.ThreadState, n *workflow.Node) (contracts.LeadRuntime, error) {
	if len(n.Runtimes) > 0 {
		return n.Runtimes[0], nil
	}
	return d.reviewRuntime(from, pipelineParams{})
}

// wfCreate dispatches the thread a node opens: stacked on from when there is a
// stage before it, a plain project thread otherwise. Only a solo review shares
// its upstream's checkout, the way a pipeline review does.
func (d *Dispatcher) wfCreate(ctx context.Context, r *workflow.Run, from *domain.ThreadState, title string, sharesCheckout bool) (contracts.ThreadID, error) {
	if from == nil {
		id := d.newThreadID()
		err := d.engine.Dispatch(ctx, contracts.Command{
			ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: id,
			Title: title, ProjectID: r.ProjectID, General: r.General, Owner: contracts.ThreadOwnerUser,
			WorkflowFrom: contracts.ThreadID(r.ThreadID),
		})
		return id, err
	}
	child := d.newThreadID()
	create := contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: child,
		Title: title, ProjectID: from.ProjectID, General: from.General, PipelineFrom: from.ID,
		WorkflowFrom: contracts.ThreadID(r.ThreadID),
		Owner:        contracts.ThreadOwnerUser,
	}
	if sharesCheckout {
		create.Worktree = inheritWorktree(from.Worktree)
	}
	return child, d.engine.Dispatch(ctx, create)
}

// wfDispatchAll applies a node's mode commands to its new thread.
func (d *Dispatcher) wfDispatchAll(ctx context.Context, id contracts.ThreadID, cmds ...contracts.Command) error {
	for _, cmd := range cmds {
		cmd.ID = d.nextID()
		cmd.ThreadID = id
		if err := d.engine.Dispatch(ctx, cmd); err != nil {
			return err
		}
	}
	return nil
}

// wfUpstream is the thread a node's first taken stage input runs on, or nil
// when the prompt alone feeds it. A compare hands on its winner's thread.
func (d *Dispatcher) wfUpstream(ctx context.Context, r *workflow.Run, id string) (*domain.ThreadState, error) {
	for _, up := range r.Taken(id) {
		tid := d.wfThreadOf(r, up)
		if tid == "" {
			continue
		}
		return d.engine.State(ctx, contracts.ThreadID(tid))
	}
	return nil, nil
}

// wfThreadOf resolves the thread that carries a node's work: its own thread,
// a compare's winner, or the stage a gate passed through.
func (d *Dispatcher) wfThreadOf(r *workflow.Run, id string) string {
	n := r.NodeDef(id)
	nr := r.Nodes[id]
	if n == nil || nr == nil {
		return ""
	}
	switch n.Kind {
	case workflow.KindCompare:
		if w := r.NodeByKey(nr.Winner); w != nil && w.ID != id {
			return d.wfThreadOf(r, w.ID)
		}
	case workflow.KindHuman, workflow.KindAutopilot:
		for _, up := range r.Taken(id) {
			if t := d.wfThreadOf(r, up); t != "" {
				return t
			}
		}
		return ""
	}
	return nr.ThreadID
}

// nodeOutcome reads a finished stage: its final reply, and whether an agent in
// that turn failed.
func nodeOutcome(st *domain.ThreadState) workflow.Outcome {
	var texts []string
	for _, m := range finalTurnMessages(st) {
		if m.Author != "user" && strings.TrimSpace(m.Text) != "" {
			texts = append(texts, m.Text)
		}
	}
	var failedReasons []string
	for _, a := range st.Agents {
		if a.Status == contracts.AgentFailed {
			failedReasons = append(failedReasons, a.Reason)
		}
	}
	var note string
	if len(failedReasons) > 0 {
		note = "an agent failed"
		if reason := strings.TrimSpace(failedReasons[0]); reason != "" {
			note += ": " + reason
		}
	}
	report := strings.Join(texts, "\n\n")
	return workflow.Outcome{Failed: len(failedReasons) > 0, Note: note, Report: report, Vars: workflow.ParseVars(report),
		Winner: workflow.ParseWinner(report), Verdict: workflow.ParseVerdict(report)}
}

// wfOutcome reads a node whose turn has ended and records its output as an
// artifact before the machine hears of the stage, so a stage that completes
// always has one. A stage that left nothing behind (an empty reply and no file
// changes) fails with a note, and nothing downstream receives it.
func (d *Dispatcher) wfOutcome(ctx context.Context, r *workflow.Run, n *workflow.Node, st *domain.ThreadState) workflow.Outcome {
	if d.artifacts == nil {
		return workflow.Outcome{Failed: true, Note: "artifacts are unavailable"}
	}
	out := nodeOutcome(st)
	kind, ok := wfArtifactKind(n.Kind)
	if !ok {
		return workflow.Outcome{Failed: true, Note: fmt.Sprintf("a %s node produces no output", n.Kind)}
	}
	agentID, role := replyAgent(st)
	a := artifact.Artifact{
		Kind: kind, Node: n.Key, Title: wfLabel(n), Author: "agent", AgentID: agentID, Role: role,
		ThreadID: string(st.ID), Turn: st.Turn, Runtimes: d.threadRuntimes(st), Body: wfBody(n.Kind, st, out.Report),
		Vars: out.Vars, Failed: out.Failed,
	}
	switch n.Kind {
	case workflow.KindReview:
		a.Verdict = out.Verdict
	case workflow.KindCompare:
		a.Winner = out.Winner
	}
	if wfChangesNode(n) && st.Worktree != nil {
		snap, err := worktree.Capture(ctx, d.stateWorkdir(st))
		switch {
		case err == nil:
			a.Changes = artifactChanges(snap)
		case !out.Failed:
			return workflow.Outcome{Failed: true, Note: fmt.Sprintf("could not read the checkout's changes: %v", err)}
		}
	}
	if !out.Failed && strings.TrimSpace(a.Body) == "" && (a.Changes == nil || len(a.Changes.Files) == 0) {
		return workflow.Outcome{Failed: true, Note: wfEmptyNote(n)}
	}
	inputs, err := d.artifacts.Delivered(r.ID, string(st.ID))
	if err != nil {
		return workflow.Outcome{Failed: true, Note: fmt.Sprintf("could not read what the stage was given: %v", err)}
	}
	a.Inputs = inputs
	rec, err := d.recordArtifact(ctx, r.ID, a)
	if err != nil {
		return workflow.Outcome{Failed: true, Note: fmt.Sprintf("could not record the stage's artifact: %v", err)}
	}
	out.Artifact, out.ArtifactHash = rec.ID, rec.Hash
	return out
}

// wfArtifactKind is the artifact kind a stage of this node kind produces.
func wfArtifactKind(k workflow.Kind) (artifact.Kind, bool) {
	switch k {
	case workflow.KindDesign:
		return artifact.KindDesign, true
	case workflow.KindPlan:
		return artifact.KindPlan, true
	case workflow.KindImplement:
		return artifact.KindImplement, true
	case workflow.KindReview:
		return artifact.KindReview, true
	case workflow.KindCompare:
		return artifact.KindCompare, true
	}
	return "", false
}

// wfBody is what a stage hands on: the design or plan it kept in its thread,
// else its final reply.
func wfBody(k workflow.Kind, st *domain.ThreadState, report string) string {
	key := map[workflow.Kind]string{workflow.KindDesign: designContextKey, workflow.KindPlan: planContextKey}[k]
	if key != "" {
		if v := strings.TrimSpace(st.Shared[key]); v != "" {
			return v
		}
	}
	return report
}

// wfChangesNode reports whether a node's output is its checkout's changes: a
// build, and a merge, which brings the other candidates into its own branch.
func wfChangesNode(n *workflow.Node) bool {
	return n.Kind == workflow.KindImplement || (n.Kind == workflow.KindCompare && n.Mode == workflow.ModeMerge)
}

func wfEmptyNote(n *workflow.Node) string {
	if wfChangesNode(n) {
		return "the stage left no output: its reply is empty and its checkout has no changes"
	}
	return "the stage left no output: its reply is empty"
}

// wfRecordTask records the run's task, the prompt node's rendered text, which
// the first stages receive as their upstream. It is recorded once, on the thread
// of the first stage a run opens, since every artifact belongs to a thread; the
// stages after it receive the same record. It needs the run's id, so it runs
// after the run is saved.
func (d *Dispatcher) wfRecordTask(ctx context.Context, r *workflow.Run, threadID contracts.ThreadID) error {
	if d.artifacts == nil {
		return errors.New("artifacts are unavailable")
	}
	var p *workflow.Node
	for i := range r.Def.Nodes {
		if r.Def.Nodes[i].Kind == workflow.KindPrompt {
			p = &r.Def.Nodes[i]
			break
		}
	}
	if p == nil || r.Nodes[p.ID] == nil || r.Nodes[p.ID].Artifact != "" {
		return nil
	}
	// A crash between recording the task and saving the run leaves the run
	// without the prompt's artifact; reuse the task already in the ledger.
	led, err := d.artifacts.List(r.ID)
	if err != nil {
		return err
	}
	for _, existing := range led.Artifacts {
		if existing.Kind == artifact.KindTask && existing.Node == p.Key {
			r.Nodes[p.ID].Artifact, r.Nodes[p.ID].ArtifactHash = existing.ID, existing.Hash
			return nil
		}
	}
	a, err := d.recordArtifact(ctx, r.ID, artifact.Artifact{
		Kind: artifact.KindTask, Node: p.Key, Title: wfLabel(p), Author: "user", ThreadID: string(threadID), Body: wfPrompt(r),
	})
	if err != nil {
		return err
	}
	r.Nodes[p.ID].Artifact, r.Nodes[p.ID].ArtifactHash = a.ID, a.Hash
	return nil
}

// wfBackfill gives an active run saved before artifacts were recorded the
// artifacts its completed stages already produced, so downstream turns keep
// their context. It is idempotent: nodes whose artifact is set are skipped.
func (d *Dispatcher) wfBackfill(ctx context.Context, r *workflow.Run) error {
	if d.artifacts == nil {
		return errors.New("artifacts are unavailable")
	}
	if r.Status != workflow.RunActive {
		return nil
	}
	for i := range r.Def.Nodes {
		p := &r.Def.Nodes[i]
		if p.Kind != workflow.KindPrompt {
			continue
		}
		if nr := r.Nodes[p.ID]; nr != nil && nr.Artifact == "" {
			tid := contracts.ThreadID(r.ThreadID)
			for j := range r.Def.Nodes {
				if other := &r.Def.Nodes[j]; other.Kind != workflow.KindPrompt && other.Kind != workflow.KindHuman {
					if onr := r.Nodes[other.ID]; onr != nil && onr.ThreadID != "" {
						tid = contracts.ThreadID(onr.ThreadID)
						break
					}
				}
			}
			if err := d.wfRecordTask(ctx, r, tid); err != nil {
				return err
			}
		}
	}
	for i := range r.Def.Nodes {
		n := &r.Def.Nodes[i]
		nr := r.Nodes[n.ID]
		if n.Kind == workflow.KindPrompt || n.Kind == workflow.KindHuman || nr == nil || nr.Artifact != "" {
			continue
		}
		if nr.ThreadID == "" || (nr.Status != workflow.StatusDone && nr.Status != workflow.StatusWaiting) {
			continue
		}
		kind, ok := wfArtifactKind(n.Kind)
		if !ok {
			continue
		}
		var st *domain.ThreadState
		if s, err := d.engine.State(ctx, contracts.ThreadID(nr.ThreadID)); err == nil && s.Exists {
			st = s
		}
		body := nr.Report
		runtimes := n.Runtimes
		if st != nil {
			body = wfBody(n.Kind, st, body)
			runtimes = d.threadRuntimes(st)
		}
		a := artifact.Artifact{
			Kind: kind, Node: n.Key, Title: wfLabel(n), Author: "agent",
			ThreadID: nr.ThreadID, Turn: nr.Turn, Runtimes: runtimes,
			Body: body, Verdict: nr.Verdict, Winner: nr.Winner, Vars: nr.Vars,
		}
		if st != nil {
			a.AgentID, a.Role = replyAgent(st)
		}
		if wfChangesNode(n) && st != nil && st.Worktree != nil {
			if snap, err := worktree.Capture(ctx, d.stateWorkdir(st)); err == nil {
				a.Changes = artifactChanges(snap)
			}
		}
		if inputs, err := d.artifacts.Delivered(r.ID, nr.ThreadID); err == nil {
			a.Inputs = inputs
		}
		rec, err := d.recordArtifact(ctx, r.ID, a)
		if err != nil {
			return fmt.Errorf("could not backfill the artifact of %s: %w", wfLabel(n), err)
		}
		nr.Artifact, nr.ArtifactHash = rec.ID, rec.Hash
	}
	led, err := d.artifacts.List(r.ID)
	if err != nil {
		return err
	}
	for i := range r.Def.Nodes {
		n := &r.Def.Nodes[i]
		nr := r.Nodes[n.ID]
		if n.Kind != workflow.KindHuman || nr == nil || nr.Decision != "" || nr.Status != workflow.StatusDone {
			continue
		}
		// A crash can leave a backfilled decision in the ledger before the run
		// was saved: reuse the record already there instead of appending another.
		var existing *artifact.Artifact
		for j := range led.Artifacts {
			if a := &led.Artifacts[j]; a.Kind == artifact.KindDecision && a.Node == n.Key {
				existing = a
			}
		}
		if existing != nil {
			nr.Decision, nr.DecisionHash = existing.ID, existing.Hash
			continue
		}
		body := strings.TrimSpace(nr.Note)
		if body == "" {
			body = "approved by a human"
		}
		a := artifact.Artifact{
			Kind: artifact.KindDecision, Node: n.Key, Title: "Decision: " + wfLabel(n),
			Author: "user", Body: body, Inputs: wfLookingAt(r, n.ID),
		}
		if tid := d.wfThreadOf(r, n.ID); tid != "" {
			if st, err := d.engine.State(ctx, contracts.ThreadID(tid)); err == nil {
				a.ThreadID, a.Turn = tid, st.Turn
			}
		}
		rec, err := d.recordArtifact(ctx, r.ID, a)
		if err != nil {
			return fmt.Errorf("could not backfill the artifact of %s: %w", wfLabel(n), err)
		}
		nr.Decision, nr.DecisionHash = rec.ID, rec.Hash
	}
	return nil
}

// wfRecordDecision records a human's decision at node id: what was done, its
// text, and the artifacts the person was looking at. It is recorded on the thread
// of the stage being decided, so it has one. A gate fed by the task alone has no
// stage thread yet, and its decision is refused rather than left unlinked.
func (d *Dispatcher) wfRecordDecision(ctx context.Context, r *workflow.Run, id string, dec workflow.Decision) (artifact.Artifact, error) {
	if d.artifacts == nil {
		return artifact.Artifact{}, errors.New("artifacts are unavailable")
	}
	n := r.NodeDef(id)
	tid := d.wfThreadOf(r, id)
	if tid == "" {
		return artifact.Artifact{}, fmt.Errorf("%q has no stage before it, so its decision has no thread to be recorded on; decide it after a stage", wfLabel(n))
	}
	st, err := d.engine.State(ctx, contracts.ThreadID(tid))
	if err != nil {
		return artifact.Artifact{}, err
	}
	return d.recordArtifact(ctx, r.ID, artifact.Artifact{
		Kind: artifact.KindDecision, Node: n.Key, Title: "Decision: " + wfLabel(n), Author: "user",
		ThreadID: tid, Turn: st.Turn, Body: strings.TrimSpace(string(dec.Action) + "\n\n" + dec.Text), Inputs: wfLookingAt(r, id),
	})
}

// replyAgent is the agent that wrote a finished turn's reply: the last agent to
// speak after the user's message. Its id and role come from the thread.
func replyAgent(st *domain.ThreadState) (string, string) {
	msgs := finalTurnMessages(st)
	for i := len(msgs) - 1; i >= 0; i-- {
		if a, ok := st.Agents[contracts.AgentID(msgs[i].Author)]; ok {
			return string(a.ID), string(a.Role)
		}
	}
	return "", ""
}

// wfTitle names a node's thread after its label, or the task when unlabeled.
func wfTitle(r *workflow.Run, n *workflow.Node) string {
	prefix := map[workflow.Kind]string{
		workflow.KindDesign: "Design: ", workflow.KindPlan: "Plan: ", workflow.KindImplement: "Build: ",
		workflow.KindReview: "Review: ", workflow.KindCompare: "Compare: ",
	}[n.Kind]
	label := strings.TrimSpace(n.Label)
	if label == "" {
		label = clipText(r.Task, 60)
	}
	return prefix + label
}

// wfTitleRunes is how much of a task names its run's thread.
const wfTitleRunes = 60

// wfThreadTitle names a run's thread by the first line of its task.
func wfThreadTitle(task string) string {
	line, _, _ := strings.Cut(task, "\n")
	title := strings.Join(strings.Fields(line), " ")
	if r := []rune(title); len(r) > wfTitleRunes {
		title = strings.TrimSpace(string(r[:wfTitleRunes])) + "…"
	}
	if title == "" {
		return "Workflow run"
	}
	return title
}

// WorkflowStart is how a run begins: what it runs, and the thread that shows it.
type WorkflowStart struct {
	Def    workflow.Workflow
	Task   string
	Inputs map[string]string
	// ThreadID is the thread the run was started from, such as the composer
	// it was sent in. The run then takes that thread's project.
	ThreadID string
	// ProjectID and General place a run that names no thread.
	ProjectID string
	General   bool
}

// WorkflowBegin starts a run and drives it until it needs a human or finishes.
// The run is saved before its first turn starts. It shows on one thread: the
// one it was started from, or a new thread in its project.
func (d *Dispatcher) WorkflowBegin(ctx context.Context, start WorkflowStart) (*workflow.Run, error) {
	if d.workflows == nil {
		return nil, errors.New("workflows are unavailable")
	}
	if d.artifacts == nil {
		return nil, errors.New("artifacts are unavailable")
	}
	projectID, general := start.ProjectID, start.General
	threadID := contracts.ThreadID(start.ThreadID)
	if threadID != "" {
		st, err := d.engine.State(ctx, threadID)
		if err != nil {
			return nil, err
		}
		if !st.Exists {
			return nil, fmt.Errorf("thread %q is gone", threadID)
		}
		projectID, general = st.ProjectID, st.General
	}
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	// The run is named before it is stored, so the thread can be told about
	// it first: a thread pointing at a missing run shows an error, where a
	// stored run nothing started would wait forever.
	r, err := workflow.NewRun(start.Def, d.workflows.NewRunID(), projectID, general, start.Task, start.Inputs, time.Now())
	if err != nil {
		return nil, err
	}
	if err := d.wfShow(ctx, threadID, r); err != nil {
		return nil, err
	}
	if err := d.workflows.SaveRun(r); err != nil {
		return nil, err
	}
	if d.wf.runs == nil {
		d.wf.runs = map[string]*workflow.Run{}
	}
	d.wf.runs[r.ID] = r
	d.wfDrain(ctx, r, workflow.Start(r))
	d.wfPersist(r)
	return wfCopy(r), nil
}

// wfShow puts a run on the thread that shows it. A run that names no thread
// gets a new one in its project, as its first stage does. A thread still
// called New thread takes the task as its title. The caller holds wf.mu.
func (d *Dispatcher) wfShow(ctx context.Context, id contracts.ThreadID, r *workflow.Run) error {
	cmds := []contracts.Command{{Type: contracts.CmdWorkflowRunSet, WorkflowRun: r.ID}}
	if id == "" {
		id = d.newThreadID()
		err := d.engine.Dispatch(ctx, contracts.Command{
			ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: id,
			Title: wfThreadTitle(r.Task), ProjectID: r.ProjectID, General: r.General, Owner: contracts.ThreadOwnerUser,
		})
		if err != nil {
			return err
		}
	} else if st, err := d.engine.State(ctx, id); err != nil {
		return err
	} else if st.Title == contracts.DefaultThreadTitle {
		cmds = append(cmds, contracts.Command{Type: contracts.CmdThreadRename, Title: wfThreadTitle(r.Task)})
	}
	r.ThreadID = string(id)
	return d.wfDispatchAll(ctx, id, cmds...)
}

// wfActiveRuns lists the runs in flight, newest first. They are the runner's
// own copies, so the store is not read. Empty when the runner is not holding
// them, which is the caller's cue to fall back to the store.
func (d *Dispatcher) wfActiveRuns() []*workflow.Run {
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	out := make([]*workflow.Run, 0, len(d.wf.runs))
	for _, r := range d.wf.runs {
		out = append(out, wfCopy(r))
	}
	slices.SortFunc(out, func(a, b *workflow.Run) int { return b.StartedAt.Compare(a.StartedAt) })
	return out
}

// WorkflowDecide applies a human's answer to a paused node and drives the run on.
func (d *Dispatcher) WorkflowDecide(ctx context.Context, runID, nodeID string, dec workflow.Decision) (*workflow.Run, error) {
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	r, err := d.wfRunOf(runID)
	if err != nil {
		return nil, err
	}
	// Validate on a copy first: a refused decision leaves no record and no
	// backfill, and a finished run's legacy gates are not backfilled again.
	if _, err := workflow.Decide(wfCopy(r), nodeID, dec); err != nil {
		return nil, err
	}
	if err := d.wfBackfill(ctx, r); err != nil {
		return nil, err
	}
	if wfRecorded(dec.Action) {
		a, err := d.wfRecordDecision(ctx, r, nodeID, dec)
		if err != nil {
			return nil, err
		}
		dec.Artifact, dec.ArtifactHash = a.ID, a.Hash
	}
	acts, err := workflow.Decide(r, nodeID, dec)
	if err != nil {
		return nil, err
	}
	d.wfDrain(ctx, r, acts)
	d.wfPersist(r)
	return wfCopy(r), nil
}

// WorkflowEdit replaces a running run's definition, so a step can be added or
// removed mid-run, and starts whatever the new graph makes ready.
func (d *Dispatcher) WorkflowEdit(ctx context.Context, runID string, def workflow.Workflow) (*workflow.Run, error) {
	d.wf.mu.Lock()
	defer d.wf.mu.Unlock()
	r, err := d.wfRunOf(runID)
	if err != nil {
		return nil, err
	}
	acts, err := workflow.Edit(r, def)
	if err != nil {
		return nil, err
	}
	d.wfDrain(ctx, r, acts)
	d.wfPersist(r)
	return wfCopy(r), nil
}

// wfRunOf returns a run the runner holds in memory, or loads it from the store.
// The caller holds wf.mu.
func (d *Dispatcher) wfRunOf(id string) (*workflow.Run, error) {
	if r := d.wf.runs[id]; r != nil {
		return r, nil
	}
	r, err := d.workflows.GetRun(id)
	if err != nil {
		return nil, err
	}
	if r.Status == workflow.RunActive {
		if d.wf.runs == nil {
			d.wf.runs = map[string]*workflow.Run{}
		}
		d.wf.runs[id] = r
	}
	return r, nil
}

// wfRecorded reports whether a human decision is recorded as an artifact. A
// retry sends the same stage again and decides nothing, so it leaves no record.
func wfRecorded(k workflow.DecisionKind) bool {
	return k == workflow.DecideApprove || k == workflow.DecideRevise || k == workflow.DecidePick
}

func wfBool(v bool) *bool { return &v }
