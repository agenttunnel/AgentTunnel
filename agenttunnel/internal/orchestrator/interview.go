package orchestrator

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// pullRequest is one request a review reads: its number and link, the checkout
// it is read from, and the view of that checkout's branch against its base.
type pullRequest struct {
	Number int
	URL    string
	Dir    string
	View   gitdiff.BranchView
}

// interviewRequests reads the diff of every request a review covers, its own
// checkout first. The diff budget is shared between them, so a review of
// several requests stays within one prompt.
func (r *Runner) interviewRequests(ctx context.Context, threadID contracts.ThreadID, state *domain.ThreadState, ingest bool) ([]pullRequest, error) {
	reqs := state.ReviewRequests()
	if len(reqs) == 0 {
		reqs = []contracts.Checkout{{URL: state.ReviewURL}}
	}
	budget := interviewDiffBudget / len(reqs)
	prs := make([]pullRequest, 0, len(reqs))
	for i, req := range reqs {
		dir, base := r.workdirFor(ctx, threadID), state.ReviewBase()
		if i > 0 {
			dir, base = worktree.Resolve(&req.Worktree, ""), req.Worktree.Base
		}
		view, err := gitdiff.Branch(ctx, dir, base, budget, ingest)
		if err != nil {
			if len(reqs) > 1 {
				return nil, fmt.Errorf("pr interview: %s: %w", req.URL, err)
			}
			return nil, fmt.Errorf("pr interview: %w", err)
		}
		prs = append(prs, pullRequest{Number: scm.RequestNumber(req.URL), URL: req.URL, Dir: dir, View: view})
	}
	return prs, nil
}

// interviewDiffBudget caps the diff placed in each interview prompt. A larger
// change is clipped and the agent reads the rest from the checkout with git.
const interviewDiffBudget = 120_000

// promptArgLimit keeps an interview prompt under Linux's limit on one argument
// (MAX_ARG_STRLEN, 128 KiB): every driver passes the prompt as an argument. The
// margin covers the Fluid UI and image notes solo.go appends after the build.
const promptArgLimit = 120_000

// clipSlack is the room left for the "diff was clipped" note when the diff is
// shortened to fit promptArgLimit.
const clipSlack = 512

// clipLines cuts text to at most max bytes, at a line boundary when it can.
func clipLines(text string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(text) <= max {
		return text
	}
	if cut := strings.LastIndexByte(text[:max], '\n'); cut >= 0 {
		return text[:cut+1]
	}
	return text[:max]
}

// ingesting reports whether the next interview turn is the ingestion turn: the
// thread has no reply from the agent yet. A failed ingestion leaves none, so
// the next turn ingests again.
func ingesting(state *domain.ThreadState) bool {
	for _, m := range state.Messages {
		if m.Author == soloName {
			return false
		}
	}
	return true
}

// interviewHeaderMulti is interviewHeader for a review of several requests:
// one change, read from a checkout per request.
const interviewHeaderMulti = `You are the only agent on this thread, and you speak for these pull requests together. They are one change split across several requests, each read from its own checkout below. A human will interview you about all of them, in the first person ("I changed...", "I chose...").

Ground rules:
- Read only. Do not edit files, commit, or change git state. Running tests and read-only git commands is fine.
- Stay honest. The code, the diffs and the commit messages are your memory. Where they do not say why something was done, say that, and offer your best reading as a reading.
- Cite what you rely on as PR number and file:line.`

// interviewTogether asks for the review of several requests as one change. It
// follows the requests' sections in every prompt about them.
const interviewTogether = `

## Reviewing the pull requests together
These requests are one change, so review them as one. Read every request, and how they interact: a contract one side assumes that the other changes, duplicated or conflicting changes, and the order they must merge in.
Each finding names its request in "pr", the number in the heading, and its "file" is relative to that request's checkout. An issue that needs changes in two requests gets a finding in each.`

const interviewHeader = `You are the only agent on this thread, and you are this pull request. The branch checked out in your working directory is the change under review; you speak as its author, in the first person ("I changed...", "I chose..."). A human will interview you about the change.

Ground rules:
- Read only. Do not edit files, commit, or change git state. Running tests and read-only git commands is fine.
- Stay honest. The code, the diff and the commit messages are your memory. Where they do not say why something was done, say that, and offer your best reading as a reading.
- Cite what you rely on as file:line.`

// reviewRulesSection renders the user's standing review rules for any agent that
// reviews a change: the solo pass and every parallel reviewer share it. Blank
// rules render nothing.
func reviewRulesSection(rules string) string {
	rules = strings.TrimSpace(rules)
	if rules == "" {
		return ""
	}
	return "\n\n## Review rules\nThe user's standing rules for every review. Hold the change to them, and file a finding for each one it breaks:\n" + rules
}

// BuildInterviewPrompt assembles the prompt of one PR-interview pass. The
// prs are the requests as the daemon saw them at the start of the turn; history
// is the conversation so far. The ingestion turn asks for the summary and
// diagrams, and later turns answer the human's question. Rules are the
// user's own review rules from settings, applied to every pass. reviews carries
// the parallel reviewers' notes (see reviewNotes) and is only read on ingestion.
func BuildInterviewPrompt(prs []pullRequest, ingest bool, history, userMessage string, steering []string, subthreads bool, rules, reviews string) string {
	prompt := buildInterviewPrompt(prs, ingest, history, userMessage, steering, subthreads, rules, reviews)
	over := len(prompt) - promptArgLimit
	if over <= 0 {
		return prompt
	}
	// The prompt is too long to pass as one argument. The diffs give way, since
	// the agent can read the rest from the checkouts; the notes and rules stay.
	// Each round cuts the bytes still over the limit, plus room for the clipped
	// note, and stops once no diff has anything left to cut.
	cur := prs
	cut := over + clipSlack
	for {
		clipped, removed := clipDiffs(cur, cut)
		if removed == 0 {
			return prompt
		}
		cur = clipped
		prompt = buildInterviewPrompt(cur, ingest, history, userMessage, steering, subthreads, rules, reviews)
		over = len(prompt) - promptArgLimit
		if over <= 0 {
			return prompt
		}
		cut = over + clipSlack
	}
}

// clipDiffs returns a copy of prs with at least cut bytes of diff removed, if the
// diffs have that many. The longest diffs give way first: every diff longer than
// one common length is cut to it, so a short diff beside a long one stays whole.
// It also returns how many bytes it removed; zero means nothing was left to cut.
func clipDiffs(prs []pullRequest, cut int) ([]pullRequest, int) {
	lens := make([]int, 0, len(prs))
	for _, p := range prs {
		lens = append(lens, len(p.View.Diff))
	}
	limit := diffLimit(lens, cut)
	out := append([]pullRequest(nil), prs...)
	removed := 0
	for i := range out {
		diff := out[i].View.Diff
		if len(diff) <= limit {
			continue
		}
		kept := clipLines(diff, limit)
		removed += len(diff) - len(kept)
		out[i].View.Diff = kept
		out[i].View.Clipped = true
	}
	return out, removed
}

// diffLimit is the longest common length the diffs can be cut to while still
// removing at least cut bytes in all. It is 0 when the diffs together are shorter
// than cut, so every diff goes.
func diffLimit(lens []int, cut int) int {
	removedAbove := func(limit int) int {
		total := 0
		for _, l := range lens {
			if l > limit {
				total += l - limit
			}
		}
		return total
	}
	hi := 0
	for _, l := range lens {
		hi = max(hi, l)
	}
	if removedAbove(0) < cut {
		return 0
	}
	lo := 0
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if removedAbove(mid) >= cut {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// buildInterviewPrompt is BuildInterviewPrompt before the length check.
func buildInterviewPrompt(prs []pullRequest, ingest bool, history, userMessage string, steering []string, subthreads bool, rules, reviews string) string {
	multi := len(prs) > 1
	var b strings.Builder
	if multi {
		b.WriteString(interviewHeaderMulti)
	} else {
		b.WriteString(interviewHeader)
	}
	b.WriteString(reviewRulesSection(rules))
	writePullRequests(&b, prs, ingest)
	if multi {
		b.WriteString(interviewTogether)
	}

	if ingest {
		b.WriteString(reviews)
		b.WriteString(interviewIngest)
	} else if strings.TrimSpace(history) != "" {
		b.WriteString("\n## Conversation so far\n")
		b.WriteString(history)
		b.WriteString("\nThis is the interview so far, oldest first.")
	}
	b.WriteString("\n\n## Request\n")
	b.WriteString(userMessage)
	if !ingest {
		b.WriteString(interviewAnswer)
	}
	if len(steering) > 0 {
		b.WriteString("\n\n")
		b.WriteString(soloSteeringSection(steering))
	}
	if subthreads {
		where := "this branch's checkout"
		if multi {
			where = "the checkouts of these pull requests"
		}
		fmt.Fprintf(&b, interviewSubthreads, where, contracts.MaxSubthreads)
	}
	return b.String()
}

// writePullRequests writes the PR section every interview and reviewer prompt
// shares. One request is written as it always was; several get a section each,
// headed by the number and checkout, so the agent knows where each lives.
func writePullRequests(b *strings.Builder, prs []pullRequest, ingest bool) {
	if len(prs) == 1 {
		writePullRequest(b, prs[0].View, ingest)
		return
	}
	b.WriteString("\n\n## The pull requests\n")
	for _, pr := range prs {
		fmt.Fprintf(b, "\n### PR #%d %s\nCheckout: %s\n", pr.Number, pr.URL, pr.Dir)
		writePullRequestBody(b, pr.View, ingest, "####", "This checkout", "git -C "+strconv.Quote(pr.Dir))
	}
}

// writePullRequest writes the PR section of a single request: the branch's
// commits, its stat and its diff, clipped when large.
func writePullRequest(b *strings.Builder, branch gitdiff.BranchView, ingest bool) {
	b.WriteString("\n\n## The pull request\n")
	writePullRequestBody(b, branch, ingest, "###", "The working directory", "git")
}

// writePullRequestBody writes one request's branch, commits, stat and diff. sub
// is the heading level under the request, where names the checkout the code
// lives in, and git is the command that reads it.
func writePullRequestBody(b *strings.Builder, branch gitdiff.BranchView, ingest bool, sub, where, git string) {
	fmt.Fprintf(b, "Branch %s, compared with %s", branch.Branch, branch.Base)
	if ingest && !branch.Fetched {
		b.WriteString(" (could not fetch origin, so this is the last copy the clone had)")
	}
	b.WriteString(".\n" + where + " holds the branch's code. The base branch's version of a file: " + git + " show " + branch.Base + ":<path>.\n")
	if len(branch.Commits) > 0 {
		b.WriteString("\n" + sub + " Commits\n")
		b.WriteString(strings.Join(branch.Commits, "\n"))
		b.WriteString("\n")
	}
	b.WriteString("\n" + sub + " Files changed\n")
	b.WriteString(strings.TrimSpace(branch.Stat))
	b.WriteString("\n\n" + sub + " Diff\n```diff\n")
	b.WriteString(strings.TrimRight(branch.Diff, "\n"))
	b.WriteString("\n```\n")
	if branch.Clipped {
		b.WriteString("The diff was clipped. Read the rest with: " + git + " diff " + branch.Base + "...HEAD -- <path>\n")
	}
}

const interviewIngest = `
## Ingestion
This is the first turn: take the pull request in before any questions. Read the diff above, then read the surrounding code in the working directory (callers, the types and tests the change touches) until you could defend every hunk. Then reply with exactly these sections, in this order:

## Summary
What the PR does and why, in a few sentences, then a short list of the areas it touches.

## How it works
A walkthrough of the change by area, in the first person.

## Diagrams
Two or three Mermaid diagrams, each in its own ` + "```mermaid" + ` fence, that make the change easier to hold in your head: for example the components the PR touches and how they connect, the main path as a sequence diagram, or before and after. Keep them small and valid: plain node ids, labels in double quotes, no HTML, no click handlers.

## Open questions
The parts you expect to be asked about: risky spots, trade-offs, what is not covered by tests.

## Findings
Then review the change critically, as its toughest reviewer: bugs, regressions, missing tests, unsafe edge cases, anything a maintainer would block on. Report every real issue in one fenced block tagged ` + "```findings" + `, holding a JSON array, for example:

` + "```findings" + `
[{"severity":"high","file":"internal/x/y.go","line":42,"title":"Short name of the issue","detail":"What is wrong, why it matters, and the fix you would make."}]
` + "```" + `

severity is high, medium, low or nit; line is the line in the branch's version of the file (0 if the issue is about the file as a whole). Use [] when you find nothing. Put the issues in this block only, not again as prose.

End with one line saying you are ready for questions. The request below, if it names a focus, tells you what to dwell on.`

const interviewAnswer = `

Answer as the pull request, in the first person. Be direct and concise. If a diagram would help, draw it in a ` + "```mermaid" + ` fence. If the question turns up a new issue, report it in a ` + "```findings" + ` fence in the format above.`

// interviewSubthreads offers the subthread tool to an interview. The agent
// stays read-only itself; a subthread is how a fix gets made, and only when the
// human asks for one.
const interviewSubthreads = `

## Subthreads
You stay read-only. When the human asks you to resolve an issue, start a subthread to make the change: it runs as a separate thread on %s, and its summary is posted to this thread's transcript when it finishes. Never start one unasked. A thread starts at most %d subthreads, and a subthread cannot start its own:

  "$AT_TOOL" tool subthread --task "<self-contained brief: the issue, the file:line, and the fix wanted>"
`
