// Package workflow holds the experimental workflow graph: its stored shape, the
// rules a saved graph must obey, and (in run.go) the pure state machine that
// decides what a run does next. Nothing here touches threads, the network or
// the disk; the transport runner carries out what the machine asks for.
package workflow

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// Kind is what a node does in a run.
type Kind string

const (
	KindPrompt    Kind = "prompt"
	KindDesign    Kind = "design"
	KindPlan      Kind = "plan"
	KindImplement Kind = "implement"
	KindReview    Kind = "review"
	KindCompare   Kind = "compare"
	KindHuman     Kind = "human"
	// KindAutopilot is an AutoPilot Decision: the decision model reads what
	// came before and decides, by the user's rule, whether the run continues.
	KindAutopilot Kind = "autopilot"
	KindContext   Kind = "context"
	KindOutput    Kind = "output"
)

// Mode is how a compare node combines its candidates.
type Mode string

const (
	ModePick  Mode = "pick"
	ModeMerge Mode = "merge"
)

// Workflow is a saved graph: the canvas as the user drew it, plus the inputs a
// run asks for when it starts.
type Workflow struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Inputs    []Input   `json:"inputs,omitempty"`
	Nodes     []Node    `json:"nodes"`
	Edges     []Edge    `json:"edges"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Input is a value a run takes besides the task. Default fills it when the run
// leaves it empty.
type Input struct {
	Name    string `json:"name"`
	Label   string `json:"label,omitempty"`
	Default string `json:"default,omitempty"`
}

// Node is one box on the canvas. Only the fields its Kind reads are meaningful.
type Node struct {
	ID string `json:"id"`
	// Key is the node's slug, unique in the workflow. Variables and conditions
	// address the node by it (design.risk), and a compare names its winner by it.
	Key   string  `json:"key"`
	Kind  Kind    `json:"kind"`
	Label string  `json:"label,omitempty"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`

	// Prompt is the prompt node's text, a template around {{task}}.
	Prompt string `json:"prompt,omitempty"`
	// Runtimes are the stage's harnesses: one for a solo stage, a panel for a
	// plan, the lead for a team implement.
	Runtimes []contracts.LeadRuntime `json:"runtimes,omitempty"`
	// Team runs an implement as an orchestrator team instead of a solo thread.
	Team bool `json:"team,omitempty"`
	// MaxLoops caps a review's REVISE passes before it becomes a human gate.
	MaxLoops int `json:"maxLoops,omitempty"`
	// Mode is a compare's pick or merge; a blank mode picks.
	Mode Mode `json:"mode,omitempty"`
	// Criteria is what a compare judges its candidates by, or the rule an
	// autopilot decision decides by, in the user's words.
	Criteria string `json:"criteria,omitempty"`
	// Source is what a context node brings into the stages it points at.
	Source *Source `json:"source,omitempty"`
	// Format is an output node's document format: markdown or html.
	Format string `json:"format,omitempty"`
	// Instructions are the node's own guidance, added to its turn.
	Instructions string `json:"instructions,omitempty"`
	// Options are what an autopilot decision chooses between; none means
	// continue or stop.
	Options []Option `json:"options,omitempty"`
}

// Option is one answer an autopilot decision may give. Arrows out of the node
// branch on it with key.verdict == "name"; an arrow without a condition is
// taken unless the answer is stop.
type Option struct {
	Name    string `json:"name"`
	Meaning string `json:"meaning,omitempty"`
}

// Autopilot decision answers every decision without options of its own has.
const (
	OptionContinue = "continue"
	OptionStop     = "stop"
)

// maxOptions is the most answers one decision takes (the decision server's limit).
const maxOptions = 26

// DecisionOptions are the answers an autopilot node chooses between.
func (n Node) DecisionOptions() []Option {
	if len(n.Options) > 0 {
		return n.Options
	}
	return []Option{
		{Name: OptionContinue, Meaning: "the work so far meets the rule: go on to the next steps"},
		{Name: OptionStop, Meaning: "the work so far does not meet the rule: end the run here"},
	}
}

// Source names material a context node brings in.
type Source struct {
	// Type is knowledge, deliverable, file, url or repo.
	Type string `json:"type"`
	// Ref is a card id, a deliverable file, a workdir path, a URL or a repo.
	Ref      string `json:"ref,omitempty"`
	ThreadID string `json:"threadId,omitempty"`
}

// Edge joins two nodes. A revise edge points a review or human gate back at an
// upstream stage. A loop edge points a stage, compare or autopilot decision back
// at an earlier stage or compare, and runs it again while When holds, at most
// MaxLoops times before a human decides. Every other edge is ordinary and must
// form a DAG.
type Edge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Revise bool   `json:"revise,omitempty"`
	Loop   bool   `json:"loop,omitempty"`
	// MaxLoops caps a loop's passes; 0 means the default of 3.
	MaxLoops int `json:"maxLoops,omitempty"`
	// When is an optional condition: an ordinary arrow carries work only while
	// it holds, and a loop is taken while it holds. An unconditioned loop out of
	// an autopilot decision is taken unless the answer is stop.
	When string `json:"when,omitempty"`
}

// loopSource reports whether a node of kind k may start a loop edge.
func (k Kind) loopSource() bool {
	switch k {
	case KindDesign, KindPlan, KindImplement, KindCompare, KindAutopilot:
		return true
	}
	return false
}

// loopCap is the most passes a loop edge takes before a human decides.
func (e Edge) loopCap() int {
	if e.MaxLoops == 0 {
		return defaultMaxLoops
	}
	return e.MaxLoops
}

// executable reports whether a kind runs in the graph: it has a turn, a gate or
// a join. Context and output nodes only shape the turns around them.
func (k Kind) executable() bool {
	switch k {
	case KindPrompt, KindDesign, KindPlan, KindImplement, KindReview, KindCompare, KindHuman, KindAutopilot:
		return true
	}
	return false
}

// gate reports whether a kind passes work through without a thread of its own:
// a human gate or an autopilot decision.
func (k Kind) gate() bool { return k == KindHuman || k == KindAutopilot }

// stage reports whether a kind is a stage thread: design, plan, implement or
// review. Compare is listed separately because it has its own rules.
func (k Kind) stage() bool {
	switch k {
	case KindDesign, KindPlan, KindImplement, KindReview:
		return true
	}
	return false
}

// revisable reports whether a node may be the target of a revise edge.
func (k Kind) revisable() bool { return k.stage() || k == KindCompare }

var sourceTypes = []string{"knowledge", "deliverable", "file", "url", "repo"}

var keyRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// reservedKeys are names expressions already use for the run itself.
var reservedKeys = map[string]bool{"task": true, "input": true}

// Validate reports the first rule the workflow breaks. A saved workflow always
// passes it, and a run only starts from one that does.
func Validate(w Workflow) error {
	if len(w.Nodes) == 0 {
		return errors.New("a workflow needs at least one node")
	}
	byID := make(map[string]*Node, len(w.Nodes))
	keys := map[string]bool{}
	prompts := 0
	for i := range w.Nodes {
		n := &w.Nodes[i]
		if n.ID == "" {
			return errors.New("every node needs an id")
		}
		if byID[n.ID] != nil {
			return fmt.Errorf("node %q appears twice", n.ID)
		}
		byID[n.ID] = n
		if !keyRe.MatchString(n.Key) || reservedKeys[n.Key] {
			return fmt.Errorf("node %q needs a key of lowercase letters, digits and dashes", n.ID)
		}
		if keys[n.Key] {
			return fmt.Errorf("key %q is used by two nodes", n.Key)
		}
		keys[n.Key] = true
		switch n.Kind {
		case KindPrompt:
			prompts++
		case KindDesign, KindPlan, KindImplement, KindReview, KindCompare, KindHuman, KindAutopilot, KindContext, KindOutput:
		default:
			return fmt.Errorf("node %q has unknown kind %q", n.ID, n.Kind)
		}
		if err := validateNode(n); err != nil {
			return err
		}
	}
	if prompts != 1 {
		return fmt.Errorf("a workflow has exactly one prompt node, found %d", prompts)
	}

	for _, e := range w.Edges {
		src, dst := byID[e.From], byID[e.To]
		if src == nil || dst == nil {
			return fmt.Errorf("edge %s -> %s points at a missing node", e.From, e.To)
		}
		if e.From == e.To {
			return fmt.Errorf("node %q cannot point at itself", e.From)
		}
		if e.MaxLoops < 0 {
			return fmt.Errorf("edge %s -> %s has a negative loop cap", e.From, e.To)
		}
		if e.MaxLoops != 0 && !e.Loop {
			return fmt.Errorf("edge %s -> %s is not a loop; only a loop edge takes a loop cap", e.From, e.To)
		}
		if e.Loop {
			if e.Revise {
				return fmt.Errorf("edge %s -> %s cannot both loop and revise", e.From, e.To)
			}
			if !src.Kind.loopSource() {
				return fmt.Errorf("a loop starts at a design, plan, implement, compare or autopilot decision, not %s", src.Kind)
			}
			if !dst.Kind.revisable() {
				return fmt.Errorf("a loop edge must point at a stage or compare, not %s", dst.Kind)
			}
			continue
		}
		if e.Revise {
			if src.Kind != KindReview && src.Kind != KindHuman {
				return fmt.Errorf("only a review or a human gate can revise, not %s", src.Kind)
			}
			if !dst.Kind.revisable() {
				return fmt.Errorf("a revise edge must point at a stage or compare, not %s", dst.Kind)
			}
			continue
		}
		switch {
		case dst.Kind == KindPrompt:
			return errors.New("the prompt node takes no arrows")
		case src.Kind == KindContext && !(dst.Kind.stage() || dst.Kind == KindCompare):
			return fmt.Errorf("a context node points only at a stage or compare, not %s", dst.Kind)
		case dst.Kind == KindContext:
			return errors.New("a context node takes no arrows")
		case src.Kind == KindOutput:
			return errors.New("an output node has no outgoing arrows")
		case dst.Kind == KindOutput && !(src.Kind.stage() || src.Kind == KindCompare):
			return fmt.Errorf("an output node takes arrows only from a stage or compare, not %s", src.Kind)
		}
	}

	revisePer, loopPer := map[string]int{}, map[string]int{}
	for _, e := range w.Edges {
		if e.Revise {
			revisePer[e.From]++
			if revisePer[e.From] > 1 {
				return fmt.Errorf("node %q has more than one revise edge", e.From)
			}
		}
		if e.Loop {
			loopPer[e.From]++
			if loopPer[e.From] > 1 {
				return fmt.Errorf("node %q has more than one loop edge", e.From)
			}
		}
	}

	ordinary := ordinaryEdges(w)
	if _, err := topoOrder(w, ordinary); err != nil {
		return err
	}
	for _, n := range w.Nodes {
		ups := upstreams(n.ID, ordinary)
		switch n.Kind {
		case KindReview:
			if len(ups) != 1 {
				return fmt.Errorf("review %q needs exactly one upstream stage, found %d", n.Label, len(ups))
			}
		case KindCompare:
			if len(ups) < 2 {
				return fmt.Errorf("compare %q needs at least two upstream candidates, found %d", n.Label, len(ups))
			}
			for _, u := range ups {
				if k := byID[u].Kind; k != KindImplement && k != KindCompare {
					return fmt.Errorf("compare %q can only compare implement or compare nodes, not %s", n.Label, k)
				}
			}
		}
	}
	for _, e := range w.Edges {
		if !e.Revise && !e.Loop {
			continue
		}
		if !slices.Contains(ancestors(e.From, ordinary), e.To) {
			what := "revise"
			if e.Loop {
				what = "loop"
			}
			return fmt.Errorf("the %s target of %q must come before it", what, e.From)
		}
	}
	if err := validateTemplates(w, byID, ordinary); err != nil {
		return err
	}
	return validateConditions(w, byID, ordinary)
}

// validateTemplates checks the {{ref}}s in a prompt, an autopilot rule and each
// node's instructions. A ref reads the task, a declared input, or the key of the node
// itself or one before it: anything else would render blank at run time.
func validateTemplates(w Workflow, byID map[string]*Node, ordinary []Edge) error {
	inputs := map[string]bool{}
	for _, in := range w.Inputs {
		inputs[in.Name] = true
	}
	for _, n := range w.Nodes {
		text := n.Instructions
		switch n.Kind {
		case KindPrompt:
			text = n.Prompt
		case KindAutopilot:
			text = n.Criteria
		}
		if text == "" {
			continue
		}
		keys := map[string]bool{n.Key: true}
		for _, a := range ancestors(n.ID, ordinary) {
			keys[byID[a].Key] = true
		}
		for _, ref := range RenderRefs(text) {
			if ref == "task" {
				continue
			}
			head, tail, dotted := strings.Cut(ref, ".")
			switch {
			case dotted && head == "input" && inputs[tail]:
			case dotted && head == "input":
				return fmt.Errorf("%s: the workflow has no input %q", n.Label, tail)
			case dotted && keys[head]:
				// A stage's own variable, rendered from the stage above it.
			default:
				return fmt.Errorf("%s: {{%s}} is not the task, an input, or a variable of this stage or one before it", n.Label, ref)
			}
		}
	}
	return nil
}

// validateConditions checks every edge condition: it parses, it sits on an
// ordinary or loop arrow out of a stage, compare or gate, and it reads only the
// task, declared inputs, and the keys of the source node and its ancestors.
func validateConditions(w Workflow, byID map[string]*Node, ordinary []Edge) error {
	inputs := map[string]bool{}
	for _, in := range w.Inputs {
		inputs[in.Name] = true
	}
	for _, e := range w.Edges {
		if e.When == "" {
			continue
		}
		where := fmt.Sprintf("the condition on %s -> %s", e.From, e.To)
		if e.Revise {
			return fmt.Errorf("%s: a revise edge takes no condition", where)
		}
		switch k := byID[e.From].Kind; k {
		case KindDesign, KindPlan, KindImplement, KindReview, KindCompare, KindHuman, KindAutopilot:
		default:
			return fmt.Errorf("%s: only an arrow out of a stage, compare or gate can have one, not %s", where, k)
		}
		expr, err := ParseExpr(e.When)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		keys := map[string]bool{byID[e.From].Key: true}
		for _, a := range ancestors(e.From, ordinary) {
			keys[byID[a].Key] = true
		}
		for _, ref := range expr.Refs() {
			if ref == "task" {
				continue
			}
			head, tail, dotted := strings.Cut(ref, ".")
			switch {
			case !dotted:
				return fmt.Errorf("%s: %q is not a variable; use key.var, input.name or task", where, ref)
			case head == "input":
				if !inputs[tail] {
					return fmt.Errorf("%s: the workflow has no input %q", where, tail)
				}
			case !keys[head]:
				return fmt.Errorf("%s: %q is not the key of this node or one before it", where, head)
			}
		}
	}
	return nil
}

func validateNode(n *Node) error {
	if n.Kind == KindReview && n.MaxLoops < 0 {
		return fmt.Errorf("review %q has a negative loop cap", n.Label)
	}
	if n.Kind == KindCompare && n.Mode != "" && n.Mode != ModePick && n.Mode != ModeMerge {
		return fmt.Errorf("compare %q has unknown mode %q", n.Label, n.Mode)
	}
	if n.Kind == KindAutopilot {
		if strings.TrimSpace(n.Criteria) == "" {
			return fmt.Errorf("autopilot decision %q needs a rule to decide by", n.Label)
		}
		if len(n.Options) == 1 || len(n.Options) > maxOptions {
			return fmt.Errorf("autopilot decision %q needs between 2 and %d options", n.Label, maxOptions)
		}
		seen := map[string]bool{}
		for _, o := range n.Options {
			if !keyRe.MatchString(o.Name) {
				return fmt.Errorf("autopilot decision %q: option %q needs lowercase letters, digits and dashes", n.Label, o.Name)
			}
			if seen[o.Name] {
				return fmt.Errorf("autopilot decision %q has option %q twice", n.Label, o.Name)
			}
			seen[o.Name] = true
		}
	}
	if n.Kind == KindOutput && n.Format != "" && n.Format != "markdown" && n.Format != "html" {
		return fmt.Errorf("output %q has unknown format %q", n.Label, n.Format)
	}
	if n.Kind == KindContext {
		if n.Source == nil {
			return fmt.Errorf("context %q has no source", n.Label)
		}
		if !slices.Contains(sourceTypes, n.Source.Type) {
			return fmt.Errorf("context %q has unknown source type %q", n.Label, n.Source.Type)
		}
	}
	return nil
}

// ordinaryEdges are the edges that order executable nodes: both ends run, and
// the edge is not a revise or loop. Context and output arrows are excluded.
func ordinaryEdges(w Workflow) []Edge {
	kind := make(map[string]Kind, len(w.Nodes))
	for _, n := range w.Nodes {
		kind[n.ID] = n.Kind
	}
	var out []Edge
	for _, e := range w.Edges {
		if !e.Revise && !e.Loop && kind[e.From].executable() && kind[e.To].executable() {
			out = append(out, e)
		}
	}
	return out
}

// upstreams lists the ids that feed id through ordinary edges.
func upstreams(id string, edges []Edge) []string {
	var out []string
	for _, e := range edges {
		if e.To == id {
			out = append(out, e.From)
		}
	}
	return out
}

// ancestors lists every id that reaches id through ordinary edges.
func ancestors(id string, edges []Edge) []string {
	var out []string
	queue := []string{id}
	seen := map[string]bool{id: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, up := range upstreams(cur, edges) {
			if !seen[up] {
				seen[up] = true
				out = append(out, up)
				queue = append(queue, up)
			}
		}
	}
	return out
}

// topoOrder orders the executable nodes so every ordinary edge points forward,
// and fails when the ordinary edges form a cycle. Ties keep the node order the
// user drew, so a run's order is stable.
func topoOrder(w Workflow, edges []Edge) ([]string, error) {
	indeg := map[string]int{}
	for _, n := range w.Nodes {
		if n.Kind.executable() {
			indeg[n.ID] = 0
		}
	}
	for _, e := range edges {
		indeg[e.To]++
	}
	var order []string
	done := map[string]bool{}
	for len(order) < len(indeg) {
		progressed := false
		for _, n := range w.Nodes {
			if !n.Kind.executable() || done[n.ID] || indeg[n.ID] != 0 {
				continue
			}
			done[n.ID] = true
			order = append(order, n.ID)
			for _, e := range edges {
				if e.From == n.ID {
					indeg[e.To]--
				}
			}
			progressed = true
		}
		if !progressed {
			return nil, errors.New("the arrows form a cycle; draw it as a loop or revise edge")
		}
	}
	return order, nil
}
