package workflow

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// planBuild is prompt → plan → implement.
func planBuild() Workflow {
	return Workflow{
		Nodes: []Node{node("p", KindPrompt), node("pl", KindPlan), node("i", KindImplement)},
		Edges: []Edge{edge("p", "pl"), edge("pl", "i")},
	}
}

func TestEditAddsAStepAfterTheRunningOne(t *testing.T) {
	r := newTestRun(t, planBuild())
	Start(r)

	// While the plan runs, a review goes in after the build.
	def := planBuild()
	def.Nodes = append(def.Nodes, node("rv", KindReview))
	def.Edges = append(def.Edges, edge("i", "rv"))
	acts, err := Edit(r, def)
	if err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if len(acts) != 0 {
		t.Fatalf("edit = %v, want nothing new to start", actionsOf(acts))
	}
	if r.Nodes["rv"] == nil || r.Nodes["rv"].Status != StatusPending {
		t.Fatalf("new review = %+v, want pending", r.Nodes["rv"])
	}
	StageDone(r, "pl", Outcome{Report: "plan"})
	if got := actionsOf(StageDone(r, "i", Outcome{Report: "built"})); !reflect.DeepEqual(got, []string{"start:rv"}) {
		t.Fatalf("build done = %v, want the added review to start", got)
	}
}

func TestEditRemovingTheLastPendingStepFinishesTheRun(t *testing.T) {
	r := newTestRun(t, planBuild())
	Start(r)
	StageDone(r, "pl", Outcome{Report: "plan"})
	// The build is running; it can't go. A pending step after it can.
	def := planBuild()
	def.Nodes = append(def.Nodes, node("rv", KindReview))
	def.Edges = append(def.Edges, edge("i", "rv"))
	if _, err := Edit(r, def); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := Edit(r, planBuild()); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, ok := r.Nodes["rv"]; ok {
		t.Fatal("removed step still has a node run")
	}
	if got := actionsOf(StageDone(r, "i", Outcome{Report: "built"})); !reflect.DeepEqual(got, []string{"finish:"}) {
		t.Fatalf("build done = %v, want the run to finish", got)
	}
}

func TestEditStartsAStepWhoseInputsHaveSettled(t *testing.T) {
	r := newTestRun(t, planBuild())
	Start(r)
	// A second build off the prompt is ready the moment it is drawn.
	def := planBuild()
	def.Nodes = append(def.Nodes, node("i2", KindImplement))
	def.Edges = append(def.Edges, edge("p", "i2"))
	acts, err := Edit(r, def)
	if err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if got := actionsOf(acts); !reflect.DeepEqual(got, []string{"start:i2"}) {
		t.Fatalf("edit = %v, want the new build to start", got)
	}
	if r.Nodes["i2"].Status != StatusRunning {
		t.Fatalf("new build = %s, want running", r.Nodes["i2"].Status)
	}
}

func TestEditRefusesToRewriteHistory(t *testing.T) {
	cases := map[string]struct {
		edit func(*Workflow)
		want string
	}{
		"remove a running step": {
			edit: func(w *Workflow) {
				w.Nodes = []Node{node("p", KindPrompt), node("i", KindImplement)}
				w.Edges = []Edge{edge("p", "i")}
			},
			want: "can't be removed",
		},
		"change a running step's kind": {
			edit: func(w *Workflow) { w.Nodes[1].Kind = KindDesign },
			want: "kind can't change",
		},
		"change a running step's key": {
			edit: func(w *Workflow) { w.Nodes[1].Key = "planner" },
			want: "key can't change",
		},
		"insert a step before a running one": {
			edit: func(w *Workflow) {
				w.Nodes = append(w.Nodes, node("d", KindDesign))
				w.Edges = []Edge{edge("p", "d"), edge("d", "pl"), edge("pl", "i")}
			},
			want: "can't be added before it",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTestRun(t, planBuild())
			Start(r)
			def := planBuild()
			c.edit(&def)
			_, err := Edit(r, def)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if !reflect.DeepEqual(r.Def, mustRunDef(t)) {
				t.Fatal("a refused edit changed the run")
			}
		})
	}
}

func mustRunDef(t *testing.T) Workflow {
	t.Helper()
	return newTestRun(t, planBuild()).Def
}

func TestEditKeepsInputValuesAndTheWorkflowID(t *testing.T) {
	def := planBuild()
	def.ID = "wf-1"
	def.Inputs = []Input{{Name: "lang", Default: "go"}}
	r, err := NewRun(def, "run-1", "p1", false, "task", map[string]string{"lang": "rust"}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	Start(r)
	next := planBuild()
	next.Inputs = []Input{{Name: "lang", Default: "go"}, {Name: "style", Default: "terse"}}
	if _, err := Edit(r, next); err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if r.Def.ID != "wf-1" {
		t.Fatalf("workflow id = %q, want it kept", r.Def.ID)
	}
	if want := map[string]string{"lang": "rust", "style": "terse"}; !reflect.DeepEqual(r.Inputs, want) {
		t.Fatalf("inputs = %v, want %v", r.Inputs, want)
	}
}

func TestEditRefusesAFinishedRun(t *testing.T) {
	r := newTestRun(t, planBuild())
	Start(r)
	Stop(r)
	if _, err := Edit(r, planBuild()); err == nil {
		t.Fatal("editing a stopped run succeeded")
	}
}

func TestEditKeepsTheLoopArrowOfANodeAtItsCap(t *testing.T) {
	def := loopExample(loop("i", "d", "", 1))
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "d", Outcome{Report: "v1"})
	StageDone(r, "i", Outcome{Report: "fails"}) // loop 1 of 1
	StageDone(r, "d", Outcome{Report: "v2"})
	StageDone(r, "i", Outcome{Report: "still fails"})
	if !r.Nodes["i"].LoopCap {
		t.Fatalf("implement = %+v, want waiting at its loop cap", r.Nodes["i"])
	}
	// The human answers through the loop arrow, so it can't be taken away.
	cut := loopExample(loop("i", "d", "", 1))
	cut.Edges = cut.Edges[:3]
	if _, err := Edit(r, cut); err == nil || !strings.Contains(err.Error(), "loop arrow") {
		t.Fatalf("err = %v, want the loop arrow kept", err)
	}
	if _, err := Decide(r, "i", Decision{Action: DecideRevise, Text: "try again"}); err != nil {
		t.Fatalf("revise at the cap: %v", err)
	}
}
