package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

// Orchestrator drives a user turn: it runs the team lead, executes whatever it
// dispatches, feeds the results back into shared context, and repeats until the
// lead stops dispatching or the pass budget runs out.
type Orchestrator struct {
	runner *Runner
	seq    atomic.Int64
}

// New returns an orchestrator backed by a runner.
func New(r *Runner) *Orchestrator { return &Orchestrator{runner: r} }

// safeName keeps a task name usable as part of an agent id and a log file name:
// the name comes from the model, so it may contain anything.
func safeName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "task"
	}
	if len(out) > 60 {
		out = out[:60]
	}
	return out
}

// toolTasks turns the tool calls posted for a thread into work items: notes
// fold into the shared notebook, peer messages forward through the mailbox, a
// lead's dispatch or spawn becomes a task, and a subagent's proposal pends
// until the lead decides it.
//
// `minted` lists dispatches already built for this pass (protocol dispatches)
// that join the returned set and act as resolution candidates a peer message
// can name; `claimed` adds further names the surrounding batch has already
// taken. Wave bookkeeping — status, results, dependency resolution — is
// name-keyed, so names stay unique across the whole pass batch.
func (o *Orchestrator) toolTasks(ctx context.Context, threadID contracts.ThreadID, orchID contracts.AgentID, minted []contracts.DispatchTask, claimed map[string]bool) []contracts.DispatchTask {
	tasks := append([]contracts.DispatchTask(nil), minted...)
	names := map[string]bool{}
	for name := range claimed {
		names[name] = true
	}
	// Agent ids of babysitter dispatches whose pairing resolves after the loop,
	// once every batch name is final: the protocol dispatches minted above plus
	// every dispatch this drain adds. Validation is keyed by id rather than
	// slice position, so a task appended later in the drain cannot shift which
	// task is checked.
	var babysitters []contracts.AgentID
	for _, t := range minted {
		names[t.Name] = true
		if t.Role == contracts.RoleBabysitter {
			babysitters = append(babysitters, t.AgentID)
		}
	}
	used := o.threadNameSet(ctx, threadID)
	taken := func(name string) bool { return used[name] || names[name] }
	seen := map[string]bool{}
	for i, call := range o.runner.DrainTools(threadID) {
		// A command can arrive twice when an agent executes it and also prints
		// the command text. The parser posts the printed form; ignore the echo.
		key := toolCallKey(call)
		if seen[key] {
			continue
		}
		seen[key] = true
		// The tool queue is thread-wide, so a pass may drain a call its peer
		// lead issued while both ran. A lead's call is owned by that lead.
		owner := orchID
		if isLeadID(call.AgentID) {
			owner = call.AgentID
		}
		// A babysitter dispatch's pairing is resolved only once the whole
		// drain has minted its names, so it is validated and canonicalized
		// after the loop (resolveBabysitPairings); until then the task
		// carries the ref as dispatched.
		deferBabysit := func(task contracts.DispatchTask) {
			if task.Role == contracts.RoleBabysitter {
				babysitters = append(babysitters, task.AgentID)
			}
		}
		// An empty agent id arrives from printed lines only after the lead's
		// id was stamped on, and from curls outside an agent session, which
		// have always been lead-equivalent; both count as the lead here.
		// This is an honesty gate, not a security boundary: the tool endpoint
		// authenticates a shared daemon token, so any process holding it —
		// including a subagent's harness — could self-attest the lead's id.
		// It confines well-meaning agents, like the rest of the endpoint's
		// surface already does.
		fromLead := call.AgentID == "" || isLeadID(call.AgentID)
		switch call.Kind {
		case toolbox.KindNote, toolbox.KindProgress, toolbox.KindDone:
			if strings.TrimSpace(call.Text) != "" {
				o.runner.notebookFor(threadID).Append(notesKey, call.Text, string(call.AgentID))
			}

		case toolbox.KindLearn:
			if text := strings.TrimSpace(call.Text); text != "" && o.runner.inherited != nil {
				_ = o.runner.inherited.Record(text)
				o.runner.auditLog("context.learn", map[string]any{"agentId": string(call.AgentID), "text": text})
			}

		case toolbox.KindImprove:
			// A real `tool improve` is answered at once by the HTTP endpoint; this
			// catches the printed form, which a harness may emit instead of running
			// the command.
			if text := strings.TrimSpace(call.Text); text != "" && o.runner.inherited != nil {
				_ = o.runner.inherited.SuggestImprovement(text)
				o.runner.auditLog("context.improve", map[string]any{"agentId": string(call.AgentID), "text": text})
			}

		case toolbox.KindMessage:
			// A rejection (peer mailbox off, unknown recipient) is already
			// audited inside PostMessage; there is no task to make of it. The
			// tasks minted so far — the seeds plus anything built earlier in
			// this drain — act as resolution candidates, so a lead can
			// dispatch an agent and then message it while the agent still
			// waits on dependencies.
			if err := o.runner.postMessage(ctx, threadID, call.AgentID, call.To, call.Text, tasks); err != nil {
				// The turn survives a rejected message, but the sender — and
				// the model behind it — must see why, or it will assume the
				// message arrived.
				line := "tool message failed: " + err.Error()
				_ = o.runner.logs.Append(threadID, contracts.LogEntry{AgentID: call.AgentID, Kind: contracts.LogError, Text: line, At: o.runner.clock()})
				o.runner.publishOutput(threadID, call.AgentID, contracts.LogError, line)
			}

		case toolbox.KindDispatch, toolbox.KindSpawn:
			if fromLead {
				// The lead is the approver, so its own spawn is simply a
				// dispatch. A disabled role is refused here, with the reason
				// in the lead's log, rather than recorded as a failed agent.
				role := call.Role
				if role == "" {
					role = contracts.RoleExecutor
				}
				if !o.runner.roleUsable(role) {
					o.refuseDispatch(threadID, call.AgentID, fmt.Sprintf("dispatch refused: role %q is disabled or unknown", role))
					continue
				}
				// A wildcard agent is defined by its brief alone; without one
				// there is nothing to run.
				if role == contracts.RoleWildcard && strings.TrimSpace(call.Brief) == "" {
					o.refuseDispatch(threadID, call.AgentID, "dispatch refused: role \"wildcard\" needs --brief")
					continue
				}
				if task, ok := o.dispatchTask(owner, call, taken, func(n string) bool { return names[n] }); ok {
					names[task.Name] = true
					deferBabysit(task)
					tasks = append(tasks, task)
				}
				continue
			}
			o.recordSpawnRequest(threadID, call, i)

		case toolbox.KindApprove, toolbox.KindReject:
			if !fromLead {
				o.runner.auditLog("spawn.decision-ignored", map[string]any{
					"threadId": string(threadID), "agentId": string(call.AgentID), "kind": string(call.Kind),
				})
				continue
			}
			o.decideSpawnRequest(threadID, call, &tasks, names)

		case toolbox.KindRevive:
			// Revive is a lead's tool like dispatch: a subagent cannot
			// re-dispatch a teammate under the lead's name, and the refusal
			// lands in the caller's log so its model stops assuming it ran.
			if !fromLead {
				line := "tool revive refused: only the team lead can revive a subagent"
				_ = o.runner.logs.Append(threadID, contracts.LogEntry{AgentID: call.AgentID, Kind: contracts.LogError, Text: line, At: o.runner.clock()})
				o.runner.publishOutput(threadID, call.AgentID, contracts.LogError, line)
				continue
			}
			if task, ok := o.reviveTask(ctx, threadID, owner, call); ok {
				names[task.Name] = true
				tasks = append(tasks, task)
			}

		case toolbox.KindInbox:
			// A printed inbox line cannot read mid-run: only the executed
			// tool answers at once, and a printed line is never executed.
			// Say so in the caller's log, like the message and revive
			// refusals, or the agent waits forever for an answer it
			// believes it already read.
			line := "tool inbox refused: printed 'tool inbox' lines are ignored; run \"$AT_TOOL\" tool inbox from your shell — a printed line cannot read mid-run"
			_ = o.runner.logs.Append(threadID, contracts.LogEntry{AgentID: call.AgentID, Kind: contracts.LogError, Text: line, At: o.runner.clock()})
			o.runner.publishOutput(threadID, call.AgentID, contracts.LogError, line)

		case KindThreadRelaunch:
			// A refused relaunch reaches the caller as tool error text, like a
			// rejected peer message: the turn survives, the model learns why.
			// A relaunch's successful receipt is logged by RelaunchThread.
			if err := o.runner.RelaunchThread(ctx, threadID, call.AgentID, call); err != nil {
				line := "tool thread-relaunch failed: " + err.Error()
				_ = o.runner.logs.Append(threadID, contracts.LogEntry{AgentID: call.AgentID, Kind: contracts.LogError, Text: line, At: o.runner.clock()})
				o.runner.publishOutput(threadID, call.AgentID, contracts.LogError, line)
			}

		case KindThreadResults:
			text, err := o.runner.ThreadResults(ctx, threadID, call.AgentID, call)
			kind, label := contracts.LogTool, text
			if err != nil {
				kind, label = contracts.LogError, "tool thread-results failed: "+err.Error()
			}
			_ = o.runner.logs.Append(threadID, contracts.LogEntry{AgentID: call.AgentID, Kind: kind, Text: label, At: o.runner.clock()})
			o.runner.publishOutput(threadID, call.AgentID, kind, label)
		}
	}
	tasks = o.resolveBabysitPairings(ctx, threadID, orchID, tasks, babysitters)
	return tasks
}

// resolveBabysitPairings canonicalizes each babysitter dispatch in the batch
// to the final roster name of its paired executor and drops the ones that
// cannot pair. The batch is the protocol dispatches minted for this pass plus
// every task the drain built; a ref resolves against it by name or agent id
// first, then against the thread roster, so a babysitter may watch an executor
// dispatched in an earlier pass. The canonical name is what DispatchTask.Babysit
// records, and the name every downstream consumer (projector, prompt pairing)
// resolves against. A babysitter with an empty ref, or one whose ref names
// nobody, is refused in the lead's log and mints no task: it must not run
// silently unpaired, and must not enable the mailbox on its behalf. Executor
// tasks are unaffected either way.
//
// Protocol dispatches are seeded by agent id like every dispatch the drain
// builds, so a protocol babysitter gets the same validation; nothing assumes
// its minted name makes it a no-op. Tasks carried in from the pre-pass drain
// are not re-resolved here — the drain that minted them already did.
func (o *Orchestrator) resolveBabysitPairings(ctx context.Context, threadID contracts.ThreadID, orchID contracts.AgentID, tasks []contracts.DispatchTask, babysitters []contracts.AgentID) []contracts.DispatchTask {
	if len(babysitters) == 0 {
		return tasks
	}
	byName := make(map[string]int, len(tasks))
	byID := make(map[contracts.AgentID]int, len(tasks))
	for i, t := range tasks {
		byName[t.Name] = i
		byID[t.AgentID] = i
	}
	st, _ := o.runner.engine.State(ctx, threadID)
	refuse := map[int]bool{}
	// claimed records the canonical ref each accepted babysitter pairs with:
	// one executor, one babysitter. A second claim on the same executor is
	// refused visibly rather than silently colliding on the prompt roster.
	claimed := map[string]bool{}
	for _, id := range babysitters {
		idx, ok := byID[id]
		if !ok {
			continue
		}
		t := tasks[idx]
		ref := strings.TrimSpace(t.Babysit)
		if ref == "" {
			o.refuseDispatch(threadID, orchID, fmt.Sprintf("dispatch refused: role \"babysitter\" (%s) needs --babysit <executor-name>: a babysitter without a pair watches nothing", t.Name))
			refuse[idx] = true
			continue
		}
		canonical := ""
		if j, ok := byName[ref]; ok && j != idx {
			canonical = tasks[j].Name
		} else if j, ok := byID[contracts.AgentID(ref)]; ok && j != idx {
			canonical = tasks[j].Name
		} else if st != nil {
			if a, ok := st.Agents[contracts.AgentID(ref)]; ok && a.ID != t.AgentID {
				canonical = a.Name
				if canonical == "" {
					canonical = string(a.ID)
				}
			} else {
				for _, sid := range st.AgentOrder {
					if sid == t.AgentID {
						continue
					}
					if a, ok := st.Agents[sid]; ok && a.Name != "" && a.Name == ref {
						canonical = a.Name
						break
					}
				}
			}
		}
		if canonical == "" {
			o.refuseDispatch(threadID, orchID, fmt.Sprintf("dispatch refused: babysitter %s pairs with %q, but no agent with that name or id is in this batch or on this thread; name the executor first (dispatch it with --name)", t.Name, ref))
			refuse[idx] = true
			continue
		}
		tasks[idx].Babysit = canonical
		if claimed[canonical] {
			o.refuseDispatch(threadID, orchID, fmt.Sprintf("dispatch refused: babysitter %s also pairs with %s, which already has a babysitter; one executor, one babysitter", t.Name, canonical))
			refuse[idx] = true
			continue
		}
		claimed[canonical] = true
	}
	if len(refuse) == 0 {
		return tasks
	}
	kept := tasks[:0]
	for i, t := range tasks {
		if !refuse[i] {
			kept = append(kept, t)
		}
	}
	return kept
}

// refuseDispatch tells the lead, in its own log, why a dispatch did not run, so
// it does not assume the work started.
func (o *Orchestrator) refuseDispatch(threadID contracts.ThreadID, agentID contracts.AgentID, line string) {
	_ = o.runner.logs.Append(threadID, contracts.LogEntry{AgentID: agentID, Kind: contracts.LogError, Text: line, At: o.runner.clock()})
	o.runner.publishOutput(threadID, agentID, contracts.LogError, line)
}

// dispatchTask converts one lead dispatch or spawn call into a task, skipping
// empty ones. An unnamed dispatch gets a docker-style name that `taken` reports
// as unused; a named one keeps the lead's name, which dependencies refer to. A
// name the batch already holds gets a numeric suffix: wave bookkeeping is
// keyed by name, so two tasks under one name would read as one. Babysit is
// carried verbatim here: its ref is canonicalized to the final executor name
// by resolveBabysitPairings once the whole drain has minted its names.
func (o *Orchestrator) dispatchTask(parentID contracts.AgentID, call toolbox.Call, taken, inBatch func(string) bool) (contracts.DispatchTask, bool) {
	if strings.TrimSpace(call.Task) == "" {
		return contracts.DispatchTask{}, false
	}
	// Agent ids must be unique per dispatch: the same task name can be
	// dispatched again on a later pass.
	seq := o.seq.Add(1)
	name := strings.TrimSpace(call.Name)
	if name == "" {
		name = generateAgentName(fmt.Sprintf("agent-%d", seq), taken)
	} else {
		base := safeName(name)
		name = base
		for i := 2; inBatch(name); i++ {
			name = fmt.Sprintf("%s-%d", base, i)
		}
	}
	role := call.Role
	if role == "" {
		role = contracts.RoleExecutor
	}
	id := fmt.Sprintf("agent-%s-%d", name, seq)
	task := contracts.DispatchTask{
		AgentID:       contracts.AgentID(id),
		ParentAgentID: parentID,
		Name:          name,
		Role:          role,
		Task:          call.Task,
		Brief:         call.Brief,
		Harness:       contracts.Harness(call.Harness),
		Model:         call.Model,
		Pipeline:      contracts.PipelineID(call.Lane),
		DependsOn:     call.DependsOn,
		Babysit:       call.Babysit,
	}
	return task, true
}

// recordSpawnRequest parks a subagent's dispatch or spawn call as a pending
// request the thread's lead must decide. Requests for further orchestrators,
// for unknown roles, or without a task are refused outright rather than left
// for the lead to reject.
func (o *Orchestrator) recordSpawnRequest(threadID contracts.ThreadID, call toolbox.Call, i int) {
	role := call.Role
	if role == "" {
		role = contracts.RoleExecutor
	}
	kindWord := "spawn request"
	if call.Kind == toolbox.KindDispatch {
		kindWord = "dispatch request"
	}
	refuse := func(reason string) {
		o.runner.notebookFor(threadID).Append(notesKey, fmt.Sprintf("Refused %s from %s: %s", kindWord, call.AgentID, reason), "orchestrator")
		o.runner.auditLog("spawn.refused", map[string]any{
			"threadId": string(threadID), "requester": string(call.AgentID),
			"role": string(role), "reason": reason,
		})
	}
	switch {
	case strings.TrimSpace(call.Task) == "":
		refuse("it has no task")
		return
	case role == contracts.RoleOrchestrator:
		refuse("only the team lead may orchestrate")
		return
	case role == contracts.RoleWildcard:
		refuse("only the team lead may define wildcard agents")
		return
	case role == contracts.RoleBabysitter:
		refuse("only the team lead may dispatch a babysitter: pairing is lead-dispatch only")
		return
	}
	if _, known := o.runner.roles.Get(role); !known {
		refuse(fmt.Sprintf("unknown role %q", role))
		return
	}
	if !o.runner.roleUsable(role) {
		refuse(fmt.Sprintf("role %q is disabled", role))
		return
	}
	name := strings.TrimSpace(call.Name)
	if name == "" {
		name = fmt.Sprintf("task-%d-%d", time.Now().UnixNano(), i)
	}
	name = safeName(name)
	if o.runner.spawns.add(threadID, spawnRequest{
		RequesterID: call.AgentID,
		Name:        name,
		Role:        role,
		Task:        call.Task,
		Harness:     call.Harness,
		Model:       call.Model,
		Lane:        call.Lane,
		DependsOn:   call.DependsOn,
	}) {
		o.runner.auditLog("spawn.requested", map[string]any{
			"threadId": string(threadID), "requester": string(call.AgentID),
			"name": name, "role": string(role), "task": call.Task,
		})
	} else {
		// An identical request is already pending — usually a command that was
		// both executed and printed. Dropping it is right, but the other
		// swallowed-request paths leave a trail, so this one does too.
		o.runner.auditLog("spawn.duplicate", map[string]any{
			"threadId": string(threadID), "requester": string(call.AgentID), "name": name,
		})
	}
}

// decideSpawnRequest applies the lead's approve or reject call to the matching
// pending request. An approval converts the request into a task parented on the
// requester, preserving everything the proposal asked for.
func (o *Orchestrator) decideSpawnRequest(threadID contracts.ThreadID, call toolbox.Call, tasks *[]contracts.DispatchTask, names map[string]bool) {
	var req spawnRequest
	var ok bool
	// Approve selects by the same safe names the pending section shows; the
	// empty case must not fall through to safeName's "task" default.
	if trimmed := strings.TrimSpace(call.Name); trimmed != "" {
		req, ok = o.runner.spawns.take(threadID, safeName(trimmed))
	}
	if !ok {
		o.runner.notebookFor(threadID).Append(notesKey, fmt.Sprintf("No pending spawn request named %q.", strings.TrimSpace(call.Name)), "orchestrator")
		o.runner.auditLog("spawn.unknown", map[string]any{"threadId": string(threadID), "name": call.Name})
		return
	}
	if call.Kind == toolbox.KindReject {
		o.runner.notebookFor(threadID).Append(notesKey, fmt.Sprintf("Rejected spawn request %q from %s.", req.Name, req.RequesterID), "orchestrator")
		o.runner.auditLog("spawn.rejected", map[string]any{
			"threadId": string(threadID), "name": req.Name, "requester": string(req.RequesterID),
		})
		return
	}
	// Two requests approved in one drain would collide in the name-keyed wave
	// bookkeeping, so suffix rather than duplicate.
	name := req.Name
	for i := 2; names[name]; i++ {
		name = fmt.Sprintf("%s-%d", req.Name, i)
	}
	names[name] = true
	id := fmt.Sprintf("agent-%s-%d", name, o.seq.Add(1))
	*tasks = append(*tasks, contracts.DispatchTask{
		AgentID:       contracts.AgentID(id),
		ParentAgentID: req.RequesterID,
		Name:          name,
		Role:          req.Role,
		Task:          req.Task,
		Harness:       contracts.Harness(req.Harness),
		Model:         req.Model,
		Pipeline:      contracts.PipelineID(req.Lane),
		DependsOn:     req.DependsOn,
	})
	o.runner.auditLog("spawn.approved", map[string]any{
		"threadId": string(threadID), "name": name,
		"requester": string(req.RequesterID), "agentId": id,
	})
}

// toolCallKey identifies a call for deduplication within one pass. The caller
// counts, so two agents issuing the same command in one pass are never each
// other's echo — an echo and the real call from the same harness session
// carry the same caller. Babysit counts, so two dispatches that differ only
// in their pairing are distinct work. The target thread counts, so two
// relaunches of different threads with the same prompt are not each other's
// echo.
func toolCallKey(call toolbox.Call) string {
	return strings.Join([]string{
		string(call.Kind), string(call.AgentID), call.Name, call.Task, call.Brief, call.Text, call.Harness,
		call.Model, call.Lane, call.To, call.Thread, call.Babysit, strings.Join(call.DependsOn, ","),
	}, "\x00")
}

// renderPendingSpawns formats a thread's pending spawn requests for the lead's
// pass prompt, keyed by the name approve/reject select on.
func renderPendingSpawns(state *domain.ThreadState, reqs []spawnRequest) string {
	if len(reqs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Pending spawn requests\n")
	b.WriteString("A subagent proposed spawning another agent. Nothing runs until you decide:\n")
	for _, req := range reqs {
		requester := string(req.RequesterID)
		if a, ok := state.Agents[req.RequesterID]; ok && a.Name != "" {
			requester = a.Name
		}
		fmt.Fprintf(&b, "- %s — from %s (%s): %s — %q\n", req.Name, requester, req.RequesterID, req.Role, req.Task)
	}
	b.WriteString("Run it with \"$AT_TOOL\" tool approve --name <name>, decline with \"$AT_TOOL\" tool reject --name <name>.\n")
	b.WriteString("Requests left undecided when this turn ends are dropped.")
	return b.String()
}

// drainPeerMessages empties the runtime inboxes one lead's pass should weigh
// into prompt lines. A lead's own messages arrive as direct lines; messages to
// subagents become relay lines so the lead can pass them on. Other leads'
// inboxes are left for their own passes. Draining keeps a prompt from repeating
// messages a previous pass already saw.
//
// An agent that has not started yet does not come through here: its inbox is
// drained straight into its prompt when it starts (runTask), so waiting agents
// hear from peers directly. A message to an agent that is *running* has no
// channel into a one-shot harness process — it waits here for the next pass and
// is relayed by the lead, by design.
func (o *Orchestrator) drainPeerMessages(state *domain.ThreadState, lead contracts.AgentID) string {
	if o.runner.Mailbox() == nil {
		return ""
	}
	var b strings.Builder
	for _, id := range state.AgentOrder {
		agent := state.Agents[id]
		// A pending agent has not started: its inbox is drained straight
		// into its first prompt when its work starts (teammateMessages in
		// runTask), so draining it here would steal that delivery. This
		// makes the skip local rather than relying on Dispatch and Run being
		// adjacent: Run ends every dispatched agent terminal before the next
		// pass, so no turn ends with a pending agent holding messages.
		if agent.Status == contracts.AgentPending {
			continue
		}
		if isLeadID(id) && id != lead {
			continue
		}
		for _, msg := range o.runner.Mailbox().Drain(state.ID, id) {
			// Parentage marks the team lead, and the roster can hold agents
			// dispatched without one, so leads are recognized by id.
			if isLeadID(id) {
				fmt.Fprintf(&b, "- from %s: %s\n", msg.From, msg.Body)
			} else {
				fmt.Fprintf(&b, "- for %s from %s: %s\n", agent.Name, msg.From, msg.Body)
			}
		}
	}
	return b.String()
}

// turn is one user turn as its lead team sees it.
type turn struct {
	threadID contracts.ThreadID
	leads    []contracts.AgentID
	role     contracts.Role
	message  string
	// images are the turn's attachments, handed to every lead's session.
	images []providers.ImageInput
	// mu orders the steps of concurrent lead passes that touch shared thread
	// state: picking agent names and registering dispatches.
	mu *sync.Mutex
	// final marks the closing round: leads read the finished work and report,
	// and nothing they print is dispatched.
	final bool
	// failed names the tasks the previous round's wave left failed, so the
	// leads retry or route around them instead of reporting them.
	failed []string
}

// RunTurn executes one user turn end to end. The thread's team of leads takes a
// pass each round, all at once: the council debates in rounds, and a round
// ends only when every lead's pass and the work it dispatched have finished.
// A peer's message reaches a lead at the start of its next pass, so it is
// weighed in the following round. The round loop repeats while work is
// dispatched, steering or a spawn decision is pending, or a lead has mail; it
// ends after the pass budget unless a steer is still pending, which earns one
// more round. With one lead this is the classic single-orchestrator loop.
func (o *Orchestrator) RunTurn(ctx context.Context, threadID contracts.ThreadID, userMessage string, images ...providers.ImageInput) (err error) {
	// An auto context-manager run started by this turn must finish before the
	// turn reports done, so none of its events land after the turn.
	defer o.runner.curator.wait(threadID)

	role, ok := o.runner.roles.Get(contracts.RoleOrchestrator)
	if !ok {
		return errors.New("orchestrator role is not registered")
	}
	state, err := o.runner.engine.State(ctx, threadID)
	if err != nil {
		return err
	}

	// Autopilot, when on, picks this turn's flow and model by setting the
	// thread's runtimes, so the turn shapes below need not know about it.
	o.runner.routeTurn(ctx, threadID, userMessage)
	defer o.runner.forgetMoves(threadID)
	if err := ctx.Err(); err != nil {
		return err
	}
	if state, err = o.runner.engine.State(ctx, threadID); err != nil {
		return err
	}

	// A design thread draws a design and changes nothing; see runDesignTurn.
	if state.Designing() {
		return o.runDesignTurn(ctx, threadID, userMessage, images, *state.DesignRuntime)
	}

	// A plan thread drafts a plan and changes nothing; see runPlanTurn.
	if state.Planning() {
		return o.runPlanTurn(ctx, threadID, userMessage, images, state.PlanRuntimes)
	}

	// A solo thread takes its own turn shape: one agent on the thread's solo
	// runtime works the request directly, with no orchestrator team behind it.
	if state.SoloRuntime != nil {
		return o.runSoloTurn(ctx, threadID, userMessage, images, *state.SoloRuntime)
	}

	// A thread that still carries its placeholder name is titled right away,
	// from the first prompt alone, off the turn so it cannot delay the reply.
	// The cycle's summary refines it once the turn lands. titleDone orders the
	// two generations so the summary-informed title is the one that stays.
	var titleDone chan struct{}
	if isDefaultTitle(state.Title) {
		titleDone = make(chan struct{})
		done := titleDone
		go func() {
			defer close(done)
			o.runner.generateTitle(context.Background(), threadID, role, userMessage, "")
		}()
	}

	t := turn{threadID: threadID, role: role, message: userMessage, images: images, leads: make([]contracts.AgentID, state.LeadCount()), mu: &sync.Mutex{}}
	seed := make([]contracts.DispatchTask, 0, len(t.leads))
	for i := range t.leads {
		t.leads[i] = leadAgentID(i)
		// Record the lead's resolved harness, per-lead override included, so the
		// agent is not listed as unknown.
		harness, _, _ := o.runner.leadRuntime(ctx, threadID, i, role)
		seed = append(seed, contracts.DispatchTask{
			AgentID: t.leads[i],
			Name:    leadName(i),
			Role:    contracts.RoleOrchestrator,
			Task:    userMessage,
			Harness: harness,
		})
	}
	if err := o.runner.Dispatch(ctx, threadID, seed); err != nil {
		return err
	}
	for _, id := range t.leads {
		o.runner.setStatus(ctx, threadID, id, contracts.AgentRunning, "")
	}

	// Whatever goes wrong mid-turn — failure, engine errors, or a stop landing
	// between passes — every lead owes the thread a terminal status.
	// setStatus detaches from the turn context so a cancelled turn can still
	// record it.
	defer func() {
		if err == nil {
			return
		}
		finishCtx := context.WithoutCancel(ctx)
		for _, id := range t.leads {
			if ctx.Err() != nil {
				o.runner.setStatus(finishCtx, threadID, id, contracts.AgentCancelled, "turn stopped")
			} else {
				o.runner.setStatus(finishCtx, threadID, id, contracts.AgentFailed, err.Error())
			}
		}
	}()

	// Pending spawn requests never outlive their turn, whatever the exit path.
	defer o.runner.spawns.clear(threadID)
	// Nor do tool calls: a last-wave subagent's spawn request, or anything the
	// closing pass printed, would otherwise be adopted by the next turn.
	defer func() { o.runner.DrainTools(threadID) }()
	// Subagents judge their slice against this turn's request, not whatever
	// message the user sent last.
	o.runner.setTurnRequest(threadID, userMessage)
	defer o.runner.clearTurnRequest(threadID)

	// Each lead keeps the last non-empty thing it said, so a later quiet pass
	// does not erase an earlier report.
	leadTexts := make([]string, len(t.leads))
	var dispatched []contracts.DispatchTask
	rounds, lastDispatched := 0, false
	recovered := false
	for pass := 0; ; pass++ {
		// Steering that arrives during the last budgeted pass earns one more
		// round: the user typed it into this turn, and a queued steer would
		// otherwise surface in an unrelated later turn. Each extra round needs
		// a new steer. A last wave that failed earns one recovery round too, so
		// the turn does not end on a failure no lead got to retry.
		if pass >= o.runner.maxPasses() && !o.runner.HasSteering(threadID) {
			if recovered || len(t.failed) == 0 {
				break
			}
			recovered = true
		}
		// Steering is drained once per round so every lead weighs it, not just
		// the first one to speak. Draining is the moment the pass takes it:
		// record that in the transcript so the client can retire its pending
		// style. Images steering carries join the turn's on the pass that
		// weighs them.
		entries := o.runner.DrainSteering(threadID)
		steering := make([]string, len(entries))
		consumed := make([]string, 0, len(entries))
		var steerImages []providers.ImageInput
		for i, entry := range entries {
			steering[i] = entry.Text
			steerImages = append(steerImages, entry.Images...)
			if entry.MessageID != "" {
				consumed = append(consumed, entry.MessageID)
			}
		}
		if len(steering) > 0 {
			if err := o.runner.engine.Dispatch(ctx, contracts.Command{
				ID:       o.runner.nextID(),
				Type:     contracts.CmdSteeringInjected,
				ThreadID: threadID,
				Injected: &contracts.SteeringInjected{Count: len(steering)},
			}); err != nil {
				return err
			}
		}
		if len(consumed) > 0 {
			if err := o.runner.engine.Dispatch(ctx, contracts.Command{
				ID:              o.runner.nextID(),
				Type:            contracts.CmdSteeringConsume,
				ThreadID:        threadID,
				SteeringConsume: &contracts.SteeringConsumed{MessageIDs: consumed},
			}); err != nil {
				return err
			}
		}
		passes, err := o.runLeadRound(ctx, t, pass, steering, steerImages)
		if err != nil {
			return err
		}
		var wave []contracts.DispatchTask
		rounds++
		for i, p := range passes {
			if strings.TrimSpace(p.text) != "" {
				leadTexts[i] = p.text
			}
			wave = append(wave, p.tasks...)
		}
		dispatched = append(dispatched, wave...)
		dispatchedThisRound := len(wave) > 0
		lastDispatched = dispatchedThisRound
		t.failed = o.retryable(ctx, threadID, wave)
		// A round that dispatched nothing still earns another round if the user
		// steered while it was running, a spawn request is still undecided, or
		// a peer is waiting on a lead's reply.
		if !dispatchedThisRound && !o.runner.HasSteering(threadID) &&
			len(o.runner.spawns.list(threadID)) == 0 && !o.leadsHaveMail(t) {
			break
		}
	}

	// A reviewer weighs the answers its threads drew once the team has settled.
	rechecked := o.runner.reviewsNeedRecheck(ctx, threadID)
	if err := o.runner.recheckReviews(ctx, threadID); err != nil {
		return err
	}

	// Work dispatched in the last round, or a re-check that just ran, has
	// results no lead has read. One closing pass reads them and writes the
	// report; whatever it prints is not dispatched.
	var closingErr error
	if lastDispatched || rechecked {
		closing := t
		closing.final = true
		passes, err := o.runLeadRound(ctx, closing, rounds, nil, nil)
		switch {
		case err != nil && ctx.Err() != nil:
			return err
		case err != nil:
			// The team's work is done and recorded. A closing report that
			// failed must not fail the turn with it: the leads' earlier
			// reports stand, and the note says what is missing.
			closingErr = err
		default:
			for i, p := range passes {
				if strings.TrimSpace(p.text) != "" {
					leadTexts[i] = p.text
				}
			}
		}
	}
	finalText := joinLeadTexts(leadTexts)
	if closingErr != nil {
		if strings.TrimSpace(finalText) != "" {
			finalText += "\n\n"
		}
		finalText += "Note: the closing report failed (" + closingErr.Error() + "); each task's result is in the shared notebook and its agent's log."
	}

	// Late peer messages have no next pass to land in. Drain once more so they
	// surface in the final summary instead of being lost.
	if state, err := o.runner.engine.State(ctx, threadID); err == nil {
		var late strings.Builder
		for _, id := range t.leads {
			late.WriteString(o.drainPeerMessages(state, id))
		}
		if lateText := late.String(); lateText != "" {
			if strings.TrimSpace(finalText) != "" {
				finalText += "\n\n"
			}
			finalText += "Peer messages received after the final pass:\n" + lateText
		}
	}

	// A harness that only printed its dispatch commands leaves no prose. Give the
	// user a concrete receipt instead of an empty final message.
	if strings.TrimSpace(finalText) == "" && len(dispatched) > 0 {
		names := make([]string, 0, len(dispatched))
		for _, t := range dispatched {
			if t.Name != "" {
				names = append(names, t.Name)
			}
		}
		if len(names) == 0 {
			finalText = fmt.Sprintf("Dispatched %d task(s).", len(dispatched))
		} else {
			finalText = fmt.Sprintf("Dispatched %d task(s): %s.", len(dispatched), strings.Join(names, ", "))
		}
	}

	if note := o.outcomeNote(ctx, threadID, dispatched); note != "" {
		if strings.TrimSpace(finalText) != "" {
			finalText += "\n\n"
		}
		finalText += note
	}

	// The turn's summary is recorded before the leads are marked terminal:
	// a terminal lead is the thread scheduler's "this turn is finished"
	// signal, and everything the turn left behind must be durable by then or
	// a dependent schedule compiles its results a beat too early.
	if o.runner.fluidUI() && strings.TrimSpace(finalText) != "" && !hasFluidBlock(finalText) {
		finalText = o.addFluidBlock(ctx, t, finalText)
	}
	if strings.TrimSpace(finalText) != "" {
		if err := o.runner.engine.Dispatch(ctx, contracts.Command{
			ID:       o.runner.nextID(),
			Type:     contracts.CmdMessageAppend,
			ThreadID: threadID,
			Message:  &contracts.MessageSent{MessageID: o.runner.nextID(), Author: "orchestrator", Text: finalText},
		}); err != nil {
			return err
		}
	}
	for _, id := range t.leads {
		o.runner.setStatus(ctx, threadID, id, contracts.AgentSucceeded, "")
	}
	o.runner.fileTurnCard(ctx, threadID, userMessage, finalText)

	// The first cycle names the thread twice: once from the prompt at the start
	// of the turn, and now again from the prompt plus what the team actually
	// did. The second pass waits for the first and overwrites it.
	if titleDone != nil {
		go func() {
			<-titleDone
			o.runner.generateTitle(context.Background(), threadID, role, userMessage, finalText)
		}()
	}
	return nil
}

// addFluidBlock asks the first lead for the ```fluid block a report owes when
// fluid UI is on and the report has none, and appends its reply. A failed ask
// keeps the report and says so, rather than failing a turn whose work is done.
func (o *Orchestrator) addFluidBlock(ctx context.Context, t turn, report string) string {
	harness, model, variant := o.runner.leadRuntime(ctx, t.threadID, 0, t.role)
	rt := contracts.LeadRuntime{Harness: harness, Model: model, Variant: variant}
	text, err := o.runner.runSession(ctx, t.threadID, t.leads[0], contracts.RoleOrchestrator, "orchestrator", rt, fluidFixPrompt(report), nil, 0, new(sessionRun))
	if err == nil && hasFluidBlock(text) {
		return report + "\n\n" + strings.TrimSpace(text)
	}
	note := "Note: Fluid UI is on, but the report has no ```fluid block and one could not be added"
	if err != nil {
		note += " (" + err.Error() + ")"
	}
	return report + "\n\n" + note + "."
}

// reviewsNeedRecheck reports whether recheckReviews has a reviewer to re-run.
func (r *Runner) reviewsNeedRecheck(ctx context.Context, threadID contracts.ThreadID) bool {
	st, err := r.engine.State(ctx, threadID)
	if err != nil {
		return false
	}
	for _, id := range st.AgentOrder {
		if st.Agents[id].Role == contracts.RoleReviewer && reviewRecheckTask(st, id) != "" {
			return true
		}
	}
	return false
}

// joinLeadTexts is the turn's report: the lone lead's text as is, or each
// speaking lead's under its name, in lead order.
func joinLeadTexts(texts []string) string {
	if len(texts) == 1 {
		return texts[0]
	}
	var parts []string
	for i, text := range texts {
		if strings.TrimSpace(text) != "" {
			parts = append(parts, leadName(i)+":\n"+text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// outcomeNote says plainly what the turn left unfinished: tasks it dispatched
// that ended failed or cancelled (a later run under the same name supersedes an
// earlier one), and spawn requests nobody decided before the pass budget ran
// out. Empty when the turn finished clean.
func (o *Orchestrator) outcomeNote(ctx context.Context, threadID contracts.ThreadID, dispatched []contracts.DispatchTask) string {
	var lines []string
	if state, err := o.runner.engine.State(ctx, threadID); err == nil {
		outcome := map[string]contracts.AgentStatus{}
		var order []string
		for _, task := range dispatched {
			if _, seen := outcome[task.Name]; !seen {
				order = append(order, task.Name)
			}
			outcome[task.Name] = state.Agents[task.AgentID].Status
		}
		var bad []string
		for _, name := range order {
			if s := outcome[name]; s == contracts.AgentFailed || s == contracts.AgentCancelled {
				bad = append(bad, name)
			}
		}
		if len(bad) > 0 {
			lines = append(lines, fmt.Sprintf("Note: %d task(s) failed or were cancelled: %s", len(bad), strings.Join(bad, ", ")))
		}
	}
	if n := len(o.runner.spawns.list(threadID)); n > 0 {
		lines = append(lines, fmt.Sprintf("Note: %d spawn request(s) were not decided", n))
	}
	return strings.Join(lines, "\n")
}

// retryable names the tasks of a finished wave a lead should retry: those that
// failed, and those cancelled for a reason other than a stop (a broken
// dependency, a blocked chain). A task the user stopped stays stopped.
func (o *Orchestrator) retryable(ctx context.Context, threadID contracts.ThreadID, wave []contracts.DispatchTask) []string {
	if len(wave) == 0 {
		return nil
	}
	state, err := o.runner.engine.State(ctx, threadID)
	if err != nil {
		return nil
	}
	var names []string
	for _, task := range wave {
		a := state.Agents[task.AgentID]
		if a.Status == contracts.AgentFailed || a.Status == contracts.AgentCancelled && !stopReason(a.Reason) {
			names = append(names, task.Name)
		}
	}
	return names
}

// stopReason reports whether a cancelled agent's reason is a deliberate stop.
func stopReason(reason string) bool {
	return reason == "stopped" || reason == "turn stopped"
}

// priorMessages returns the thread's conversation before the current turn. The
// engine appends the turn's user message before RunTurn, so the last user
// message with the current text marks where this turn starts; everything after
// it is this run's own output, carried by other prompt sections. A relaunched
// thread's opener is authored by its controller instead, so that author counts
// too. A subthread appends no user message, so nothing matches and the whole
// history is prior.
func priorMessages(state *domain.ThreadState, current string) []domain.Message {
	for i := len(state.Messages) - 1; i >= 0; i-- {
		m := state.Messages[i]
		if m.Text == current && (m.Author == "user" || (state.ControlledBy != "" && m.Author == string(state.ControlledBy))) {
			return state.Messages[:i]
		}
	}
	return state.Messages
}

// leadPass is what one lead's pass said and the tasks it dispatched.
type leadPass struct {
	text  string
	tasks []contracts.DispatchTask
}

// runLeadRound runs every lead's pass at once and waits for all of them,
// subagents included. Results come back in lead order so the turn's final text
// does not depend on which lead finished first. The first real failure cancels
// the other passes and is the error returned.
func (o *Orchestrator) runLeadRound(ctx context.Context, t turn, pass int, steering []string, steeringImages []providers.ImageInput) ([]leadPass, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	passes := make([]leadPass, len(t.leads))
	errs := make([]error, len(t.leads))
	var wg sync.WaitGroup
	for i := range t.leads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			text, tasks, err := o.runLeadPass(ctx, t, i, pass, steering, steeringImages)
			passes[i] = leadPass{text: text, tasks: tasks}
			errs[i] = err
			if err != nil {
				cancel()
			}
		}()
	}
	wg.Wait()
	// A pass cancelled by a peer's failure reports context.Canceled; that is
	// the echo of the real error, so prefer the first error that is not one.
	var first error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if first == nil || (errors.Is(first, context.Canceled) && !errors.Is(err, context.Canceled)) {
			first = err
		}
	}
	// The leads' tasks run as one batch once every pass has spoken, so a task
	// can depend on a peer lead's task: separate batches would each see the
	// other's agents as pending and cancel the dependent.
	var all []contracts.DispatchTask
	for _, p := range passes {
		all = append(all, p.tasks...)
	}
	if first != nil {
		// Registered but never started: do not leave them pending.
		for _, task := range all {
			o.runner.setStatus(ctx, t.threadID, task.AgentID, contracts.AgentCancelled, "turn failed before this task started")
		}
		return passes, first
	}
	if len(all) > 0 {
		if err := o.runner.Run(ctx, t.threadID, all); err != nil {
			return passes, err
		}
	}
	return passes, nil
}

// runLeadPass runs one pass of lead i and registers whatever it dispatched. It
// returns the lead's text and those tasks; the round runs them together.
func (o *Orchestrator) runLeadPass(ctx context.Context, t turn, i, pass int, steering []string, steeringImages []providers.ImageInput) (string, []contracts.DispatchTask, error) {
	orchID := t.leads[i]
	// Calls that arrived while the previous wave ran — a subagent proposing a
	// spawn, a late note, a printed peer message — fold in before the prompt is
	// built so the lead sees them this pass rather than the next.
	// The closing pass drains too — notes and messages from the last wave belong
	// in its prompt — but it dispatches nothing.
	t.mu.Lock()
	carried := o.toolTasks(ctx, t.threadID, orchID, nil, nil)
	t.mu.Unlock()
	if t.final {
		o.refuseClosingDispatches(t.threadID, orchID, carried)
		carried = nil
	}
	inherited, _ := o.runner.inherited.Render()
	state, err := o.runner.engine.State(ctx, t.threadID)
	if err != nil {
		return "", nil, err
	}
	// Peer messages that arrived while work was running are weighed here too:
	// the lead's own arrive directly, the rest as relay lines.
	peerMessages := o.drainPeerMessages(state, orchID)
	// Auto mode gets the menu it may pick from; otherwise the prompt stays
	// as before.
	runtimeChoices := ""
	if o.runner.autoModeFor(ctx, t.threadID) {
		runtimeChoices = o.runner.runtimeChoices()
	}
	peerMailbox := o.runner.peerMailboxFor(ctx, t.threadID)
	roleChoices, disabledRoles := o.runner.roleChoices()
	harness, model, _ := o.runner.leadRuntime(ctx, t.threadID, i, t.role)
	if i == 0 && pass == 0 {
		o.runner.seedLeadSession(ctx, state, orchID, harness, model, t.message)
	}
	prompt := SplitOrchestratorPrompt(OrchestratorPrompt{
		RoleChoices:          roleChoices,
		DisabledRoles:        disabledRoles,
		Wildcard:             o.runner.experimentalRoles(),
		FluidUI:              o.runner.fluidUI(),
		Role:                 t.role,
		UserMessage:          t.message,
		History:              renderHistory(priorMessages(state, t.message)),
		Inherited:            inherited,
		Shared:               o.runner.notebookFor(t.threadID).Render(),
		Roster:               o.runner.Roster(state),
		Final:                t.final,
		Tasks:                renderTasks(state),
		PendingSpawns:        pendingForPass(t, state, o.runner.spawns.list(t.threadID)),
		PeerMessages:         peerMessages,
		PeerMailbox:          peerMailbox,
		BabysitterRoleUsable: o.runner.roleUsable(contracts.RoleBabysitter),
		Subthreads:           subthreadsOffered(state),
		PRBase:               stackedBase(state),
		Projects:             o.runner.projectChoices(),
		Team:                 teamBrief(t.leads, i, peerMailbox),
		Pass:                 pass,
		Failed:               t.failed,
		Steering:             steering,
		Steer:                hasSubagents(state),
		AgentLogs:            hasSubagents(state),
		Revive:               hasSubagents(state),
		RuntimeChoices:       runtimeChoices,
		DependencyThreads:    o.runner.RenderDependencyThreads(ctx, state),
	})

	// The turn's attachments, plus any steering images, reach the lead every
	// pass: each pass is a fresh one-shot process. A harness that cannot take
	// images natively gets them as a path note instead and decides itself
	// what to do — it may still be able to read the file.
	images := append(append([]providers.ImageInput(nil), t.images...), steeringImages...)
	if o.runner.registry != nil && o.runner.registry.ImageSupport(harness) != providers.ImagesSupported {
		prompt.Dynamic += imagesNote(images)
	}

	text, calls, err := o.runner.runOrchestratorPass(ctx, t.threadID, i, orchID, t.role, prompt, pass, images)
	if err != nil {
		return "", nil, err
	}

	if t.final {
		// What the closing pass wrote through the tool still lands (a note, a
		// message); anything it tried to dispatch is refused.
		t.mu.Lock()
		late := o.toolTasks(ctx, t.threadID, orchID, nil, nil)
		t.mu.Unlock()
		o.refuseClosingDispatches(t.threadID, orchID, late)
		return text, nil, nil
	}
	tasks, err := o.settlePass(ctx, t, orchID, calls, carried)
	if err != nil {
		return "", nil, err
	}
	return text, tasks, nil
}

// pendingForPass renders the spawn requests a pass must decide. The closing
// pass decides nothing, so it is shown none; the turn's outcome note still
// reports requests nobody decided.
func pendingForPass(t turn, state *domain.ThreadState, reqs []spawnRequest) string {
	if t.final {
		return ""
	}
	return renderPendingSpawns(state, reqs)
}

// refuseClosingDispatches tells the lead why work it printed in the closing
// pass did not run.
func (o *Orchestrator) refuseClosingDispatches(threadID contracts.ThreadID, lead contracts.AgentID, tasks []contracts.DispatchTask) {
	for _, task := range tasks {
		o.refuseDispatch(threadID, lead, fmt.Sprintf("dispatch refused: %q was printed in the closing pass, which cannot dispatch", task.Name))
	}
}

// renderTasks lists the thread's agreed task list for the lead's prompt, so the
// plan it recorded with task-create survives a fresh process. "" when empty.
func renderTasks(state *domain.ThreadState) string {
	if len(state.Tasks) == 0 {
		return ""
	}
	var b strings.Builder
	for _, task := range state.Tasks {
		fmt.Fprintf(&b, "- [%s] %s: %s\n", task.Status, task.Name, clip(task.Title, rosterTaskBytes))
	}
	return b.String()
}

// settlePass turns a pass's tool calls into dispatch tasks and registers them
// as agents. Work can arrive two ways: the tool command the agent runs, or the
// legacy text protocol. toolTasks seeds its result with the protocol dispatches
// so a same-pass message can address them; the returned list is therefore the
// whole pass's task set, and the carried tasks join it under names the drain
// was told are already taken. Concurrent passes share the roster and the tool
// queue, so this runs under the turn lock; the subagents themselves run after
// it is released.
func (o *Orchestrator) settlePass(ctx context.Context, t turn, orchID contracts.AgentID, calls []ToolCall, carried []contracts.DispatchTask) ([]contracts.DispatchTask, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	claimed := make(map[string]bool, len(carried))
	for _, c := range carried {
		claimed[c.Name] = true
	}
	used := o.threadNameSet(ctx, t.threadID)
	protocol := ToDispatchTasks(orchID, Dispatches(calls), func(name string) bool { return used[name] || claimed[name] })
	tasks := o.toolTasks(ctx, t.threadID, orchID, protocol, claimed)
	tasks = append(tasks, carried...)
	if len(tasks) == 0 {
		return nil, nil
	}
	o.runner.routeTasks(ctx, t.threadID, tasks)
	if err := o.runner.Dispatch(ctx, t.threadID, tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}

// leadsHaveMail reports whether a peer wrote to a lead since that lead's last
// prompt, so the team owes another round. A single lead never waits on mail:
// its late messages surface in the final summary, as they always have.
func (o *Orchestrator) leadsHaveMail(t turn) bool {
	if len(t.leads) < 2 || o.runner.Mailbox() == nil {
		return false
	}
	for _, id := range t.leads {
		if len(o.runner.Mailbox().Inbox(t.threadID, id)) > 0 {
			return true
		}
	}
	return false
}

// subthreadsOffered reports whether the thread's lead, or its solo agent, may be
// offered the subthread tool: a top-level thread with a slot left that either
// runs a team with peer messaging or runs solo. The daemon refuses a call the
// decider would reject, so offering the tool there would only earn an error.
func subthreadsOffered(state *domain.ThreadState) bool {
	return state.ParentThreadID == "" && len(state.Subthreads) < contracts.MaxSubthreads && (state.PeerMailbox || state.Solo())
}

// stackedBase is the branch a subthread's pull request targets: the parent's
// branch its own worktree was cut from. A thread that is not a subthread, or a
// subthread sharing its parent's checkout, has none.
func stackedBase(state *domain.ThreadState) string {
	if state.ParentThreadID == "" || state.Worktree == nil || state.Worktree.Inherited {
		return ""
	}
	return state.Worktree.Base
}

// teamBrief tells lead i how its team is organized and what it must agree on
// before dispatching. A single lead gets no brief: its prompt is unchanged.
func teamBrief(leads []contracts.AgentID, i int, peerMailbox bool) string {
	if len(leads) < 2 {
		return ""
	}
	peers := make([]string, 0, len(leads)-1)
	for j := range leads {
		if j != i {
			peers = append(peers, leadName(j))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s, lead %d of %d on this thread's orchestrator team. Your peers: %s.\n",
		leadName(i), i+1, len(leads), strings.Join(peers, ", "))
	b.WriteString("The team decides together. Before anyone dispatches, agree with your peers on the plan, the task list, and how many agents to spawn. ")
	if peerMailbox {
		b.WriteString("Discuss it with them by direct message (see below). You speak at the same time, so a peer's message reaches you at the start of your next pass. ")
	} else {
		b.WriteString("Peer messaging is off on this thread, so the team can only coordinate through shared notes. ")
	}
	b.WriteString("Once the team agrees, record the plan with \"$AT_TOOL\" tool note --text \"PLAN: <plan, task list, agent count>\" and dispatch. Do not dispatch work the team has not agreed on.")
	return b.String()
}
