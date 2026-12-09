package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// The subthread tool is offered to the lead only when the thread may start one.
func TestOrchestratorPromptOffersSubthreadOnlyWhenAllowed(t *testing.T) {
	role := contracts.Role{SystemPrompt: "SYS"}
	with := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "x", Subthreads: true})
	without := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "x"})

	if !strings.Contains(with, `tool subthread --task`) {
		t.Fatalf("an allowed thread should document the subthread tool:\n%s", with)
	}
	if strings.Contains(without, "subthread") {
		t.Fatalf("a thread that cannot start subthreads must not mention them:\n%s", without)
	}
}

// The lead and the solo agent are both told to split out each part that could
// ship as its own pull request as a subthread, at the plan stage and in the
// Subthreads section, and to keep work that shares the plan's results here.
func TestSubthreadsAreForPartsThatShipAsTheirOwnPullRequest(t *testing.T) {
	role := contracts.Role{SystemPrompt: "SYS"}
	for name, prompt := range map[string]string{
		"lead": BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "x", Subthreads: true}),
		"solo": BuildSoloPrompt("", "", "x", nil, true, ""),
	} {
		for _, want := range []string{subthreadRule, subthreadPlanHelp, "--depends-on it", "tool subthread --task"} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("%s prompt missing %q:\n%s", name, want, prompt)
			}
		}
		if strings.Contains(prompt, "genuinely unrelated") {
			t.Fatalf("%s prompt still limits subthreads to unrelated work:\n%s", name, prompt)
		}
	}
	// A final pass dispatches nothing more, so it is not told to split work out.
	final := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "x", Subthreads: true, Final: true})
	if strings.Contains(final, "subthread") {
		t.Fatalf("a final pass must not offer subthreads:\n%s", final)
	}
}

// Each thread's notebook is its own: a subthread running beside its parent must
// not read the parent's notes, or write its own into them.
func TestNotebooksArePerThread(t *testing.T) {
	r, _, _ := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)

	r.notebookFor("parent").Append("notes", "parent finding", "agent-orchestrator")
	if got := r.notebookFor("child").Get("notes"); len(got) != 0 {
		t.Fatalf("child saw the parent's notes: %+v", got)
	}
	if got := r.notebookFor("parent").Get("notes"); len(got) != 1 {
		t.Fatalf("parent lost its own note: %+v", got)
	}
	if r.notebookFor("parent") != r.notebookFor("parent") {
		t.Fatal("a thread must keep one notebook across calls")
	}
}

// The lead, or a solo agent, is offered the subthread tool only while the thread
// has a free slot: a child thread, or a full set of subthreads, gets no offer.
func TestSubthreadsOfferedWhileASlotIsFree(t *testing.T) {
	full := make([]contracts.ThreadID, contracts.MaxSubthreads)
	for i := range full {
		full[i] = contracts.ThreadID("sub-" + string(rune('a'+i)))
	}
	solo := &contracts.LeadRuntime{Harness: contracts.HarnessClaude}
	cases := []struct {
		name  string
		state domain.ThreadState
		want  bool
	}{
		{"team with a free slot", domain.ThreadState{PeerMailbox: true, Subthreads: full[:1]}, true},
		{"solo with a free slot", domain.ThreadState{SoloRuntime: solo}, true},
		{"team with peer mailbox off", domain.ThreadState{}, false},
		{"a subthread cannot start its own", domain.ThreadState{PeerMailbox: true, ParentThreadID: "parent"}, false},
		{"a solo subthread cannot start its own", domain.ThreadState{SoloRuntime: solo, ParentThreadID: "parent"}, false},
		{"all slots used", domain.ThreadState{PeerMailbox: true, Subthreads: full}, false},
		{"solo, all slots used", domain.ThreadState{SoloRuntime: solo, Subthreads: full}, false},
	}
	for _, c := range cases {
		if got := subthreadsOffered(&c.state); got != c.want {
			t.Errorf("%s: subthreadsOffered = %v, want %v", c.name, got, c.want)
		}
	}
}

// A solo agent is offered the subthread tool and the reason it is for; a plain
// solo prompt does not mention subthreads.
func TestSoloPromptOffersSubthreadOnlyWhenAllowed(t *testing.T) {
	with := BuildSoloPrompt("", "", "x", nil, true, "")
	without := BuildSoloPrompt("", "", "x", nil, false, "")
	if !strings.Contains(with, `tool subthread --task`) {
		t.Fatalf("an allowed solo thread should document the subthread tool:\n%s", with)
	}
	if strings.Contains(without, "subthread") {
		t.Fatalf("a solo thread that cannot start subthreads must not mention them:\n%s", without)
	}
}

// Every thread shape is told to plan first: the solo prompt, the lead prompt and
// the council facilitator all document the task-list tools the composer shows.
func TestPlanStageIsPromptedForEveryThreadShape(t *testing.T) {
	o := &Orchestrator{}
	for name, prompt := range map[string]string{
		"solo":        BuildSoloPrompt("", "", "x", nil, false, ""),
		"facilitator": o.councilFacilitatorPrompt(CouncilSpec{Topic: "q"}, nil),
	} {
		if !strings.Contains(prompt, "tool task-create --name") || !strings.Contains(prompt, "--depends-on") {
			t.Errorf("%s prompt should document task-create with dependencies:\n%s", name, prompt)
		}
	}
}

// A subthread with its own worktree is told its pull request targets the
// parent's branch, in the lead and solo prompts alike; a top-level thread, or
// a subthread sharing its parent's checkout, is told nothing.
func TestSubthreadPullRequestTargetsTheParentBranch(t *testing.T) {
	const base = "agenttunnel/parent-1234abcd"
	own := &contracts.WorktreeRef{Path: "/wt/child", Branch: "agenttunnel/child", Base: base}
	shared := &contracts.WorktreeRef{Path: "/wt/parent", Branch: base, Base: "main", Inherited: true}
	for name, tc := range map[string]struct {
		state domain.ThreadState
		want  string
	}{
		"stacked subthread": {domain.ThreadState{ParentThreadID: "th_p", Worktree: own}, base},
		"shared subthread":  {domain.ThreadState{ParentThreadID: "th_p", Worktree: shared}, ""},
		"top-level thread":  {domain.ThreadState{Worktree: own}, ""},
	} {
		if got := stackedBase(&tc.state); got != tc.want {
			t.Fatalf("%s: stackedBase = %q, want %q", name, got, tc.want)
		}
	}

	role := contracts.Role{SystemPrompt: "SYS"}
	want := prBaseHelp(base)
	for name, prompt := range map[string]string{
		"lead": BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "x", PRBase: base}),
		"solo": BuildSoloPrompt("", "", "x", nil, false, base),
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("%s prompt missing the pull request base:\n%s", name, prompt)
		}
	}
	if strings.Contains(BuildSoloPrompt("", "", "x", nil, false, ""), "its parent thread's branch") {
		t.Fatal("a thread with no base was told to target a parent branch")
	}
}
