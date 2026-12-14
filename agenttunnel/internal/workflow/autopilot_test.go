package workflow

import (
	"reflect"
	"strings"
	"testing"
)

// gateExample is prompt → design → autopilot gate → implement.
func gateExample(options ...Option) Workflow {
	g := node("g", KindAutopilot)
	g.Criteria = "Continue only if the design names its risks"
	g.Options = options
	return Workflow{
		Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), g, node("i", KindImplement)},
		Edges: []Edge{edge("p", "d"), edge("d", "g"), edge("g", "i")},
	}
}

func TestAutopilotContinueStartsWhatFollows(t *testing.T) {
	r := newTestRun(t, gateExample())
	Start(r)
	if got := actionsOf(StageDone(r, "d", Outcome{Report: "design"})); !reflect.DeepEqual(got, []string{"start:g"}) {
		t.Fatalf("design done = %v, want the decision asked", got)
	}
	got := actionsOf(StageDone(r, "g", Outcome{Verdict: OptionContinue, Note: "Autopilot chose continue"}))
	if !reflect.DeepEqual(got, []string{"start:i"}) || r.Nodes["g"].Verdict != OptionContinue {
		t.Fatalf("continue = %v verdict %q", got, r.Nodes["g"].Verdict)
	}
}

func TestAutopilotStopSkipsTheRestAndEndsTheRun(t *testing.T) {
	r := newTestRun(t, gateExample())
	Start(r)
	StageDone(r, "d", Outcome{})
	got := actionsOf(StageDone(r, "g", Outcome{Verdict: OptionStop}))
	if !reflect.DeepEqual(got, []string{"finish:"}) || r.Nodes["i"].Status != StatusSkipped || r.Status != RunDone {
		t.Fatalf("stop = %v, implement %s, run %s", got, r.Nodes["i"].Status, r.Status)
	}
}

func TestAutopilotWithoutAnAnswerWaitsForAHumanPick(t *testing.T) {
	r := newTestRun(t, gateExample())
	Start(r)
	StageDone(r, "d", Outcome{})
	got := actionsOf(StageDone(r, "g", Outcome{Verdict: "maybe", Note: "could not decide"}))
	if !reflect.DeepEqual(got, []string{"pause:g"}) || r.Nodes["g"].Status != StatusWaiting || r.Nodes["g"].Verdict != "" {
		t.Fatalf("no answer = %v, gate %+v", got, r.Nodes["g"])
	}
	if _, err := Decide(r, "g", Decision{Action: DecidePick, Text: "maybe"}); err == nil {
		t.Fatal("a pick outside the options was accepted")
	}
	acts, err := Decide(r, "g", Decision{Action: DecidePick, Text: OptionContinue})
	if err != nil || !reflect.DeepEqual(actionsOf(acts), []string{"start:i"}) {
		t.Fatalf("human pick = %v, %v", actionsOf(acts), err)
	}
}

func TestAutopilotOptionsBranchTheRun(t *testing.T) {
	def := gateExample(Option{Name: "ship"}, Option{Name: "fix"})
	def.Nodes = append(def.Nodes, node("f", KindImplement))
	def.Edges = []Edge{
		edge("p", "d"), edge("d", "g"),
		{From: "g", To: "i", When: `g.verdict == "ship"`},
		{From: "g", To: "f", When: `g.verdict == "fix"`},
	}
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "d", Outcome{})
	got := actionsOf(StageDone(r, "g", Outcome{Verdict: "fix"}))
	if !reflect.DeepEqual(got, []string{"start:f"}) || r.Nodes["i"].Status != StatusSkipped {
		t.Fatalf("fix = %v, ship arm %s", got, r.Nodes["i"].Status)
	}
}

func TestValidateAutopilotNeedsARuleAndSaneOptions(t *testing.T) {
	cases := map[string]func(*Node){
		"needs a rule":      func(n *Node) { n.Criteria = " " },
		"between 2 and":     func(n *Node) { n.Options = []Option{{Name: "only"}} },
		"lowercase letters": func(n *Node) { n.Options = []Option{{Name: "Ship"}, {Name: "fix"}} },
		"twice":             func(n *Node) { n.Options = []Option{{Name: "fix"}, {Name: "fix"}} },
		"is not the task":   func(n *Node) { n.Criteria = "Continue if {{later.x}} holds" },
	}
	for want, mutate := range cases {
		def := gateExample()
		mutate(&def.Nodes[2])
		if err := Validate(def); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: Validate = %v", want, err)
		}
	}
	if err := Validate(gateExample(Option{Name: "ship"}, Option{Name: "fix"})); err != nil {
		t.Fatalf("a valid decision was refused: %v", err)
	}
}
