package orchestrator

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// reviewHarness answers the reviewers and the interview's solo passes from Go.
// Title generation gets a fixed title. Every reviewer and solo session is
// recorded, so a test can read the prompts each one was given.
type reviewHarness struct {
	mu        sync.Mutex
	reviewers []providers.SessionSpec
	solos     []providers.SessionSpec
}

func (h *reviewHarness) record(spec providers.SessionSpec) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case spec.Role == contracts.RoleReviewer:
		h.reviewers = append(h.reviewers, spec)
	case strings.Contains(spec.Prompt, interviewHeader):
		h.solos = append(h.solos, spec)
	}
}

func (h *reviewHarness) reviewerSpecs() []providers.SessionSpec {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]providers.SessionSpec(nil), h.reviewers...)
}

func (h *reviewHarness) soloSpecs() []providers.SessionSpec {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]providers.SessionSpec(nil), h.solos...)
}

// newReviewHarness starts a thread on the PR repo, running the solo runtime
// with the given reviewer count. reply returns what a reviewer says, or ok=false
// to make it fail; the solo pass always answers "solo says it is fine".
func newReviewHarness(t *testing.T, agents int, reply func(spec providers.SessionSpec) (string, bool)) (*Runner, *domain.Engine, context.Context, *reviewHarness) {
	t.Helper()
	h := &reviewHarness{}
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		text, ok := "a title", true
		switch {
		case spec.Role == contracts.RoleReviewer:
			h.record(spec)
			text, ok = reply(spec)
		case strings.Contains(spec.Prompt, interviewHeader):
			h.record(spec)
			text = "solo says it is fine"
		}
		script := "exit 1"
		if ok {
			line := `{"type":"text","text":"` + text + `"}`
			script = "printf '%s\\n' '" + line + "'"
		}
		return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}, nil
	})
	r.settings.SetWorkdir(prRepo(t))
	setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode})
	if err := eng.Dispatch(ctx, contracts.Command{ID: "iv", Type: contracts.CmdInterviewSet, ThreadID: "t1", Interview: ptr(true), ReviewAgents: ptr(agents)}); err != nil {
		t.Fatal(err)
	}
	return r, eng, ctx, h
}

// Three reviewers read the request in parallel, each with its own focus; the
// solo agent's ingestion carries all of their notes and posts the one message.
func TestInterviewReviewersFeedTheSoloMerge(t *testing.T) {
	r, eng, ctx, h := newReviewHarness(t, 3, func(spec providers.SessionSpec) (string, bool) {
		return "notes from " + string(spec.AgentID), true
	})
	beginTurn(t, eng, ctx, "turn-1", "Review this PR.")
	if err := New(r).RunTurn(ctx, "t1", "Review this PR."); err != nil {
		t.Fatalf("ingestion turn: %v", err)
	}

	reviewers := h.reviewerSpecs()
	if len(reviewers) != 3 {
		t.Fatalf("reviewer sessions = %d, want 3", len(reviewers))
	}
	seenPrompt := map[string]bool{}
	for _, spec := range reviewers {
		if !strings.Contains(spec.Prompt, "You are one of several reviewers") || !strings.Contains(spec.Prompt, "add the parser") {
			t.Fatalf("reviewer prompt lacks its framing or the PR:\n%s", spec.Prompt)
		}
		if seenPrompt[spec.Prompt] {
			t.Fatalf("two reviewers got the same prompt:\n%s", spec.Prompt)
		}
		seenPrompt[spec.Prompt] = true
	}

	solos := h.soloSpecs()
	if len(solos) != 1 {
		t.Fatalf("solo passes = %d, want 1", len(solos))
	}
	for _, want := range []string{"## Reviewer notes", "### reviewer-1", "notes from agent-review-1", "notes from agent-review-2", "notes from agent-review-3"} {
		if !strings.Contains(solos[0].Prompt, want) {
			t.Fatalf("solo prompt missing %q:\n%s", want, solos[0].Prompt)
		}
	}

	st, _ := eng.State(ctx, "t1")
	for _, id := range []contracts.AgentID{"agent-review-1", "agent-review-2", "agent-review-3"} {
		a := st.Agents[id]
		if a.Role != contracts.RoleReviewer || a.ParentAgentID != leadAgentID(0) {
			t.Fatalf("%s = role %q parent %q, want a reviewer under the solo anchor", id, a.Role, a.ParentAgentID)
		}
	}
	if got := messagesBy(st, soloName); len(got) != 1 || got[0] != "solo says it is fine" {
		t.Fatalf("solo messages = %q, want exactly the merged reply", got)
	}
}

// A reviewer that fails costs only its own notes: the turn still answers, and
// the solo agent is told which notes are missing.
func TestInterviewReviewerFailureDoesNotFailTheTurn(t *testing.T) {
	r, eng, ctx, h := newReviewHarness(t, 2, func(spec providers.SessionSpec) (string, bool) {
		if spec.AgentID == "agent-review-2" {
			return "", false
		}
		return "notes from " + string(spec.AgentID), true
	})
	beginTurn(t, eng, ctx, "turn-1", "Review this PR.")
	if err := New(r).RunTurn(ctx, "t1", "Review this PR."); err != nil {
		t.Fatalf("a failed reviewer failed the turn: %v", err)
	}
	solos := h.soloSpecs()
	if len(solos) != 1 || !strings.Contains(solos[0].Prompt, "### reviewer-2 (") || !strings.Contains(solos[0].Prompt, "No notes:") {
		t.Fatalf("solo prompt should name the reviewer that returned nothing")
	}
	if !strings.Contains(solos[0].Prompt, "notes from agent-review-1") {
		t.Fatalf("the reviewer that answered was dropped:\n%s", solos[0].Prompt)
	}
	st, _ := eng.State(ctx, "t1")
	if st.Agents["agent-review-2"].Status != contracts.AgentFailed {
		t.Fatalf("failed reviewer status = %q", st.Agents["agent-review-2"].Status)
	}
	if got := messagesBy(st, soloName); len(got) != 1 {
		t.Fatalf("solo messages = %d, want 1", len(got))
	}
}

// Reviewers run only on the ingestion turn. A follow-up question is answered by
// the solo agent alone, and a single reviewer never fans out at all.
func TestInterviewReviewersRunOnlyOnIngestion(t *testing.T) {
	r, eng, ctx, h := newReviewHarness(t, 2, func(spec providers.SessionSpec) (string, bool) {
		return "notes from " + string(spec.AgentID), true
	})
	beginTurn(t, eng, ctx, "turn-1", "Review this PR.")
	if err := New(r).RunTurn(ctx, "t1", "Review this PR."); err != nil {
		t.Fatal(err)
	}
	ingested := len(h.reviewerSpecs())
	beginTurn(t, eng, ctx, "turn-2", "Why a new file?")
	if err := New(r).RunTurn(ctx, "t1", "Why a new file?"); err != nil {
		t.Fatal(err)
	}
	if got := len(h.reviewerSpecs()); got != ingested {
		t.Fatalf("reviewer sessions after a question = %d, want %d", got, ingested)
	}
	solos := h.soloSpecs()
	if strings.Contains(solos[len(solos)-1].Prompt, "## Reviewer notes") {
		t.Fatalf("a follow-up question carries reviewer notes:\n%s", solos[len(solos)-1].Prompt)
	}
}

func TestInterviewOneReviewerSkipsTheFanOut(t *testing.T) {
	r, eng, ctx, h := newReviewHarness(t, 1, func(spec providers.SessionSpec) (string, bool) {
		return "unused", true
	})
	beginTurn(t, eng, ctx, "turn-1", "Review this PR.")
	if err := New(r).RunTurn(ctx, "t1", "Review this PR."); err != nil {
		t.Fatal(err)
	}
	if n := len(h.reviewerSpecs()); n != 0 {
		t.Fatalf("reviewer sessions = %d, want none for a single reviewer", n)
	}
}

// The prompts and the merged notes are pure: they need no repository, so these
// hold even where the repo-backed tests cannot run.
func TestReviewerPromptsFrameEachFocus(t *testing.T) {
	view := gitdiff.BranchView{Branch: "pr", Base: "origin/main", Diff: "+x\n", Stat: "a | 1 +"}
	seen := map[string]bool{}
	for _, lens := range reviewLenses {
		p := buildReviewerPrompt(one(view), lens, "")
		if !strings.Contains(p, "## Your focus\n"+lens) || !strings.Contains(p, "## The pull request") || !strings.Contains(p, "Read only.") {
			t.Fatalf("reviewer prompt for %q:\n%s", lens, p)
		}
		if seen[p] {
			t.Fatalf("two focuses produced one prompt")
		}
		seen[p] = true
	}
}

// Every parallel reviewer carries the user's review rules, rendered by the same
// helper as the solo pass; blank rules add no section.
func TestReviewerPromptsCarryReviewRules(t *testing.T) {
	view := gitdiff.BranchView{Branch: "pr", Base: "origin/main", Diff: "+x\n", Stat: "a | 1 +"}
	const rules = "  - Every exported func has a doc comment.\n"
	for _, lens := range reviewLenses {
		p := buildReviewerPrompt(one(view), lens, rules)
		if !strings.Contains(p, "## Review rules") || !strings.Contains(p, "- Every exported func has a doc comment.") {
			t.Fatalf("reviewer prompt for %q lacks the review rules:\n%s", lens, p)
		}
		if !strings.Contains(p, reviewRulesSection(rules)) {
			t.Fatalf("reviewer prompt does not use reviewRulesSection:\n%s", p)
		}
		if strings.Contains(buildReviewerPrompt(one(view), lens, " \n"), "Review rules") {
			t.Fatalf("blank rules rendered a section for %q", lens)
		}
	}
}

func TestReviewNotesNameEveryReviewer(t *testing.T) {
	notes := reviewNotes([]reviewerResult{
		{Name: "reviewer-1", Focus: "one", Notes: "  a real issue  \n"},
		{Name: "reviewer-2", Focus: "two", Failure: "boom"},
	})
	for _, want := range []string{"### reviewer-1 (one)\na real issue\n", "### reviewer-2 (two)\nNo notes: boom.", "## Reviewer notes"} {
		if !strings.Contains(notes, want) {
			t.Fatalf("notes missing %q:\n%s", want, notes)
		}
	}
}

// The ingestion prompt carries the notes; a question does not.
func TestReviewNotesReachOnlyTheIngestionPrompt(t *testing.T) {
	view := gitdiff.BranchView{Branch: "pr", Base: "origin/main", Diff: "+x\n", Stat: "a | 1 +"}
	notes := reviewNotes([]reviewerResult{{Name: "reviewer-1", Focus: "one", Notes: "hi"}})
	ingest := BuildInterviewPrompt(one(view), true, "", "q", nil, false, "", notes)
	if !strings.Contains(ingest, "## Reviewer notes") || strings.Index(ingest, "## Reviewer notes") > strings.Index(ingest, "## Ingestion") {
		t.Fatalf("ingestion prompt should carry the notes before the ingestion section:\n%s", ingest)
	}
	question := BuildInterviewPrompt(one(view), false, "", "q", nil, false, "", notes)
	if strings.Contains(question, "## Reviewer notes") {
		t.Fatalf("a question carries reviewer notes:\n%s", question)
	}
}
