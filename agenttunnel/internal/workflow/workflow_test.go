package workflow

import (
	"strings"
	"testing"
)

// node and edge keep the test graphs short.
func node(id string, kind Kind) Node { return Node{ID: id, Key: id, Kind: kind, Label: id} }
func edge(from, to string) Edge      { return Edge{From: from, To: to} }
func revise(from, to string) Edge    { return Edge{From: from, To: to, Revise: true} }

// designReview is prompt → design → review, with the review revising the design.
func designReview() Workflow {
	return Workflow{
		Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), node("r", KindReview)},
		Edges: []Edge{edge("p", "d"), edge("d", "r"), revise("r", "d")},
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		w    Workflow
		want string // substring of the expected error, "" for valid
	}{
		{name: "design-review loop", w: designReview()},
		{
			name: "cycle with no revise edge",
			w: Workflow{
				Nodes: []Node{node("p", KindPrompt), node("a", KindImplement), node("b", KindImplement)},
				Edges: []Edge{edge("p", "a"), edge("a", "b"), edge("b", "a")},
			},
			want: "loop that no revise edge closes",
		},
		{
			name: "two prompt nodes",
			w: Workflow{
				Nodes: []Node{node("p", KindPrompt), node("q", KindPrompt), node("d", KindDesign)},
				Edges: []Edge{edge("p", "d")},
			},
			want: "exactly one prompt",
		},
		{
			name: "context points at output",
			w: Workflow{
				Nodes: []Node{
					node("p", KindPrompt),
					node("d", KindDesign),
					{ID: "c", Key: "c", Kind: KindContext, Source: &Source{Type: "url", Ref: "https://example.com"}},
					node("o", KindOutput),
				},
				Edges: []Edge{edge("p", "d"), edge("d", "o"), edge("c", "o")},
			},
			want: "points only at a stage",
		},
		{
			name: "review with two upstreams",
			w: Workflow{
				Nodes: []Node{node("p", KindPrompt), node("a", KindDesign), node("b", KindPlan), node("r", KindReview)},
				Edges: []Edge{edge("p", "a"), edge("p", "b"), edge("a", "r"), edge("b", "r")},
			},
			want: "exactly one upstream",
		},
		{
			name: "revise from implement",
			w: Workflow{
				Nodes: []Node{node("p", KindPrompt), node("i", KindImplement), node("j", KindImplement)},
				Edges: []Edge{edge("p", "i"), edge("i", "j"), revise("i", "j")},
			},
			want: "only a review or a human gate can revise",
		},
		{
			name: "revise edge back at itself",
			w: Workflow{
				Nodes: []Node{node("p", KindPrompt), node("d", KindDesign), node("r", KindReview)},
				Edges: []Edge{edge("p", "d"), edge("d", "r"), revise("r", "r")},
			},
			want: "cannot point at itself",
		},
		{
			name: "compare needs two candidates",
			w: Workflow{
				Nodes: []Node{node("p", KindPrompt), node("a", KindImplement), node("c", KindCompare)},
				Edges: []Edge{edge("p", "a"), edge("a", "c")},
			},
			want: "at least two upstream candidates",
		},
		{
			name: "output takes no arrow from a human gate",
			w: Workflow{
				Nodes: []Node{node("p", KindPrompt), node("h", KindHuman), node("o", KindOutput)},
				Edges: []Edge{edge("p", "h"), edge("h", "o")},
			},
			want: "takes arrows only from a stage",
		},
		{
			name: "context without a source",
			w: Workflow{
				Nodes: []Node{node("p", KindPrompt), {ID: "c", Key: "c", Kind: KindContext}, node("d", KindDesign)},
				Edges: []Edge{edge("p", "d"), edge("c", "d")},
			},
			want: "has no source",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.w)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestValidateKeys(t *testing.T) {
	dup := designReview()
	dup.Nodes[2].Key = "d"
	if err := Validate(dup); err == nil || !strings.Contains(err.Error(), "used by two nodes") {
		t.Fatalf("duplicate key: %v", err)
	}
	bad := designReview()
	bad.Nodes[1].Key = "Design Stage"
	if err := Validate(bad); err == nil || !strings.Contains(err.Error(), "needs a key") {
		t.Fatalf("bad key: %v", err)
	}
	reserved := designReview()
	reserved.Nodes[1].Key = "task"
	if err := Validate(reserved); err == nil {
		t.Fatal("reserved key task was accepted")
	}
}

func TestValidateRejectsTemplateRefsThatCannotRender(t *testing.T) {
	ok := Workflow{
		Inputs: []Input{{Name: "tone"}},
		Nodes: []Node{
			{ID: "p", Key: "p", Kind: KindPrompt, Prompt: "Task {{task}} in {{input.tone}}"},
			{ID: "d", Key: "design", Kind: KindDesign, Instructions: "Keep the {{design.risk}} note"},
		},
		Edges: []Edge{edge("p", "d")},
	}
	// A stage may read its own key's variables and the task and declared inputs.
	if err := Validate(ok); err != nil {
		t.Fatalf("a valid template was refused: %v", err)
	}

	bad := ok
	bad.Nodes = append([]Node(nil), ok.Nodes...)
	bad.Nodes[0].Prompt = "Task {{task}} in {{input.color}}"
	if err := Validate(bad); err == nil || !strings.Contains(err.Error(), `"color"`) {
		t.Fatalf("undeclared input in the prompt = %v", err)
	}

	stranger := ok
	stranger.Nodes = append([]Node(nil), ok.Nodes...)
	stranger.Nodes[1].Instructions = "Use {{plan.steps}}"
	if err := Validate(stranger); err == nil {
		t.Fatal("a variable of a stage that is not before this one was accepted")
	}
}
