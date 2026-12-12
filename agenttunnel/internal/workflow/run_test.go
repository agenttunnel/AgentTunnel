package workflow

import (
	"reflect"
	"testing"
	"time"
)

func newTestRun(t *testing.T, def Workflow) *Run {
	t.Helper()
	r, err := NewRun(def, "run-1", "p1", false, "build the thing", nil, time.Unix(0, 0))
	if err != nil {
		t.Fatalf("NewRun: %v", err)
	}
	return r
}

// actionsOf renders actions as "kind:node" strings, so a test states the whole
// step in one comparison.
func actionsOf(acts []Action) []string {
	out := []string{}
	for _, a := range acts {
		out = append(out, string(a.Kind)+":"+a.Node)
	}
	return out
}

func approve(t *testing.T, r *Run, id string) []Action {
	t.Helper()
	acts, err := Decide(r, id, Decision{Action: DecideApprove})
	if err != nil {
		t.Fatalf("approve %s: %v", id, err)
	}
	return acts
}

// authExample is design ↔ review, then a human gate, then two implements.
func authExample() Workflow {
	return Workflow{
		Nodes: []Node{
			node("p", KindPrompt), node("d", KindDesign), node("r", KindReview),
			node("h", KindHuman), node("ia", KindImplement), node("ib", KindImplement),
		},
		Edges: []Edge{
			edge("p", "d"), edge("d", "r"), revise("r", "d"),
			edge("r", "h"), edge("h", "ia"), edge("h", "ib"),
		},
	}
}

func TestRunAuthExampleLoopsThenGateThenFans(t *testing.T) {
	r := newTestRun(t, authExample())
	if got := actionsOf(Start(r)); !reflect.DeepEqual(got, []string{"start:d"}) {
		t.Fatalf("start = %v", got)
	}

	done := func(id string, out Outcome) []Action { return StageDone(r, id, out) }
	// Design finishes; the review starts and asks for changes twice.
	if got := actionsOf(done("d", Outcome{Report: "design v1"})); !reflect.DeepEqual(got, []string{"start:r"}) {
		t.Fatalf("design done = %v", got)
	}
	acts := done("r", Outcome{Report: "fix the cache <verdict>REVISE</verdict>"})
	if len(acts) != 1 || acts[0].Kind != ActRevise || acts[0].Node != "d" || acts[0].Feedback == "" {
		t.Fatalf("first revise = %+v", acts)
	}
	if r.Nodes["r"].Status != StatusPending || r.Nodes["d"].Status != StatusRunning {
		t.Fatalf("after revise: review %s, design %s", r.Nodes["r"].Status, r.Nodes["d"].Status)
	}
	if got := actionsOf(done("d", Outcome{Report: "design v2"})); !reflect.DeepEqual(got, []string{"start:r"}) {
		t.Fatalf("design v2 done = %v", got)
	}
	done("r", Outcome{Report: "<verdict>REVISE</verdict>"})
	done("d", Outcome{Report: "design v3"})

	// The third review approves: the gate opens and waits for a human.
	if got := actionsOf(done("r", Outcome{Report: "<verdict>APPROVE</verdict>"})); !reflect.DeepEqual(got, []string{"pause:h"}) {
		t.Fatalf("approved review = %v", got)
	}
	if r.Nodes["r"].Loops != 2 {
		t.Fatalf("loops = %d, want 2", r.Nodes["r"].Loops)
	}
	if got := actionsOf(approve(t, r, "h")); !reflect.DeepEqual(got, []string{"start:ia", "start:ib"}) {
		t.Fatalf("human approve = %v", got)
	}
	if got := actionsOf(done("ia", Outcome{Report: "a"})); len(got) != 0 {
		t.Fatalf("first implement done = %v, want nothing while its sibling runs", got)
	}
	if got := actionsOf(done("ib", Outcome{Report: "b"})); !reflect.DeepEqual(got, []string{"finish:"}) {
		t.Fatalf("second implement done = %v", got)
	}
	if r.Status != RunDone {
		t.Fatalf("run = %s, want done", r.Status)
	}
}

func TestRunLoopCapBecomesAGate(t *testing.T) {
	def := designReview()
	def.Nodes[2].MaxLoops = 1
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "d", Outcome{Report: "v1"})
	StageDone(r, "r", Outcome{Report: "<verdict>REVISE</verdict>"}) // loop 1 of 1
	StageDone(r, "d", Outcome{Report: "v2"})

	if got := actionsOf(StageDone(r, "r", Outcome{Report: "<verdict>REVISE</verdict>"})); !reflect.DeepEqual(got, []string{"pause:r"}) {
		t.Fatalf("over the cap = %v, want a pause at the review", got)
	}
	if r.Nodes["r"].Status != StatusWaiting || r.Nodes["r"].Note == "" {
		t.Fatalf("review = %+v, want waiting with a reason", r.Nodes["r"])
	}
	if got := actionsOf(approve(t, r, "r")); !reflect.DeepEqual(got, []string{"finish:"}) {
		t.Fatalf("approving the capped review = %v", got)
	}
}

func TestRunMissingVerdictPausesForAHuman(t *testing.T) {
	r := newTestRun(t, designReview())
	Start(r)
	StageDone(r, "d", Outcome{Report: "v1"})
	if got := actionsOf(StageDone(r, "r", Outcome{Report: "looks fine to me"})); !reflect.DeepEqual(got, []string{"pause:r"}) {
		t.Fatalf("no verdict = %v", got)
	}
	if r.Nodes["r"].Note != "the review gave no verdict" {
		t.Fatalf("note = %q", r.Nodes["r"].Note)
	}
}

func TestHumanReviseWithAndWithoutAnEdge(t *testing.T) {
	// With a revise edge on the gate, the revision goes to its target.
	withEdge := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), node("h", KindHuman), node("i", KindImplement)},
		Edges: []Edge{edge("p", "d"), edge("d", "h"), revise("h", "d"), edge("h", "i")},
	}
	r := newTestRun(t, withEdge)
	Start(r)
	StageDone(r, "d", Outcome{Report: "v1"})
	if r.Nodes["h"].Status != StatusWaiting {
		t.Fatalf("gate = %s, want waiting", r.Nodes["h"].Status)
	}
	acts, err := Decide(r, "h", Decision{Action: DecideRevise, Text: "use Redis"})
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 1 || acts[0].Node != "d" || acts[0].Feedback != "use Redis" {
		t.Fatalf("revise with edge = %+v", acts)
	}

	// Without one, the nearest upstream stage takes it.
	noEdge := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), node("h", KindHuman), node("i", KindImplement)},
		Edges: []Edge{edge("p", "d"), edge("d", "h"), edge("h", "i")},
	}
	r = newTestRun(t, noEdge)
	Start(r)
	StageDone(r, "d", Outcome{Report: "v1"})
	if acts, err := Decide(r, "h", Decision{Action: DecideRevise, Text: "smaller"}); err != nil || len(acts) != 1 || acts[0].Node != "d" {
		t.Fatalf("revise without edge = %+v, %v", acts, err)
	}
	if r.Nodes["h"].Status != StatusPending {
		t.Fatalf("gate after revise = %s, want pending", r.Nodes["h"].Status)
	}
}

func TestRunRetryAfterFailure(t *testing.T) {
	def := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("i", KindImplement)},
		Edges: []Edge{edge("p", "i")},
	}
	r := newTestRun(t, def)
	if got := actionsOf(Start(r)); !reflect.DeepEqual(got, []string{"start:i"}) {
		t.Fatalf("start = %v", got)
	}
	if got := actionsOf(StageDone(r, "i", Outcome{Failed: true})); !reflect.DeepEqual(got, []string{"pause:i"}) {
		t.Fatalf("failed = %v", got)
	}
	if r.Status != RunActive {
		t.Fatalf("a failed node must not end the run: %s", r.Status)
	}
	acts, err := Decide(r, "i", Decision{Action: DecideRetry})
	if err != nil || !reflect.DeepEqual(actionsOf(acts), []string{"start:i"}) {
		t.Fatalf("retry = %v, %v", actionsOf(acts), err)
	}
	if got := actionsOf(StageDone(r, "i", Outcome{Report: "built"})); !reflect.DeepEqual(got, []string{"finish:"}) {
		t.Fatalf("retried build done = %v", got)
	}
}

func TestRunJoinWaitsForEveryInput(t *testing.T) {
	def := Workflow{
		Nodes: []Node{node("p", KindPrompt), node("a", KindImplement), node("b", KindImplement), node("j", KindImplement)},
		Edges: []Edge{edge("p", "a"), edge("p", "b"), edge("a", "j"), edge("b", "j")},
	}
	r := newTestRun(t, def)
	Start(r)
	if got := actionsOf(StageDone(r, "a", Outcome{Report: "a"})); len(got) != 0 {
		t.Fatalf("join started on one input: %v", got)
	}
	if r.Nodes["j"].Status != StatusPending {
		t.Fatalf("join = %s, want pending", r.Nodes["j"].Status)
	}
	if got := actionsOf(StageDone(r, "b", Outcome{Report: "b"})); !reflect.DeepEqual(got, []string{"start:j"}) {
		t.Fatalf("second input = %v, want the join to start", got)
	}
}

func TestDecideRefusesWrongStates(t *testing.T) {
	r := newTestRun(t, designReview())
	Start(r)
	if _, err := Decide(r, "d", Decision{Action: DecideApprove}); err == nil {
		t.Fatal("approving a running design was accepted")
	}
	if _, err := Decide(r, "d", Decision{Action: DecideRetry}); err == nil {
		t.Fatal("retrying a node that has not failed was accepted")
	}
	if _, err := Decide(r, "nope", Decision{Action: DecideStop}); err == nil {
		t.Fatal("deciding on an unknown node was accepted")
	}
	if _, err := Decide(r, "d", Decision{Action: DecideStop}); err != nil || r.Status != RunStopped {
		t.Fatalf("stop: %v, run %s", err, r.Status)
	}
	if got := StageDone(r, "d", Outcome{Report: "late"}); got != nil {
		t.Fatalf("a stopped run acted: %v", got)
	}
}

func TestNewRunFillsDefaultsAndRefusesUndeclaredInputs(t *testing.T) {
	def := designReview()
	def.Inputs = []Input{{Name: "tone", Default: "formal"}}
	r, err := NewRun(def, "run-2", "", true, "  write it  ", map[string]string{"tone": ""}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if r.Inputs["tone"] != "formal" || r.Task != "write it" {
		t.Fatalf("run = task %q inputs %v", r.Task, r.Inputs)
	}
	if _, err := NewRun(def, "run-3", "", true, "x", map[string]string{"nope": "1"}, time.Unix(0, 0)); err == nil {
		t.Fatal("an undeclared input was accepted")
	}
	if _, err := NewRun(def, "run-4", "", true, "  ", nil, time.Unix(0, 0)); err == nil {
		t.Fatal("an empty task was accepted")
	}
}

// branchExample is design → review (revise back to design) → two arms picked
// by design.risk → a join → a second review that can send work back to design.
func branchExample() Workflow {
	return Workflow{
		Nodes: []Node{
			node("p", KindPrompt), node("d", KindDesign), node("r1", KindReview),
			node("a", KindImplement), node("b", KindImplement), node("j", KindImplement),
			node("r2", KindReview),
		},
		Edges: []Edge{
			edge("p", "d"), edge("d", "r1"), revise("r1", "d"),
			{From: "r1", To: "a", When: `d.risk == "high"`},
			{From: "r1", To: "b", When: `d.risk == "low"`},
			edge("a", "j"), edge("b", "j"), edge("j", "r2"), revise("r2", "d"),
		},
	}
}

func TestRunBranchSkipsTheUntakenArm(t *testing.T) {
	r := newTestRun(t, branchExample())
	Start(r)
	StageDone(r, "d", Outcome{Report: "v1", Vars: map[string]string{"risk": "high"}})
	acts := StageDone(r, "r1", Outcome{Report: "<verdict>APPROVE</verdict>"})
	if got := actionsOf(acts); !reflect.DeepEqual(got, []string{"start:a"}) {
		t.Fatalf("approve with high risk = %v", got)
	}
	if r.Nodes["b"].Status != StatusSkipped {
		t.Fatalf("untaken arm = %s, want skipped", r.Nodes["b"].Status)
	}
	if got := actionsOf(StageDone(r, "a", Outcome{Report: "built"})); !reflect.DeepEqual(got, []string{"start:j"}) {
		t.Fatalf("join after one taken arm = %v", got)
	}
}

func TestRunRevisionBringsASkippedArmBackToPending(t *testing.T) {
	r := newTestRun(t, branchExample())
	Start(r)
	StageDone(r, "d", Outcome{Report: "v1", Vars: map[string]string{"risk": "low"}})
	StageDone(r, "r1", Outcome{Report: "<verdict>APPROVE</verdict>"})
	if r.Nodes["a"].Status != StatusSkipped {
		t.Fatalf("arm a = %s, want skipped", r.Nodes["a"].Status)
	}
	StageDone(r, "b", Outcome{Report: "built"})
	if r.Nodes["j"].Status != StatusRunning {
		t.Fatalf("join = %s, want running", r.Nodes["j"].Status)
	}
	StageDone(r, "j", Outcome{Report: "joined"})
	acts := StageDone(r, "r2", Outcome{Report: "<verdict>REVISE</verdict>"})
	if got := actionsOf(acts); !reflect.DeepEqual(got, []string{"revise:d"}) {
		t.Fatalf("revise = %v", got)
	}
	if r.Nodes["a"].Status != StatusPending || r.Nodes["b"].Status != StatusPending {
		t.Fatalf("arms after revise: a %s, b %s; want pending", r.Nodes["a"].Status, r.Nodes["b"].Status)
	}

	// The design now says high risk: the other arm runs this time.
	StageDone(r, "d", Outcome{Report: "v2", Vars: map[string]string{"risk": "high"}})
	if got := actionsOf(StageDone(r, "r1", Outcome{Report: "<verdict>APPROVE</verdict>"})); !reflect.DeepEqual(got, []string{"start:a"}) {
		t.Fatalf("second approve = %v", got)
	}
	if r.Nodes["b"].Status != StatusSkipped {
		t.Fatalf("arm b = %s, want skipped", r.Nodes["b"].Status)
	}
}

// compareExample is two builds judged by a pick compare, whose winner feeds a build.
func compareExample(mode Mode) Workflow {
	c := node("c", KindCompare)
	c.Mode = mode
	return Workflow{
		Nodes: []Node{node("p", KindPrompt), node("a", KindImplement), node("b", KindImplement), c, node("x", KindImplement)},
		Edges: []Edge{edge("p", "a"), edge("p", "b"), edge("a", "c"), edge("b", "c"), edge("c", "x")},
	}
}

func TestParseWinnerTakesTheLastTag(t *testing.T) {
	got := ParseWinner("Leaning <winner>a</winner>, but on reflection <winner> B </winner>")
	if got != "b" {
		t.Fatalf("ParseWinner = %q, want b", got)
	}
	if ParseWinner("no tag here") != "" {
		t.Fatal("a reply without a tag names no winner")
	}
}

func TestRunComparePickStartsTheWinnersDownstreamWork(t *testing.T) {
	r := newTestRun(t, compareExample(ModePick))
	Start(r)
	StageDone(r, "a", Outcome{Report: "a built"})
	if got := actionsOf(StageDone(r, "b", Outcome{Report: "b built"})); !reflect.DeepEqual(got, []string{"start:c"}) {
		t.Fatalf("both candidates done = %v, want the compare to start", got)
	}
	if got := actionsOf(StageDone(r, "c", Outcome{Report: "<winner>b</winner>", Winner: ParseWinner("<winner>b</winner>")})); !reflect.DeepEqual(got, []string{"start:x"}) {
		t.Fatalf("pick = %v, want the downstream build to start", got)
	}
	if r.Nodes["c"].Winner != "b" {
		t.Fatalf("winner = %q, want b", r.Nodes["c"].Winner)
	}
	if got := r.Taken("x"); !reflect.DeepEqual(got, []string{"c"}) {
		t.Fatalf("downstream takes %v, want the compare", got)
	}
}

func TestRunCompareWithoutAWinnerWaitsForAHumanPick(t *testing.T) {
	r := newTestRun(t, compareExample(ModePick))
	Start(r)
	StageDone(r, "a", Outcome{Report: "a"})
	StageDone(r, "b", Outcome{Report: "b"})
	if got := actionsOf(StageDone(r, "c", Outcome{Report: "I cannot tell"})); !reflect.DeepEqual(got, []string{"pause:c"}) {
		t.Fatalf("no winner = %v, want a pause", got)
	}
	if _, err := Decide(r, "c", Decision{Action: DecidePick, Text: "nope"}); err == nil {
		t.Fatal("a pick must name a candidate")
	}
	acts, err := Decide(r, "c", Decision{Action: DecidePick, Text: "a"})
	if err != nil || !reflect.DeepEqual(actionsOf(acts), []string{"start:x"}) {
		t.Fatalf("human pick = %v, %v", actionsOf(acts), err)
	}
	if r.Nodes["c"].Winner != "a" || r.Nodes["c"].Note != "picked by a human" {
		t.Fatalf("compare = winner %q note %q", r.Nodes["c"].Winner, r.Nodes["c"].Note)
	}
}

func TestRunCompareWithOneTakenCandidatePassesThrough(t *testing.T) {
	def := compareExample(ModePick)
	// Only a's arrow is taken: the compare has nothing to judge and passes a through.
	for i, e := range def.Edges {
		if e.From == "b" {
			def.Edges[i].When = `task == "never"`
		}
	}
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "a", Outcome{Report: "a"})
	acts := StageDone(r, "b", Outcome{Report: "b"})
	if got := actionsOf(acts); !reflect.DeepEqual(got, []string{"start:x"}) {
		t.Fatalf("one candidate = %v, want the downstream build straight away", got)
	}
	if r.Nodes["c"].Status != StatusDone || r.Nodes["c"].Winner != "a" {
		t.Fatalf("compare = %s winner %q, want done with a", r.Nodes["c"].Status, r.Nodes["c"].Winner)
	}
}

func TestRunMergeCompareWinsItself(t *testing.T) {
	r := newTestRun(t, compareExample(ModeMerge))
	Start(r)
	StageDone(r, "a", Outcome{Report: "a"})
	StageDone(r, "b", Outcome{Report: "b"})
	if got := actionsOf(StageDone(r, "c", Outcome{Report: "merged"})); !reflect.DeepEqual(got, []string{"start:x"}) {
		t.Fatalf("merge done = %v", got)
	}
	if r.Nodes["c"].Winner != "c" {
		t.Fatalf("a merge's branch is its own: winner %q", r.Nodes["c"].Winner)
	}
}
