package workflow

// Reviews answer with a verdict marker; the template's review instruction asks
// for it, so every built-in review ends the same way.
const reviewInstructions = "Review this stage against the task. End your reply with <verdict>APPROVE</verdict> when it is ready, or <verdict>REVISE</verdict> and list what must change."

// Template is the built-in workflow a fresh store starts with: design, review,
// plan, review, implement, review. Each review sends work back to the stage it
// reviews, and the prompt is the task itself.
func Template() Workflow {
	return Workflow{
		Name: "Design → Review → Plan → Review → Implement → Review",
		Nodes: []Node{
			{ID: "prompt", Key: "prompt", Kind: KindPrompt, Label: "Task", X: 0, Y: 120, Prompt: "{{task}}"},
			{ID: "design", Key: "design", Kind: KindDesign, Label: "Design", X: 220, Y: 120,
				Instructions: "Draft the design for the task. Draw the architecture as mermaid diagrams."},
			{ID: "review-design", Key: "review-design", Kind: KindReview, Label: "Review design", X: 440, Y: 120,
				MaxLoops: 3, Instructions: reviewInstructions},
			{ID: "plan", Key: "plan", Kind: KindPlan, Label: "Plan", X: 660, Y: 120,
				Instructions: "Turn the approved design into a plan with ordered, verifiable steps. Keep the diagrams."},
			{ID: "review-plan", Key: "review-plan", Kind: KindReview, Label: "Review plan", X: 880, Y: 120,
				MaxLoops: 3, Instructions: reviewInstructions},
			{ID: "implement", Key: "implement", Kind: KindImplement, Label: "Implement", X: 1100, Y: 120,
				Instructions: "Implement the approved plan step by step. Verify each step and report what changed."},
			{ID: "review-build", Key: "review-build", Kind: KindReview, Label: "Review build", X: 1320, Y: 120,
				MaxLoops: 3, Instructions: reviewInstructions},
		},
		Edges: []Edge{
			{From: "prompt", To: "design"},
			{From: "design", To: "review-design"},
			{From: "review-design", To: "design", Revise: true},
			{From: "review-design", To: "plan"},
			{From: "plan", To: "review-plan"},
			{From: "review-plan", To: "plan", Revise: true},
			{From: "review-plan", To: "implement"},
			{From: "implement", To: "review-build"},
			{From: "review-build", To: "implement", Revise: true},
		},
	}
}
