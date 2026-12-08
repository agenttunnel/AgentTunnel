package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// Every driver passes the interview prompt as one argument, so an ingestion
// prompt must stay under the argument limit however large the diff, the rules
// and the reviewers' notes are.
func TestIngestionPromptFitsOneArgument(t *testing.T) {
	branch := gitdiff.BranchView{
		Branch: "feature", Base: "main", Stat: "1 file",
		Diff:    strings.Repeat("+ a changed line of code\n", 5000),
		Clipped: true,
	}
	results := make([]reviewerResult, 4)
	for i := range results {
		results[i] = reviewerResult{
			Name: "reviewer", Focus: reviewLenses[i%len(reviewLenses)],
			Notes: strings.Repeat("a finding about the change\n", 20_000),
		}
	}
	rules := strings.Repeat("keep functions small. ", 200)

	prompt := BuildInterviewPrompt(branch, true, "", "Ingest the pull request.", nil, false, rules, reviewNotes(results))

	if len(prompt) > promptArgLimit {
		t.Fatalf("ingestion prompt is %d bytes, want at most %d", len(prompt), promptArgLimit)
	}
	if !strings.Contains(prompt, "The diff was clipped") {
		t.Fatal("the shortened diff lost its clipped hint")
	}
	if !strings.Contains(prompt, "## Reviewer notes") || !strings.Contains(prompt, "cut to fit the prompt") {
		t.Fatal("reviewer notes are missing or were not marked as cut")
	}
	if !strings.Contains(prompt, "## Findings") || !strings.Contains(prompt, "keep functions small.") {
		t.Fatal("the ingestion instructions or the review rules were dropped")
	}
}

// A prompt that already fits keeps the diff as the branch read it.
func TestInterviewPromptKeepsASmallDiff(t *testing.T) {
	branch := gitdiff.BranchView{Branch: "feature", Base: "main", Stat: "1 file", Diff: "+one line\n"}

	prompt := BuildInterviewPrompt(branch, true, "", "Ingest the pull request.", nil, false, "", "")

	if !strings.Contains(prompt, "+one line\n```") {
		t.Fatal("a small diff was changed")
	}
	if strings.Contains(prompt, "The diff was clipped") {
		t.Fatal("a small diff was marked as clipped")
	}
}
