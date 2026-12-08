package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// reviewLenses give each reviewer of a multi-agent review a different focus, so
// the notes cover different ground instead of repeating one reading.
var reviewLenses = []string{
	"Correctness: trace the changed code paths. Look for logic errors, nil or zero values, broken invariants and wrong edge-case handling.",
	"Regressions and tests: check what the change breaks in its callers and existing behaviour, and which new behaviour has no test.",
	"Safety: look for unsafe input handling, data loss, concurrency hazards, resource leaks and anything that is hard to undo.",
	"Fit: check the change against the codebase's existing patterns, and whether it is the smallest change that solves the problem.",
}

// reviewerResult is one reviewer's notes, or why it has none.
type reviewerResult struct {
	Name    string
	Focus   string
	Notes   string
	Failure string
}

// runInterviewReviewers reads the pull request with n reviewers at once, each
// under its own focus. They run on the solo runtime, read-only, and never post
// to the transcript; the notes they return are rendered for the solo agent's
// ingestion prompt. A reviewer that fails costs only its own notes, so the
// turn goes on with what came back.
func (o *Orchestrator) runInterviewReviewers(ctx context.Context, threadID contracts.ThreadID, anchor contracts.AgentID, rt contracts.LeadRuntime, branch gitdiff.BranchView, n int, rules string) (string, error) {
	n = min(n, contracts.MaxReviewAgents)
	results := make([]reviewerResult, n)
	tasks := make([]contracts.DispatchTask, n)
	for i := range results {
		name := fmt.Sprintf("reviewer-%d", i+1)
		results[i] = reviewerResult{Name: name, Focus: reviewLenses[i%len(reviewLenses)]}
		tasks[i] = contracts.DispatchTask{
			AgentID:       contracts.AgentID(fmt.Sprintf("agent-review-%d", i+1)),
			ParentAgentID: anchor,
			Name:          name,
			Role:          contracts.RoleReviewer,
			Task:          "Review the pull request",
			Harness:       rt.Harness,
			Model:         rt.Model,
		}
	}
	if err := o.runner.Dispatch(ctx, threadID, tasks); err != nil {
		return "", err
	}

	// Each reviewer is its own one-shot session. None sees another's notes:
	// independent readings are the point.
	var wg sync.WaitGroup
	sem := make(chan struct{}, o.runner.concurrency())
	for i := range results {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			prompt := buildReviewerPrompt(branch, results[i].Focus, rules)
			results[i].Notes, results[i].Failure = o.runDraftAgent(ctx, threadID, tasks[i], rt, contracts.RoleReviewer, "notes", prompt, nil)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return reviewNotes(results), nil
}

// buildReviewerPrompt frames one reviewer: the user's review rules, the pull
// request, its focus, and what a note looks like. Reviewers report issues only;
// the solo agent writes the review the human reads.
func buildReviewerPrompt(branch gitdiff.BranchView, focus, rules string) string {
	var b strings.Builder
	b.WriteString(`You are one of several reviewers reading this pull request in parallel. Each reviewer has a different focus. A solo agent merges your notes into the review a human reads, so report only what you can defend.

Ground rules:
- Read only. Do not edit files, commit, or change git state. Running tests and read-only git commands is fine.
- Cite every issue as file:line in the branch's version of the file.`)
	b.WriteString(reviewRulesSection(rules))
	writePullRequest(&b, branch, true)
	b.WriteString("\n## Your focus\n")
	b.WriteString(focus)
	b.WriteString(`

## Report
A short list of the real issues in your focus, one per item: severity (high, medium, low or nit), file:line, a short title, then what is wrong, why it matters and the fix you would make. If you find none, say "No issues in this focus." Do not write a summary.`)
	return b.String()
}

// reviewNotes renders the reviewers' notes as the section the ingestion prompt
// carries. A reviewer that returned nothing is named with why, so the solo agent
// knows what it did not get.
func reviewNotes(results []reviewerResult) string {
	var b strings.Builder
	b.WriteString("\n## Reviewer notes\n")
	b.WriteString("Reviewers read this pull request in parallel before you, each with a different focus. Check every note against the code yourself: keep what holds, merge duplicates, and add what they missed. Your Findings block is the only findings list the human sees.\n")
	for _, r := range results {
		fmt.Fprintf(&b, "\n### %s (%s)\n", r.Name, r.Focus)
		if r.Failure != "" {
			fmt.Fprintf(&b, "No notes: %s.\n", r.Failure)
			continue
		}
		notes := strings.TrimSpace(r.Notes)
		if len(notes) > maxReviewerNotes {
			notes = clipLines(notes, maxReviewerNotes) + "\n(the rest of these notes was cut to fit the prompt)"
		}
		b.WriteString(notes)
		b.WriteString("\n")
	}
	return b.String()
}

// maxReviewerNotes caps one reviewer's notes in the ingestion prompt, so that
// four reviewers cannot take the room the diff needs under promptArgLimit.
const maxReviewerNotes = 24_000
