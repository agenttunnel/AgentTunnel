package workflow

import (
	"reflect"
	"strings"
	"testing"
)

func loop(from, to, when string, max int) Edge {
	return Edge{From: from, To: to, Loop: true, When: when, MaxLoops: max}
}

// loopExample is prompt → design → implement → plan, with a loop
// from implement back to design while implement.tests says fail.
func loopExample(e Edge) Workflow {
	return Workflow{
		Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), node("i", KindImplement), node("n", KindPlan)},
		Edges: []Edge{edge("p", "d"), edge("d", "i"), edge("i", "n"), e},
	}
}

// decideLoop is implement → autopilot decide (again/done), looping back to
// implement on again and on to a plan on done.
func decideLoop(max int) Workflow {
	g := node("decide", KindAutopilot)
	g.Criteria = "Is the work finished?"
	g.Options = []Option{{Name: "again"}, {Name: "done"}}
	return Workflow{
		Nodes: []Node{node("p", KindPrompt), node("i", KindImplement), g, node("n", KindPlan)},
		Edges: []Edge{
			edge("p", "i"), edge("i", "decide"),
			loop("decide", "i", `decide.verdict == "again"`, max),
			{From: "decide", To: "n", When: `decide.verdict == "done"`},
		},
	}
}

func TestValidateLoops(t *testing.T) {
	base := func(extra ...Edge) Workflow {
		return Workflow{
			Nodes: []Node{
				node("p", KindPrompt), node("d", KindDesign), node("i", KindImplement),
				node("r", KindReview), node("h", KindHuman), node("x", KindImplement),
			},
			Edges: append([]Edge{edge("p", "d"), edge("d", "i"), edge("i", "r"), edge("r", "h"), edge("p", "x")}, extra...),
		}
	}
	cases := []struct {
		name string
		w    Workflow
		want string
	}{
		{name: "loop back to an ancestor", w: base(loop("i", "d", `i.loops < 2`, 5))},
		{name: "autopilot loop", w: decideLoop(0)},
		{name: "review cannot loop", w: base(loop("r", "d", "", 0)), want: "a loop starts at"},
		{name: "human cannot loop", w: base(loop("h", "d", "", 0)), want: "a loop starts at"},
		{name: "loop at a gate", w: base(loop("i", "p", "", 0)), want: "must point at a stage or compare"},
		{name: "forward loop", w: base(loop("d", "i", "", 0)), want: "loop target of \"d\" must come before it"},
		{name: "loop to a stranger", w: base(loop("i", "x", "", 0)), want: "must come before it"},
		{name: "two loops", w: base(loop("i", "d", "", 0), loop("i", "d", "true", 0)), want: "more than one loop edge"},
		{name: "negative cap", w: base(loop("i", "d", "", -1)), want: "negative loop cap"},
		{name: "cap on an ordinary edge", w: base(Edge{From: "p", To: "x", MaxLoops: 2}), want: "only a loop edge takes a loop cap"},
		{name: "cap on a revise edge", w: base(Edge{From: "r", To: "d", Revise: true, MaxLoops: 2}), want: "only a loop edge takes a loop cap"},
		{name: "loop and revise", w: base(Edge{From: "i", To: "d", Loop: true, Revise: true}), want: "both loop and revise"},
		{name: "loop condition reads a later node", w: base(loop("i", "d", `r.verdict == "x"`, 0)), want: "not the key of this node"},
		{name: "plain cycle", w: base(edge("i", "d")), want: "the arrows form a cycle"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Validate(c.w)
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("want valid, got %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
}

func TestLoopRunsWhileItsConditionHolds(t *testing.T) {
	r := newTestRun(t, loopExample(loop("i", "d", `i.tests == "fail"`, 0)))
	Start(r)
	StageDone(r, "d", Outcome{Report: "design v1"})
	acts := StageDone(r, "i", Outcome{Report: "tests fail", Vars: map[string]string{"tests": "fail"}})
	if len(acts) != 1 || acts[0].Kind != ActRevise || acts[0].Node != "d" || acts[0].Feedback != "tests fail" {
		t.Fatalf("loop = %+v", acts)
	}
	if r.Nodes["i"].Loops != 1 || r.Nodes["i"].Status != StatusPending || r.Nodes["d"].Status != StatusRunning {
		t.Fatalf("after loop: implement %+v, design %s", r.Nodes["i"], r.Nodes["d"].Status)
	}
	if got := actionsOf(StageDone(r, "d", Outcome{Report: "design v2"})); !reflect.DeepEqual(got, []string{"start:i"}) {
		t.Fatalf("design v2 = %v", got)
	}
	// The condition fails: the loop is left and the run goes on.
	if got := actionsOf(StageDone(r, "i", Outcome{Vars: map[string]string{"tests": "pass"}})); !reflect.DeepEqual(got, []string{"start:n"}) {
		t.Fatalf("tests pass = %v", got)
	}
	if r.Nodes["i"].Status != StatusDone || r.Nodes["i"].Loops != 1 {
		t.Fatalf("implement = %+v", r.Nodes["i"])
	}
	if got := actionsOf(StageDone(r, "n", Outcome{})); !reflect.DeepEqual(got, []string{"finish:"}) {
		t.Fatalf("plan done = %v", got)
	}
}

func TestLoopResetsWhatFollowsItsTarget(t *testing.T) {
	// prompt → design → plan → implement, implement looping to design.
	def := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), node("n", KindPlan), node("i", KindImplement)},
		Edges: []Edge{edge("p", "d"), edge("d", "n"), edge("n", "i"), loop("i", "d", "", 0)},
	}
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "d", Outcome{Report: "d1"})
	StageDone(r, "n", Outcome{Report: "n1", Vars: map[string]string{"k": "v"}})
	StageDone(r, "i", Outcome{Report: "i1"})
	if n := r.Nodes["n"]; n.Status != StatusPending || n.Report != "" || n.Vars != nil {
		t.Fatalf("plan not reset: %+v", n)
	}
	if r.Nodes["d"].Feedback != "i1" {
		t.Fatalf("design feedback = %q", r.Nodes["d"].Feedback)
	}
}

func TestUnconditionalLoopRunsCapTimesThenPauses(t *testing.T) {
	r := newTestRun(t, loopExample(loop("i", "d", "", 2)))
	Start(r)
	for pass := range 2 {
		StageDone(r, "d", Outcome{})
		if acts := StageDone(r, "i", Outcome{Report: "r"}); len(acts) != 1 || acts[0].Kind != ActRevise {
			t.Fatalf("pass %d = %+v", pass, acts)
		}
	}
	StageDone(r, "d", Outcome{})
	if got := actionsOf(StageDone(r, "i", Outcome{})); !reflect.DeepEqual(got, []string{"pause:i"}) {
		t.Fatalf("at cap = %v", got)
	}
	if nr := r.Nodes["i"]; nr.Status != StatusWaiting || nr.Note != "loop cap of 2 reached" || nr.Loops != 2 {
		t.Fatalf("implement at cap = %+v", nr)
	}
}

func TestLoopCapApproveLeavesTheLoop(t *testing.T) {
	r := newTestRun(t, loopExample(loop("i", "d", "", 1)))
	Start(r)
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	if got := actionsOf(approve(t, r, "i")); !reflect.DeepEqual(got, []string{"start:n"}) {
		t.Fatalf("approve at cap = %v", got)
	}
	if r.Nodes["i"].Status != StatusDone {
		t.Fatalf("implement = %+v", r.Nodes["i"])
	}
}

func TestLoopCapReviseResetsTheCounter(t *testing.T) {
	r := newTestRun(t, loopExample(loop("i", "d", "", 1)))
	Start(r)
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	if _, err := Decide(r, "i", Decision{Action: DecideRevise}); err == nil {
		t.Fatal("a revision without text was accepted")
	}
	acts, err := Decide(r, "i", Decision{Action: DecideRevise, Text: "try the other cache"})
	if err != nil || len(acts) != 1 || acts[0].Kind != ActRevise || acts[0].Node != "d" || acts[0].Feedback != "try the other cache" {
		t.Fatalf("revise at cap = %+v, %v", acts, err)
	}
	if r.Nodes["i"].Loops != 0 {
		t.Fatalf("loops = %d, want 0", r.Nodes["i"].Loops)
	}
	// The fresh budget allows one more pass before the cap.
	StageDone(r, "d", Outcome{})
	if acts := StageDone(r, "i", Outcome{}); len(acts) != 1 || acts[0].Kind != ActRevise {
		t.Fatalf("pass after revise = %+v", acts)
	}
}

func TestAutopilotLoopUntilDone(t *testing.T) {
	r := newTestRun(t, decideLoop(0))
	Start(r)
	StageDone(r, "i", Outcome{Report: "first try"})
	acts := StageDone(r, "decide", Outcome{Verdict: "again"})
	if len(acts) != 1 || acts[0].Kind != ActRevise || acts[0].Node != "i" || acts[0].Feedback != "first try" {
		t.Fatalf("again = %+v", acts)
	}
	if r.Nodes["n"].Status != StatusPending || r.Nodes["decide"].Loops != 1 {
		t.Fatalf("after again: plan %s, decide %+v", r.Nodes["n"].Status, r.Nodes["decide"])
	}
	StageDone(r, "i", Outcome{Report: "second try"})
	if got := actionsOf(StageDone(r, "decide", Outcome{Verdict: "done"})); !reflect.DeepEqual(got, []string{"start:n"}) {
		t.Fatalf("done = %v", got)
	}
}

func TestAutopilotLoopCapTakesPicksNotApprove(t *testing.T) {
	r := newTestRun(t, decideLoop(1))
	Start(r)
	StageDone(r, "i", Outcome{})
	StageDone(r, "decide", Outcome{Verdict: "again"})
	StageDone(r, "i", Outcome{})
	if got := actionsOf(StageDone(r, "decide", Outcome{Verdict: "again"})); !reflect.DeepEqual(got, []string{"pause:decide"}) {
		t.Fatalf("at cap = %v", got)
	}
	if !r.Nodes["decide"].LoopCap {
		t.Fatalf("decide at cap = %+v, want loopCap", r.Nodes["decide"])
	}
	// Approving would keep "again"; the human must pick an answer instead.
	if _, err := Decide(r, "decide", Decision{Action: DecideApprove}); err == nil || !strings.Contains(err.Error(), "pick an option") {
		t.Fatalf("approve at cap = %v, want an error", err)
	}
	// Picking the loop's answer pauses again at the cap.
	acts, err := Decide(r, "decide", Decision{Action: DecidePick, Text: "again"})
	if err != nil || !reflect.DeepEqual(actionsOf(acts), []string{"pause:decide"}) {
		t.Fatalf("pick again = %v, %v", actionsOf(acts), err)
	}
	// Picking done leaves the loop and goes on.
	acts, err = Decide(r, "decide", Decision{Action: DecidePick, Text: "done"})
	if err != nil || !reflect.DeepEqual(actionsOf(acts), []string{"start:n"}) {
		t.Fatalf("pick done = %v, %v", actionsOf(acts), err)
	}
	if d := r.Nodes["decide"]; d.Status != StatusDone || d.LoopCap {
		t.Fatalf("decide = %+v", d)
	}
}

func TestLoopCapFlagClearsWhenTheNodeLeavesWaiting(t *testing.T) {
	r := newTestRun(t, loopExample(loop("i", "d", "", 1)))
	Start(r)
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	if !r.Nodes["i"].LoopCap {
		t.Fatalf("implement at cap = %+v", r.Nodes["i"])
	}
	if _, err := Decide(r, "i", Decision{Action: DecideRevise, Text: "again"}); err != nil {
		t.Fatal(err)
	}
	if r.Nodes["i"].LoopCap {
		t.Fatal("loopCap survived a revise")
	}
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	approve(t, r, "i")
	if r.Nodes["i"].LoopCap {
		t.Fatal("loopCap survived an approve")
	}
}

func TestAutopilotApproveOfAnInvalidAnswerChecksTheLoop(t *testing.T) {
	g := node("g", KindAutopilot)
	g.Criteria = "keep going?"
	def := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("i", KindImplement), g},
		Edges: []Edge{edge("p", "i"), edge("i", "g"), loop("g", "i", "", 0)},
	}
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "i", Outcome{Report: "work"})
	StageDone(r, "g", Outcome{Verdict: "maybe"})
	if r.Nodes["g"].LoopCap {
		t.Fatal("an invalid answer is not a loop cap")
	}
	acts, err := Decide(r, "g", Decision{Action: DecideApprove})
	if err != nil || len(acts) != 1 || acts[0].Kind != ActRevise || acts[0].Node != "i" || acts[0].Feedback != "work" {
		t.Fatalf("approve = %+v, %v", acts, err)
	}
}

// A compare with one taken candidate passes it through, and still checks its
// loop.
func TestLoneCompareCandidateChecksTheLoop(t *testing.T) {
	c := node("c", KindCompare)
	def := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), node("a", KindImplement), node("b", KindImplement), c, node("n", KindPlan)},
		Edges: []Edge{
			edge("p", "d"), edge("d", "a"), {From: "d", To: "b", When: `d.go == "b"`},
			edge("a", "c"), edge("b", "c"), edge("c", "n"),
			loop("c", "d", `c.loops < 1`, 0),
		},
	}
	r := newTestRun(t, def)
	Start(r)
	if got := actionsOf(StageDone(r, "d", Outcome{})); !reflect.DeepEqual(got, []string{"start:a"}) {
		t.Fatalf("design = %v", got)
	}
	acts := StageDone(r, "a", Outcome{Report: "a1"})
	if len(acts) != 1 || acts[0].Kind != ActRevise || acts[0].Node != "d" {
		t.Fatalf("lone candidate = %+v, want the loop", acts)
	}
	if nr := r.Nodes["c"]; nr.Loops != 1 || nr.Status != StatusPending {
		t.Fatalf("compare = %+v", nr)
	}
	StageDone(r, "d", Outcome{})
	if got := actionsOf(StageDone(r, "a", Outcome{})); !reflect.DeepEqual(got, []string{"start:n"}) {
		t.Fatalf("second pass = %v", got)
	}
	if nr := r.Nodes["c"]; nr.Status != StatusDone || nr.Winner != "a" {
		t.Fatalf("compare = %+v", nr)
	}
}

// An inner loop nested in a review's revise loop gets a fresh budget on each
// outer pass, while its own passes keep the review's count.
func TestNestedLoopGetsAFreshBudgetEachOuterPass(t *testing.T) {
	rv := node("r", KindReview)
	rv.MaxLoops = 3
	def := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), node("n", KindPlan), node("i", KindImplement), rv},
		Edges: []Edge{
			edge("p", "d"), edge("d", "n"), edge("n", "i"), edge("i", "r"),
			{From: "r", To: "d", Revise: true},
			loop("i", "n", `i.tests == "fail"`, 1),
		},
	}
	fail := Outcome{Vars: map[string]string{"tests": "fail"}}
	pass := Outcome{Vars: map[string]string{"tests": "pass"}}
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "d", Outcome{})
	StageDone(r, "n", Outcome{})
	if acts := StageDone(r, "i", fail); len(acts) != 1 || acts[0].Node != "n" {
		t.Fatalf("inner loop = %+v", acts)
	}
	StageDone(r, "n", Outcome{})
	StageDone(r, "i", pass)
	if acts := StageDone(r, "r", Outcome{Verdict: "REVISE", Report: "redo"}); len(acts) != 1 || acts[0].Node != "d" {
		t.Fatalf("review revise = %+v", acts)
	}
	if r.Nodes["i"].Loops != 0 || r.Nodes["r"].Loops != 1 {
		t.Fatalf("after the outer pass: implement %d loops, review %d", r.Nodes["i"].Loops, r.Nodes["r"].Loops)
	}
	// The second outer pass: the inner loop may loop again.
	StageDone(r, "d", Outcome{})
	StageDone(r, "n", Outcome{})
	if acts := StageDone(r, "i", fail); len(acts) != 1 || acts[0].Kind != ActRevise || acts[0].Node != "n" {
		t.Fatalf("inner loop on the second outer pass = %+v", acts)
	}
	// The inner loop does not refill the review's budget.
	if r.Nodes["r"].Loops != 1 {
		t.Fatalf("review loops = %d, want 1", r.Nodes["r"].Loops)
	}
	StageDone(r, "n", Outcome{})
	StageDone(r, "i", pass)
	if got := actionsOf(StageDone(r, "r", Outcome{Verdict: "APPROVE"})); !reflect.DeepEqual(got, []string{"finish:"}) {
		t.Fatalf("approve = %v", got)
	}
}

func TestAutopilotHumanPickTakesTheLoop(t *testing.T) {
	r := newTestRun(t, decideLoop(0))
	Start(r)
	StageDone(r, "i", Outcome{Report: "work"})
	StageDone(r, "decide", Outcome{Verdict: "unsure"})
	acts, err := Decide(r, "decide", Decision{Action: DecidePick, Text: "again"})
	if err != nil || len(acts) != 1 || acts[0].Kind != ActRevise || acts[0].Node != "i" {
		t.Fatalf("pick again = %+v, %v", acts, err)
	}
}

func TestUnconditionedAutopilotLoopStopsOnStop(t *testing.T) {
	g := node("g", KindAutopilot)
	g.Criteria = "keep going?"
	def := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("i", KindImplement), g},
		Edges: []Edge{edge("p", "i"), edge("i", "g"), loop("g", "i", "", 0)},
	}
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "i", Outcome{})
	if acts := StageDone(r, "g", Outcome{Verdict: OptionContinue}); len(acts) != 1 || acts[0].Kind != ActRevise {
		t.Fatalf("continue = %+v", acts)
	}
	StageDone(r, "i", Outcome{})
	if got := actionsOf(StageDone(r, "g", Outcome{Verdict: OptionStop})); !reflect.DeepEqual(got, []string{"finish:"}) {
		t.Fatalf("stop = %v", got)
	}
}

func TestReviseAtACapWithNoLoopEdgeIsAnError(t *testing.T) {
	r := newTestRun(t, loopExample(loop("i", "d", "", 1)))
	Start(r)
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	StageDone(r, "d", Outcome{})
	StageDone(r, "i", Outcome{})
	// A definition that lost the loop edge while the node waits at its cap
	// must answer Revise with an error, never a nil dereference.
	r.Def.Edges = r.Def.Edges[:len(r.Def.Edges)-1]
	if _, err := Decide(r, "i", Decision{Action: DecideRevise, Text: "x"}); err == nil || !strings.Contains(err.Error(), "no loop") {
		t.Fatalf("revise = %v, want an error", err)
	}
}
