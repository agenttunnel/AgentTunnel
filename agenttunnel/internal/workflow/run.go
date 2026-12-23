package workflow

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The state machine decides what a run does next. It never starts a thread or
// reads a reply: the transport feeds it what happened (a stage finished, a
// human decided) and carries out the actions it returns. Given the same
// sequence of inputs it always returns the same actions, which is what lets a
// restarted daemon resume a run from its saved state.

// NodeStatus is where one node stands in a run.
type NodeStatus string

const (
	StatusPending NodeStatus = "pending"
	StatusRunning NodeStatus = "running"
	StatusWaiting NodeStatus = "waiting"
	StatusDone    NodeStatus = "done"
	StatusFailed  NodeStatus = "failed"
	StatusSkipped NodeStatus = "skipped"
)

// RunStatus is where the whole run stands.
type RunStatus string

const (
	RunActive  RunStatus = "active"
	RunDone    RunStatus = "done"
	RunStopped RunStatus = "stopped"
)

// Run is one execution of a workflow. It keeps its own copy of the definition,
// so editing the saved workflow never changes a run in flight.
type Run struct {
	ID         string   `json:"id"`
	WorkflowID string   `json:"workflowId"`
	Def        Workflow `json:"def"`
	ProjectID  string   `json:"projectId,omitempty"`
	General    bool     `json:"general,omitempty"`
	// ThreadID is the thread that shows the run; its stage threads lead back to it.
	ThreadID  string              `json:"threadId,omitempty"`
	Task      string              `json:"task"`
	Inputs    map[string]string   `json:"inputs,omitempty"`
	Status    RunStatus           `json:"status"`
	Nodes     map[string]*NodeRun `json:"nodes"`
	StartedAt time.Time           `json:"startedAt"`
	// LedgerHead is the hash of the run ledger's newest record when the run was
	// last saved. Verify requires it in the chain, so a cut tail is caught.
	LedgerHead string `json:"ledgerHead,omitempty"`
}

// NodeRun is one node's progress. ThreadID is the stage thread the node writes
// to; it survives revisions, so a revisited stage gets a new turn on the same
// thread.
type NodeRun struct {
	Status   NodeStatus `json:"status"`
	ThreadID string     `json:"threadId,omitempty"`
	// Turn is the thread turn this node is waiting on. The transport sets it
	// when it sends a turn, so an older finished turn is never read as this one.
	Turn  int `json:"turn,omitempty"`
	Loops int `json:"loops,omitempty"`
	// LoopCap is set while the node waits because its loop reached the cap;
	// a human answers it with approve or revise (an autopilot with a pick).
	LoopCap bool              `json:"loopCap,omitempty"`
	Verdict string            `json:"verdict,omitempty"`
	Winner  string            `json:"winner,omitempty"`
	Vars    map[string]string `json:"vars,omitempty"`
	Report  string            `json:"report,omitempty"`
	// Artifact is the id of the artifact this node's output was recorded as, and
	// ArtifactHash its hash. A revision clears both; the earlier artifacts stay
	// in the run's ledger.
	Artifact     string `json:"artifact,omitempty"`
	ArtifactHash string `json:"artifactHash,omitempty"`
	// Decision is the record of a human decision at this node: an approve or a
	// pick. It is kept apart from Artifact, so the output the next stage reads
	// is still the review or compare report that was signed off.
	Decision     string `json:"decision,omitempty"`
	DecisionHash string `json:"decisionHash,omitempty"`
	Feedback     string `json:"feedback,omitempty"`
	// FeedbackFrom is the artifact that sent Feedback back: a review's, or a
	// human decision's.
	FeedbackFrom string `json:"feedbackFrom,omitempty"`
	Note         string `json:"note,omitempty"`
}

// ActionKind is what the transport must do.
type ActionKind string

const (
	// ActStart runs a node's turn: a new thread on its first visit, a new turn
	// on the same thread after that.
	ActStart ActionKind = "start"
	// ActRevise is ActStart carrying findings from a later stage.
	ActRevise ActionKind = "revise"
	// ActPause tells the human a node needs a decision.
	ActPause ActionKind = "pause"
	// ActFinish ends the run.
	ActFinish ActionKind = "finish"
)

// Action is one thing for the transport to do.
type Action struct {
	Kind     ActionKind `json:"kind"`
	Node     string     `json:"node,omitempty"`
	Feedback string     `json:"feedback,omitempty"`
}

// Outcome is what a finished stage reports.
type Outcome struct {
	// Failed is set when an agent in the final turn failed.
	Failed bool
	// Note says why a failed node failed, when the caller knows better than
	// "an agent failed"; for an autopilot, how its decision was reached, or why
	// it was not.
	Note string
	// Verdict and Winner are parsed from the reply when the caller leaves
	// them empty; Report falls back to the reply text.
	Verdict string
	Winner  string
	Report  string
	Vars    map[string]string
	// Artifact and ArtifactHash are the record of the stage's output. The
	// caller appends it before StageDone, so a stage that completes has one.
	Artifact     string
	ArtifactHash string
}

// DecisionKind is what a human does at a paused node.
type DecisionKind string

const (
	DecideApprove DecisionKind = "approve"
	DecideRevise  DecisionKind = "revise"
	DecideRetry   DecisionKind = "retry"
	DecidePick    DecisionKind = "pick"
	DecideStop    DecisionKind = "stop"
)

// Decision is a human's answer. Text carries the revision note, the key of
// the candidate a pick chose, or the option picked for an autopilot decision.
type Decision struct {
	Action DecisionKind
	Text   string
	// Artifact and ArtifactHash are the record of this decision, appended by
	// the caller before Decide. An approved gate, a pick, and a revision carry
	// it on.
	Artifact     string
	ArtifactHash string
}

// defaultMaxLoops is a review's REVISE budget when its node sets none.
const defaultMaxLoops = 3

// NewRun starts a run of def. It validates the definition, fills input
// defaults and refuses inputs the workflow does not declare. Nothing runs until
// Start.
func NewRun(def Workflow, id, projectID string, general bool, task string, inputs map[string]string, now time.Time) (*Run, error) {
	if err := Validate(def); err != nil {
		return nil, err
	}
	if strings.TrimSpace(task) == "" {
		return nil, errors.New("a task is required")
	}
	resolved, err := resolveInputs(def, inputs)
	if err != nil {
		return nil, err
	}
	r := &Run{
		ID: id, WorkflowID: def.ID, Def: def, ProjectID: projectID, General: general,
		Task: strings.TrimSpace(task), Inputs: resolved, Status: RunActive,
		Nodes: map[string]*NodeRun{}, StartedAt: now,
	}
	for _, n := range def.Nodes {
		if n.Kind.executable() {
			r.Nodes[n.ID] = &NodeRun{Status: StatusPending}
		}
	}
	return r, nil
}

// resolveInputs fills declared input defaults and refuses names the workflow
// does not declare. A run started by hand and one started by a schedule share
// it, so both record the same resolved values.
func resolveInputs(def Workflow, inputs map[string]string) (map[string]string, error) {
	declared := map[string]Input{}
	for _, in := range def.Inputs {
		declared[in.Name] = in
	}
	resolved := make(map[string]string, len(def.Inputs))
	for name := range inputs {
		if _, ok := declared[name]; !ok {
			return nil, fmt.Errorf("the workflow has no input %q", name)
		}
	}
	for _, in := range def.Inputs {
		v := strings.TrimSpace(inputs[in.Name])
		if v == "" {
			v = in.Default
		}
		resolved[in.Name] = v
	}
	return resolved, nil
}

// Start opens the run: the prompt node is done, and whatever it feeds starts.
func Start(run *Run) []Action {
	if run.Status != RunActive {
		return nil
	}
	for _, n := range run.Def.Nodes {
		if n.Kind == KindPrompt {
			run.Nodes[n.ID].Status = StatusDone
		}
	}
	return run.advance()
}

// StageDone records that a node's turn ended and decides what follows. An
// outcome for a node that is no longer running (a revision reset it) is stale
// and ignored.
func StageDone(run *Run, id string, out Outcome) []Action {
	nr := run.Nodes[id]
	if run.Status != RunActive || nr == nil || nr.Status != StatusRunning {
		return nil
	}
	nr.Artifact, nr.ArtifactHash = out.Artifact, out.ArtifactHash
	if out.Failed {
		nr.Status = StatusFailed
		nr.Note = "an agent failed"
		if out.Note != "" {
			nr.Note = out.Note
		}
		return []Action{{Kind: ActPause, Node: id}}
	}
	n := run.node(id)
	nr.Report = out.Report
	nr.Vars = out.Vars
	nr.Feedback, nr.FeedbackFrom = "", ""

	switch n.Kind {
	case KindReview:
		verdict := out.Verdict
		if verdict == "" {
			verdict = ParseVerdict(out.Report)
		}
		nr.Verdict = verdict
		cap := n.MaxLoops
		if cap == 0 {
			cap = defaultMaxLoops
		}
		switch {
		case verdict == "APPROVE":
			nr.Status = StatusDone
		case verdict == "REVISE" && nr.Loops < cap && run.reviseEdgeTarget(id) != "":
			nr.Loops++
			return run.revise(run.reviseEdgeTarget(id), out.Report, nr.Artifact)
		default:
			nr.Status = StatusWaiting
			nr.Note = gateNote(verdict, nr.Loops, cap)
			return []Action{{Kind: ActPause, Node: id}}
		}

	case KindCompare:
		if n.Mode == ModeMerge {
			// A merge's branch is the compare's own thread, so it is the winner.
			nr.Winner = run.keyOf(id)
			return run.finish(id)
		}
		winner := out.Winner
		if !run.isCandidate(id, winner) {
			winner = ""
		}
		if winner == "" {
			nr.Status = StatusWaiting
			nr.Note = "no winner was named"
			return []Action{{Kind: ActPause, Node: id}}
		}
		nr.Winner = winner
		return run.finish(id)

	case KindAutopilot:
		// The answer is the node's verdict, which its arrows branch on. An
		// answer that is not one of its options is a human's call.
		nr.Verdict, nr.Note = "", out.Note
		if !slices.ContainsFunc(n.DecisionOptions(), func(o Option) bool { return o.Name == out.Verdict }) {
			nr.Status = StatusWaiting
			return []Action{{Kind: ActPause, Node: id}}
		}
		nr.Verdict = out.Verdict
		return run.finish(id)

	default:
		return run.finish(id)
	}
	// An approving review: reviews do not start loops.
	return run.advance()
}

// Decide applies a human's answer to a paused node.
func Decide(run *Run, id string, d Decision) ([]Action, error) {
	if run.Status != RunActive {
		return nil, fmt.Errorf("the run is %s", run.Status)
	}
	nr := run.Nodes[id]
	if nr == nil {
		return nil, fmt.Errorf("node %q is not part of this run", id)
	}
	n := run.node(id)
	switch d.Action {
	case DecideApprove:
		if run.atLoopCap(id) {
			if n.Kind == KindAutopilot {
				// Its answer is what took the loop, so approving it would
				// keep looping or end the run; the human picks an option.
				return nil, fmt.Errorf("pick an option for %q; approve does not apply at its loop cap", id)
			}
			// Approving at the cap leaves the loop: the node's result stands.
			nr.Note = "approved by a human"
			nr.Status, nr.LoopCap = StatusDone, false
			nr.Decision, nr.DecisionHash = d.Artifact, d.ArtifactHash
			return run.advance(), nil
		}
		if nr.Status != StatusWaiting || (!n.Kind.gate() && n.Kind != KindReview) {
			return nil, fmt.Errorf("node %q is not waiting for approval", id)
		}
		nr.Note = "approved by a human"
		switch n.Kind {
		case KindReview:
			nr.Verdict = "APPROVE"
		case KindAutopilot:
			// A human's approval continues: every arrow that holds is taken,
			// and so is the loop when it holds.
			nr.Verdict = OptionContinue
			nr.Decision, nr.DecisionHash = d.Artifact, d.ArtifactHash
			return run.finish(id), nil
		}
		nr.Status = StatusDone
		nr.Decision, nr.DecisionHash = d.Artifact, d.ArtifactHash
		return run.advance(), nil

	case DecideRevise:
		if run.atLoopCap(id) {
			if strings.TrimSpace(d.Text) == "" {
				return nil, errors.New("a revision needs text")
			}
			// A human's revision gives the loop a fresh budget of passes.
			e := run.loopEdge(id)
			if e == nil {
				return nil, fmt.Errorf("node %q has no loop to revise", id)
			}
			nr.Loops = 0
			return run.revise(e.To, d.Text, d.Artifact), nil
		}
		if nr.Status != StatusWaiting || (!n.Kind.gate() && n.Kind != KindReview) {
			return nil, fmt.Errorf("node %q is not waiting for a decision", id)
		}
		if strings.TrimSpace(d.Text) == "" {
			return nil, errors.New("a revision needs text")
		}
		target := run.revisionTarget(id)
		if target == "" {
			return nil, fmt.Errorf("node %q has no upstream stage to revise", id)
		}
		if n.Kind == KindReview {
			// A human's revision gives the review a fresh budget of passes.
			nr.Loops = 0
		}
		return run.revise(target, d.Text, d.Artifact), nil

	case DecidePick:
		if nr.Status == StatusWaiting && n.Kind == KindAutopilot {
			// A human answers the decision the model could not make.
			if !slices.ContainsFunc(n.DecisionOptions(), func(o Option) bool { return o.Name == d.Text }) {
				return nil, fmt.Errorf("%q is not an option of %q", d.Text, id)
			}
			nr.Verdict = d.Text
			nr.Note = "decided by a human"
			nr.Decision, nr.DecisionHash = d.Artifact, d.ArtifactHash
			return run.finish(id), nil
		}
		if nr.Status != StatusWaiting || n.Kind != KindCompare {
			return nil, fmt.Errorf("node %q is not waiting for a pick", id)
		}
		winner := d.Text
		if !run.isCandidate(id, winner) {
			return nil, fmt.Errorf("%q is not a candidate of %q", d.Text, id)
		}
		nr.Winner = winner
		nr.Note = "picked by a human"
		nr.Status = StatusDone
		nr.Decision, nr.DecisionHash = d.Artifact, d.ArtifactHash
		return run.finish(id), nil

	case DecideRetry:
		if nr.Status != StatusFailed {
			return nil, fmt.Errorf("node %q has not failed", id)
		}
		nr.Status = StatusRunning
		nr.Note = ""
		nr.Artifact, nr.ArtifactHash, nr.Decision, nr.DecisionHash = "", "", "", ""
		return []Action{{Kind: ActStart, Node: id, Feedback: nr.Feedback}}, nil

	case DecideStop:
		Stop(run)
		return nil, nil
	}
	return nil, fmt.Errorf("unknown decision %q", d.Action)
}

// Edit replaces an active run's definition, so steps can be added or removed
// while it runs. A node that has left pending is history: it stays, keeps its
// kind and key, and nothing pending may be wired in ahead of it. Everything
// else (labels, instructions, harnesses, pending steps and their arrows) is
// free. New steps start pending, and whatever the new graph makes ready starts
// at once. The saved workflow is not touched.
func Edit(run *Run, def Workflow) ([]Action, error) {
	if run.Status != RunActive {
		return nil, fmt.Errorf("the run is %s", run.Status)
	}
	def.ID = run.Def.ID
	if err := Validate(def); err != nil {
		return nil, err
	}
	byID := make(map[string]*Node, len(def.Nodes))
	for i := range def.Nodes {
		byID[def.Nodes[i].ID] = &def.Nodes[i]
	}
	started := func(id string) bool {
		nr := run.Nodes[id]
		return nr != nil && nr.Status != StatusPending
	}
	for _, old := range run.Def.Nodes {
		if !started(old.ID) {
			continue
		}
		name := old.Label
		if name == "" {
			name = old.Key
		}
		n := byID[old.ID]
		switch {
		case n == nil:
			return nil, fmt.Errorf("%s has already started; it can't be removed", name)
		case n.Kind != old.Kind:
			return nil, fmt.Errorf("%s has already started; its kind can't change", name)
		case n.Key != old.Key:
			return nil, fmt.Errorf("%s has already started; its key can't change", name)
		}
	}
	for id, nr := range run.Nodes {
		// A node waiting at its loop cap is answered through its loop edge.
		if nr.LoopCap && !slices.ContainsFunc(def.Edges, func(e Edge) bool { return e.Loop && e.From == id }) {
			return nil, fmt.Errorf("%s is waiting at its loop cap; its loop arrow can't be removed", byID[id].Label)
		}
	}
	for _, e := range ordinaryEdges(def) {
		if started(e.To) && !started(e.From) {
			return nil, fmt.Errorf("%s has already started; a step can't be added before it", byID[e.To].Label)
		}
	}

	inputs := make(map[string]string, len(def.Inputs))
	for _, in := range def.Inputs {
		if v, ok := run.Inputs[in.Name]; ok && v != "" {
			inputs[in.Name] = v
		} else {
			inputs[in.Name] = in.Default
		}
	}
	nodes := make(map[string]*NodeRun, len(def.Nodes))
	for _, n := range def.Nodes {
		if !n.Kind.executable() {
			continue
		}
		if nr := run.Nodes[n.ID]; nr != nil {
			nodes[n.ID] = nr
		} else {
			nodes[n.ID] = &NodeRun{Status: StatusPending}
		}
	}
	run.Def, run.Inputs, run.Nodes = def, inputs, nodes
	return run.advance(), nil
}

// Stop ends the run where it stands. Nothing already started is recalled; its
// turns finish, and nothing new starts.
func Stop(run *Run) {
	if run.Status == RunActive {
		run.Status = RunStopped
	}
}

// ParseVerdict returns the last <verdict>APPROVE|REVISE</verdict> in text, or "".
var verdictRe = regexp.MustCompile(`(?is)<verdict>\s*(APPROVE|REVISE)\s*</verdict>`)

func ParseVerdict(text string) string {
	m := verdictRe.FindAllStringSubmatch(text, -1)
	if len(m) == 0 {
		return ""
	}
	return strings.ToUpper(m[len(m)-1][1])
}

// winnerRe matches a compare's <winner>KEY</winner> tag.
var winnerRe = regexp.MustCompile(`(?is)<winner>\s*([a-z0-9][a-z0-9_-]*)\s*</winner>`)

// ParseWinner returns the key in the last <winner>KEY</winner> tag in text, or "".
func ParseWinner(text string) string {
	m := winnerRe.FindAllStringSubmatch(text, -1)
	if len(m) == 0 {
		return ""
	}
	return strings.ToLower(m[len(m)-1][1])
}

// advance starts every pending node whose inputs have settled. Nodes are
// visited in topological order, so one pass settles the whole graph. It then
// checks whether the run is complete.
func (r *Run) advance() []Action {
	var acts []Action
	ordinary := ordinaryEdges(r.Def)
	order, err := topoOrder(r.Def, ordinary)
	if err != nil {
		return nil
	}
	for _, id := range order {
		nr := r.Nodes[id]
		if nr == nil || nr.Status != StatusPending {
			continue
		}
		ins := incomingEdges(id, ordinary)
		if len(ins) == 0 || !r.allSettled(ins) {
			continue
		}
		taken := r.takenEdges(ins)
		n := r.node(id)
		if len(taken) == 0 {
			nr.Status = StatusSkipped
			continue
		}
		switch n.Kind {
		case KindHuman:
			nr.Status = StatusWaiting
			acts = append(acts, Action{Kind: ActPause, Node: id})
		case KindCompare:
			if len(taken) == 1 {
				// A lone candidate passes through: nothing to compare, but
				// its loop is still checked.
				nr.Winner = r.keyOf(taken[0].From)
				if more := r.loopBack(id); more != nil {
					acts = live(r, append(acts, more...))
				}
				continue
			}
			nr.Status = StatusRunning
			acts = append(acts, Action{Kind: ActStart, Node: id})
		default:
			nr.Status = StatusRunning
			acts = append(acts, Action{Kind: ActStart, Node: id})
		}
	}
	if r.complete() {
		r.Status = RunDone
		acts = append(acts, Action{Kind: ActFinish})
	}
	return acts
}

// finish settles a node whose result is in. When its loop edge is taken the
// loop target runs again with the node's report as feedback, and at the loop
// cap the node waits for a human instead; otherwise the node is done and the
// run advances.
func (r *Run) finish(id string) []Action {
	if acts := r.loopBack(id); acts != nil {
		return acts
	}
	return r.advance()
}

// loopBack takes id's loop when it holds and returns the revise or pause; when
// it does not, id is done and loopBack returns nil.
func (r *Run) loopBack(id string) []Action {
	nr := r.Nodes[id]
	nr.LoopCap = false
	e := r.loopEdge(id)
	if e == nil || !r.loopTaken(id, *e) {
		nr.Status = StatusDone
		return nil
	}
	if nr.Loops >= e.loopCap() {
		nr.Status, nr.LoopCap = StatusWaiting, true
		nr.Note = fmt.Sprintf("loop cap of %d reached", e.loopCap())
		return []Action{{Kind: ActPause, Node: id}}
	}
	nr.Loops++
	return r.revise(e.To, r.loopFeedback(id), nr.Artifact)
}

// live drops the starts and pauses of nodes a revise in the same pass reset,
// so the transport never runs a turn the run no longer waits on.
func live(r *Run, acts []Action) []Action {
	return slices.DeleteFunc(acts, func(a Action) bool {
		switch a.Kind {
		case ActStart, ActRevise:
			return r.Nodes[a.Node].Status != StatusRunning
		case ActPause:
			return r.Nodes[a.Node].Status != StatusWaiting
		}
		return false
	})
}

// loopTaken reports whether a finished node goes round its loop: When holds,
// read with the node's own result in place, or, for an unconditioned loop out of
// an autopilot decision, the answer was not stop.
func (r *Run) loopTaken(id string, e Edge) bool {
	if e.When == "" {
		return r.node(id).Kind != KindAutopilot || r.Nodes[id].Verdict != OptionStop
	}
	expr, err := ParseExpr(e.When)
	return err == nil && expr.Eval(r.Vars())
}

// loopFeedback is what a loop sends back: the node's report, or for an
// autopilot decision (which writes none) the work it judged.
func (r *Run) loopFeedback(id string) string {
	if rep := r.Nodes[id].Report; rep != "" || r.node(id).Kind != KindAutopilot {
		return rep
	}
	var parts []string
	for _, up := range r.Taken(id) {
		if rep := r.Nodes[up].Report; rep != "" {
			parts = append(parts, rep)
		}
	}
	return strings.Join(parts, "\n\n")
}

// loopEdge is the loop edge out of id, or nil.
func (r *Run) loopEdge(id string) *Edge {
	for i := range r.Def.Edges {
		if e := &r.Def.Edges[i]; e.Loop && e.From == id {
			return e
		}
	}
	return nil
}

// atLoopCap reports whether id is waiting because its loop reached the cap, not
// for a missing winner or an autopilot answer.
func (r *Run) atLoopCap(id string) bool {
	nr := r.Nodes[id]
	return nr.Status == StatusWaiting && nr.LoopCap
}

// backTarget is where id's loop or revise edge points, or "".
func (r *Run) backTarget(id string) string {
	if e := r.loopEdge(id); e != nil {
		return e.To
	}
	return r.reviseEdgeTarget(id)
}

// revise sends feedback to target and resets everything downstream of it, so
// the stages after it run again once it finishes. The target starts at once.
// cause is the artifact that sent the feedback; the target's next turn cites it.
//
// A loop or review nested inside the reset (its own edge points strictly
// after target) starts a fresh budget of passes. One whose edge points at
// target or before it keeps counting: it is the loop that called this revise,
// or an outer one, and resetting it would let two loops refill each other.
func (r *Run) revise(target, feedback, cause string) []Action {
	down := descendants(target, ordinaryEdges(r.Def))
	for _, id := range down {
		nr := r.Nodes[id]
		nr.Status, nr.LoopCap = StatusPending, false
		nr.Verdict, nr.Winner, nr.Vars, nr.Report, nr.Feedback, nr.Note = "", "", nil, "", "", ""
		nr.Artifact, nr.ArtifactHash, nr.Decision, nr.DecisionHash, nr.FeedbackFrom = "", "", "", "", ""
		if bt := r.backTarget(id); bt != "" && slices.Contains(down, bt) {
			nr.Loops = 0
		}
	}
	tn := r.Nodes[target]
	tn.Status, tn.LoopCap = StatusRunning, false
	tn.Verdict, tn.Winner, tn.Vars, tn.Report, tn.Note = "", "", nil, "", ""
	tn.Artifact, tn.ArtifactHash, tn.Decision, tn.DecisionHash = "", "", "", ""
	tn.Feedback, tn.FeedbackFrom = feedback, cause
	return []Action{{Kind: ActRevise, Node: target, Feedback: feedback}}
}

// complete reports whether nothing is in flight and every node reachable from
// the prompt has settled.
func (r *Run) complete() bool {
	for _, nr := range r.Nodes {
		switch nr.Status {
		case StatusRunning, StatusWaiting, StatusFailed:
			return false
		}
	}
	ordinary := ordinaryEdges(r.Def)
	for _, n := range r.Def.Nodes {
		if n.Kind != KindPrompt {
			continue
		}
		for _, id := range descendants(n.ID, ordinary) {
			if s := r.Nodes[id].Status; s != StatusDone && s != StatusSkipped {
				return false
			}
		}
	}
	return true
}

// takenEdges are the incoming edges that carry work now: the source is done, its
// condition holds, a review source approved, and an autopilot source did not stop.
func (r *Run) takenEdges(ins []Edge) []Edge {
	var vars map[string]string
	var out []Edge
	for _, e := range ins {
		src := r.Nodes[e.From]
		if src.Status != StatusDone {
			continue
		}
		switch r.node(e.From).Kind {
		case KindReview:
			if src.Verdict != "APPROVE" {
				continue
			}
		case KindAutopilot:
			// A conditioned arrow branches on the answer below; a plain one
			// carries work unless the answer was stop.
			if e.When == "" && src.Verdict == OptionStop {
				continue
			}
		}
		if e.When != "" {
			if vars == nil {
				vars = r.Vars()
			}
			expr, err := ParseExpr(e.When)
			if err != nil || !expr.Eval(vars) {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

func (r *Run) allSettled(ins []Edge) bool {
	for _, e := range ins {
		if s := r.Nodes[e.From].Status; s != StatusDone && s != StatusSkipped {
			return false
		}
	}
	return true
}

// reviseEdgeTarget is the node a review's revise edge points at, or "".
func (r *Run) reviseEdgeTarget(id string) string {
	for _, e := range r.Def.Edges {
		if e.Revise && e.From == id {
			return e.To
		}
	}
	return ""
}

// revisionTarget is where a human's revision goes: the revise edge when there
// is one, else the nearest upstream stage.
func (r *Run) revisionTarget(id string) string {
	if t := r.reviseEdgeTarget(id); t != "" {
		return t
	}
	ordinary := ordinaryEdges(r.Def)
	queue := []string{id}
	seen := map[string]bool{id: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, e := range incomingEdges(cur, ordinary) {
			if seen[e.From] {
				continue
			}
			seen[e.From] = true
			if r.node(e.From).Kind.revisable() {
				return e.From
			}
			queue = append(queue, e.From)
		}
	}
	return ""
}

// isCandidate reports whether key names a taken input of the compare node id.
func (r *Run) isCandidate(id, key string) bool {
	if key == "" {
		return false
	}
	for _, e := range r.takenEdges(incomingEdges(id, ordinaryEdges(r.Def))) {
		if r.keyOf(e.From) == key {
			return true
		}
	}
	return false
}

// keyOf returns a node's key.
func (r *Run) keyOf(id string) string {
	if n := r.node(id); n != nil && n.Key != "" {
		return n.Key
	}
	return id
}

// Vars is every variable a condition or template can read right now: task,
// input.<name>, and <key>.<var> for each node. Each node also has the built-ins
// verdict, loops, failed and winner, which always win over a reply's own tag.
func (r *Run) Vars() map[string]string {
	out := map[string]string{"task": r.Task}
	for name, v := range r.Inputs {
		out["input."+name] = v
	}
	for _, n := range r.Def.Nodes {
		nr := r.Nodes[n.ID]
		if nr == nil || n.Key == "" {
			continue
		}
		for name, v := range nr.Vars {
			if !builtinVars[name] {
				out[n.Key+"."+name] = v
			}
		}
		out[n.Key+".verdict"] = nr.Verdict
		out[n.Key+".winner"] = nr.Winner
		out[n.Key+".loops"] = strconv.Itoa(nr.Loops)
		out[n.Key+".failed"] = strconv.FormatBool(nr.Status == StatusFailed)
	}
	return out
}

// builtinVars are the per-node variables the run sets itself.
var builtinVars = map[string]bool{"verdict": true, "loops": true, "failed": true, "winner": true}

// IsBuiltinVar reports whether name is one the runner sets itself.
func IsBuiltinVar(name string) bool { return builtinVars[name] }

// NodeDef returns the definition's node with id, or nil.
func (r *Run) NodeDef(id string) *Node { return r.node(id) }

// NodeByKey returns the definition's node with the given key, or nil.
func (r *Run) NodeByKey(key string) *Node {
	for i := range r.Def.Nodes {
		if r.Def.Nodes[i].Key == key {
			return &r.Def.Nodes[i]
		}
	}
	return nil
}

// Taken lists the ids of the nodes whose edges into id carry work now.
func (r *Run) Taken(id string) []string {
	var out []string
	for _, e := range r.takenEdges(incomingEdges(id, ordinaryEdges(r.Def))) {
		out = append(out, e.From)
	}
	return out
}

// node returns the definition's node with id, or nil.
func (r *Run) node(id string) *Node {
	for i := range r.Def.Nodes {
		if r.Def.Nodes[i].ID == id {
			return &r.Def.Nodes[i]
		}
	}
	return nil
}

// incomingEdges lists the edges that end at id.
func incomingEdges(id string, edges []Edge) []Edge {
	var out []Edge
	for _, e := range edges {
		if e.To == id {
			out = append(out, e)
		}
	}
	return out
}

// descendants lists every id reached from id through ordinary edges, not
// counting id itself.
func descendants(id string, edges []Edge) []string {
	var out []string
	queue := []string{id}
	seen := map[string]bool{id: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, e := range edges {
			if e.From == cur && !seen[e.To] {
				seen[e.To] = true
				out = append(out, e.To)
				queue = append(queue, e.To)
			}
		}
	}
	return out
}

// gateNote says why a review stopped for a human.
func gateNote(verdict string, loops, cap int) string {
	switch {
	case verdict == "":
		return "the review gave no verdict"
	case verdict == "REVISE" && loops >= cap:
		return fmt.Sprintf("the review asked for changes %d times; the loop cap is reached", loops)
	default:
		return "the review asked for changes and has no revise edge"
	}
}
