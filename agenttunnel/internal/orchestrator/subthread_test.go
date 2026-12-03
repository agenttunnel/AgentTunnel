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

// The lead is told to prefer a subthread for separable work, and to keep work
// that shares the plan's results as dispatched tasks.
func TestOrchestratorPromptPrefersViableSubthreads(t *testing.T) {
	role := contracts.Role{SystemPrompt: "SYS"}
	with := BuildOrchestratorPrompt(OrchestratorPrompt{Role: role, UserMessage: "x", Subthreads: true})
	for _, want := range []string{"prefer a subthread", "--depends-on it", "tool subthread --task"} {
		if !strings.Contains(with, want) {
			t.Fatalf("lead prompt missing %q:\n%s", want, with)
		}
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
	with := BuildSoloPrompt("", "x", nil, true)
	without := BuildSoloPrompt("", "x", nil, false)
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
		"solo":        BuildSoloPrompt("", "x", nil, false),
		"facilitator": o.councilFacilitatorPrompt(CouncilSpec{Topic: "q"}, nil),
	} {
		if !strings.Contains(prompt, "tool task-create --name") || !strings.Contains(prompt, "--depends-on") {
			t.Errorf("%s prompt should document task-create with dependencies:\n%s", name, prompt)
		}
	}
}
