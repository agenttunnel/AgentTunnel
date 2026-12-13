package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// twoRequests is a review of pull requests 7 and 8, each with its own diff.
func twoRequests(diffA, diffB string) []pullRequest {
	return []pullRequest{
		{Number: 7, URL: "https://github.com/o/r/pull/7", Dir: "/wt/7", View: gitdiff.BranchView{Branch: "pr7", Base: "origin/main", Stat: "a | 1 +", Diff: diffA}},
		{Number: 8, URL: "https://github.com/o/r/pull/8", Dir: "/wt/8", View: gitdiff.BranchView{Branch: "pr8", Base: "origin/main", Stat: "b | 1 +", Diff: diffB}},
	}
}

// A review of several requests carries every request: its number, its
// checkout and its diff, and asks for the review as one change with each
// finding naming its request.
func TestInterviewPromptHoldsEveryRequest(t *testing.T) {
	prompt := BuildInterviewPrompt(twoRequests("+change in seven\n", "+change in eight\n"), true, "", "Ingest.", nil, false, "", "")

	for _, want := range []string{
		"## The pull requests", "### PR #7 https://github.com/o/r/pull/7", "Checkout: /wt/7",
		"+change in seven", "### PR #8 https://github.com/o/r/pull/8", "Checkout: /wt/8", "+change in eight",
		"## Reviewing the pull requests together", `"pr"`, "an issue that needs changes in two requests",
	} {
		if !strings.Contains(strings.ToLower(prompt), strings.ToLower(want)) {
			t.Fatalf("multi-request prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "## The pull request\n") {
		t.Fatal("several requests were written as one pull request")
	}
}

// One request reads exactly as it always did: no requests section, no pr
// instruction, and the single-request header.
func TestSingleRequestPromptIsUnchanged(t *testing.T) {
	prompt := BuildInterviewPrompt(one(gitdiff.BranchView{Branch: "pr", Base: "main", Diff: "+x\n"}), false, "", "Ask.", nil, true, "", "")

	for _, banned := range []string{"## The pull requests", "Reviewing the pull requests together", "Checkouts:", "several pull requests"} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("single-request prompt carries %q", banned)
		}
	}
	if !strings.Contains(prompt, "## The pull request\nBranch pr, compared with main.\nThe working directory holds the branch's code.") {
		t.Fatalf("single-request section changed:\n%s", prompt)
	}
}

// The argument limit is shared across requests: every diff gives up a share,
// and every request still appears in a prompt that fits.
func TestInterviewPromptSharesTheLimitAcrossRequests(t *testing.T) {
	big := strings.Repeat("+ a changed line of code\n", 20_000)
	results := reviewerNotesFixture(15_000)

	prompt := BuildInterviewPrompt(twoRequests(big, big), true, "", "Ingest.", nil, false, "", reviewNotes(results))

	if len(prompt) > promptArgLimit {
		t.Fatalf("prompt is %d bytes, want at most %d", len(prompt), promptArgLimit)
	}
	for _, want := range []string{"### PR #7", "### PR #8", "The diff was clipped"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("clipped prompt lacks %q", want)
		}
	}
	for _, r := range results {
		if !strings.Contains(prompt, strings.TrimSpace(r.Notes)) {
			t.Fatalf("%s's notes were cut", r.Name)
		}
	}
}

// Each reviewer of a multi-request review gets every request too, with the
// PR-number instruction for its report.
func TestReviewerPromptHoldsEveryRequest(t *testing.T) {
	p := buildReviewerPrompt(twoRequests("+change in seven\n", "+change in eight\n"), reviewLenses[0], "")

	for _, want := range []string{"+change in seven", "+change in eight", "### PR #8", "Start each item with the PR number"} {
		if !strings.Contains(p, want) {
			t.Fatalf("reviewer prompt lacks %q:\n%s", want, p)
		}
	}
}

// A long diff beside a short one gives way alone: the short diff stays whole, and
// the prompt still fits the argument limit.
func TestLongDiffGivesWayBeforeShortOne(t *testing.T) {
	long := strings.Repeat("+ a changed line of code\n", 6_000) // 150,000 bytes
	short := "+ TINY-MARKER a small change\n"

	prompt := BuildInterviewPrompt(twoRequests(long, short), false, "", "Ask.", nil, false, "", "")

	if len(prompt) > promptArgLimit {
		t.Fatalf("prompt is %d bytes, want at most %d", len(prompt), promptArgLimit)
	}
	if !strings.Contains(prompt, "TINY-MARKER") {
		t.Fatal("the short diff was dropped while the long one could give way")
	}
}
