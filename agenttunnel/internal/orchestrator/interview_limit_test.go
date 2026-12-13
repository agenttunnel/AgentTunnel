package orchestrator

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// reviewerNotesFixture returns four reviewers' notes of about size bytes each,
// every one ending in a marker so a test can tell whether it arrived whole.
func reviewerNotesFixture(size int) []reviewerResult {
	results := make([]reviewerResult, 4)
	for i := range results {
		name := fmt.Sprintf("reviewer-%d", i+1)
		body := strings.Repeat("- medium: a finding about the change, file.go:12\n", size/48+1)
		results[i] = reviewerResult{
			Name: name, Focus: reviewLenses[i%len(reviewLenses)],
			Notes: body + "END OF " + name + "\n",
		}
	}
	return results
}

// Every driver passes the interview prompt as one argument, so an ingestion
// prompt must stay under the argument limit however large the diff and the
// rules are. Realistic reviewer notes arrive whole.
func TestIngestionPromptFitsOneArgument(t *testing.T) {
	branch := gitdiff.BranchView{
		Branch: "feature", Base: "main", Stat: "1 file",
		Diff:    strings.Repeat("+ a changed line of code\n", 20_000),
		Clipped: true,
	}
	results := reviewerNotesFixture(15_000)
	rules := strings.Repeat("keep functions small. ", 200)

	prompt := BuildInterviewPrompt(one(branch), true, "", "Ingest the pull request.", nil, false, rules, reviewNotes(results))

	if len(prompt) > promptArgLimit {
		t.Fatalf("ingestion prompt is %d bytes, want at most %d", len(prompt), promptArgLimit)
	}
	if !strings.Contains(prompt, "The diff was clipped") {
		t.Fatal("the shortened diff lost its clipped hint")
	}
	for _, r := range results {
		if !strings.Contains(prompt, strings.TrimSpace(r.Notes)) {
			t.Fatalf("%s's notes did not arrive whole", r.Name)
		}
	}
	if !strings.Contains(prompt, "## Findings") || !strings.Contains(prompt, "keep functions small.") {
		t.Fatal("the ingestion instructions or the review rules were dropped")
	}
}

// Reviewer notes are never cut, even when they alone are larger than the
// argument limit. The diff gives way, and building the prompt must not panic.
func TestOversizedReviewerNotesArriveWhole(t *testing.T) {
	branch := gitdiff.BranchView{
		Branch: "feature", Base: "main", Stat: "1 file",
		Diff: strings.Repeat("+ a changed line of code\n", 5_000),
	}
	results := reviewerNotesFixture(60_000)

	prompt := BuildInterviewPrompt(one(branch), true, "", "Ingest the pull request.", nil, false, "", reviewNotes(results))

	for _, r := range results {
		if !strings.Contains(prompt, strings.TrimSpace(r.Notes)) {
			t.Fatalf("%s's notes were cut", r.Name)
		}
	}
}

// A prompt that already fits keeps the diff as the branch read it.
func TestInterviewPromptKeepsASmallDiff(t *testing.T) {
	branch := gitdiff.BranchView{Branch: "feature", Base: "main", Stat: "1 file", Diff: "+one line\n"}

	prompt := BuildInterviewPrompt(one(branch), true, "", "Ingest the pull request.", nil, false, "", "")

	if !strings.Contains(prompt, "+one line\n```") {
		t.Fatal("a small diff was changed")
	}
	if strings.Contains(prompt, "The diff was clipped") {
		t.Fatal("a small diff was marked as clipped")
	}
}

// one is a single request holding view, for the prompts of a one-request review.
func one(view gitdiff.BranchView) []pullRequest {
	return []pullRequest{{Number: 7, URL: "https://github.com/o/r/pull/7", Dir: "/wt/7", View: view}}
}
