package orchestrator

import (
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// interviewDiffBudget caps the diff placed in each interview prompt. A larger
// change is clipped and the agent reads the rest from the checkout with git.
const interviewDiffBudget = 120_000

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

const interviewHeader = `You are the only agent on this thread, and you are this pull request. The branch checked out in your working directory is the change under review; you speak as its author, in the first person ("I changed...", "I chose..."). A human will interview you about the change.

Ground rules:
- Read only. Do not edit files, commit, or change git state. Running tests and read-only git commands is fine.
- Stay honest. The code, the diff and the commit messages are your memory. Where they do not say why something was done, say that, and offer your best reading as a reading.
- Cite what you rely on as file:line.`

// BuildInterviewPrompt assembles the prompt of one PR-interview pass. The
// branch view is the PR as the daemon saw it at the start of the turn; history
// is the conversation so far. The ingestion turn asks for the PR's summary and
// diagrams, and later turns answer the human's question.
func BuildInterviewPrompt(branch gitdiff.BranchView, ingest bool, history, userMessage string, steering []string) string {
	var b strings.Builder
	b.WriteString(interviewHeader)
	b.WriteString("\n\n## The pull request\n")
	fmt.Fprintf(&b, "Branch %s, compared with %s", branch.Branch, branch.Base)
	if ingest && !branch.Fetched {
		b.WriteString(" (could not fetch origin, so this is the last copy the clone had)")
	}
	b.WriteString(".\nThe working directory holds the branch's code. The base branch's version of a file: git show " + branch.Base + ":<path>.\n")
	if len(branch.Commits) > 0 {
		b.WriteString("\n### Commits\n")
		b.WriteString(strings.Join(branch.Commits, "\n"))
		b.WriteString("\n")
	}
	b.WriteString("\n### Files changed\n")
	b.WriteString(strings.TrimSpace(branch.Stat))
	b.WriteString("\n\n### Diff\n```diff\n")
	b.WriteString(strings.TrimRight(branch.Diff, "\n"))
	b.WriteString("\n```\n")
	if branch.Clipped {
		b.WriteString("The diff was clipped. Read the rest with: git diff " + branch.Base + "...HEAD -- <path>\n")
	}

	if ingest {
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
	return b.String()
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

End with one line saying you are ready for questions. The request below, if it names a focus, tells you what to dwell on.`

const interviewAnswer = `

Answer as the pull request, in the first person. Be direct and concise. If a diagram would help, draw it in a ` + "```mermaid" + ` fence.`
