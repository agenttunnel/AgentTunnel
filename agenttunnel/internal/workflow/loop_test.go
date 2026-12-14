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

func TestAutopilotLoopCapKeepsTheVerdictOnApprove(t *testing.T) {
	r := newTestRun(t, decideLoop(1))
	Start(r)
	StageDone(r, "i", Outcome{})
	StageDone(r, "decide", Outcome{Verdict: "again"})
	StageDone(r, "i", Outcome{})
	if got := actionsOf(StageDone(r, "decide", Outcome{Verdict: "again"})); !reflect.DeepEqual(got, []string{"pause:decide"}) {
		t.Fatalf("at cap = %v", got)
	}
	// Approving exits the loop with the answer it gave: no "done" arrow holds,
	// so the plan is skipped and the run ends.
	if got := actionsOf(approve(t, r, "decide")); !reflect.DeepEqual(got, []string{"finish:"}) {
		t.Fatalf("approve = %v", got)
	}
	if r.Nodes["decide"].Verdict != "again" || r.Nodes["n"].Status != StatusSkipped {
		t.Fatalf("decide %+v, plan %s", r.Nodes["decide"], r.Nodes["n"].Status)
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
