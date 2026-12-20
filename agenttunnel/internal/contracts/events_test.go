package contracts

import (
	"encoding/json"
	"testing"
	"time"
)

// Every persisted payload must survive a marshal/unmarshal round trip, since the
// event log is replayed on start.
func TestEventPayloadsRoundTrip(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	payloads := []EventPayload{
		ThreadCreated{Title: "my thread", ProjectID: "proj_1"},
		ThreadCreated{Title: "sub", ProjectID: "proj_1", ParentThreadID: "t1"},
		ThreadCreated{Title: "user-owned", ProjectID: "proj_1", Owner: ThreadOwnerUser},
		ThreadCreated{Title: "spawned", ProjectID: "proj_1", ParentThreadID: "t0", Owner: ThreadOwnerOrchestrator},
		ThreadCreated{Title: "draft", ProjectID: "proj_1", Draft: true, Description: "fix the login",
			Issue: &IssueRef{Provider: "gitlab", IID: 7, Title: "Login fails", URL: "https://gitlab.example/g/p/-/issues/7"}},
		SubthreadSpawned{ThreadID: "t2"},
		ThreadScheduled{DependsOn: []ThreadID{"t2", "t3"}, Prompt: "after them"},
		ThreadTriggered{DependsOn: []ThreadID{"t2"}},
		ThreadScheduleCancelled{DependsOn: []ThreadID{"t2"}},
		ThreadControlled{Controller: "t9"},
		ThreadControlled{},
		ThreadRenamed{Title: "renamed thread"},
		ThreadDescribed{Description: "more detail"},
		DraftStarted{},
		MessageSent{MessageID: "m1", Author: "user", Text: "hello"},
		SteeringInjected{Count: 2},
		SteeringConsumed{MessageIDs: []string{"m2", "m3"}},
		ModelSet{Selection: ModelSelection{InstanceID: "i", Model: "gpt-5"}},
		AutoModeSet{Enabled: true},
		StatusPeriodSet{PeriodSeconds: 60},
		PeerMailboxSet{Enabled: true},
		TaskDispatched{AgentID: "a1", ParentAgentID: "orch", Name: "explore", Role: RolePlanner, Task: "map it", Model: "m", PipelineID: "p1", Babysit: "explore"},
		AgentStatusChanged{AgentID: "a1", Status: AgentRunning, Reason: "go"},
		UsageRecorded{AgentID: "a1", Role: RoleExecutor, Usage: TokenUsage{InputTokens: 5, OutputTokens: 6, CostUSD: 0.25}},
		SharedContextSet{Key: "k", Value: "v", AuthorID: "a1"},
		MailboxPosted{From: "a1", To: "a2", Kind: "note", Body: "hi"},
		ReviewCommentAdded{ID: "r1", File: "main.go", Line: 12, Body: "rename", AuthorID: "user", CreatedAt: at},
		ReviewCommentsSubmitted{CommentIDs: []string{"r1"}},
		TaskAdded{Name: "api", Title: "Design the API"},
		TaskStatusChanged{Name: "api", Status: TaskDoing},
		ReviewThreadOpened{ReviewCommentAdded: ReviewCommentAdded{ID: "rt1", File: "main.go", Line: 12, EndLine: 14, Side: "new", Body: "extract", AuthorID: "rev", CreatedAt: at}},
		ReviewThreadReplied{ThreadID: "rt1", AuthorID: "exe", Body: "done", CreatedAt: at},
		ReviewThreadStatusChanged{ThreadID: "rt1", AuthorID: "rev", Status: ReviewStatusResolved, Body: "looks good", CreatedAt: at},
		ReviewThreadStatusChanged{ThreadID: "rt1", AuthorID: "rev", Status: ReviewStatusOpen, CreatedAt: at},
		RoleRuntimeSet{ThreadID: "t1", Role: RoleExecutor, Runtime: LeadRuntime{Harness: HarnessCodex, Model: "gpt-x", Variant: "high"}},
		SoloRuntimeSet{Runtime: LeadRuntime{Harness: HarnessClaude, Model: "m", Variant: "v"}},
		PlanRuntimeSet{Runtimes: []LeadRuntime{{Harness: HarnessClaude, Model: "m"}, {Harness: HarnessCodex, Variant: "high"}}},
		DesignRuntimeSet{Runtime: LeadRuntime{Harness: HarnessClaude, Model: "m"}},
		DesignRuntimeSet{Runtime: LeadRuntime{Harness: HarnessClaude, Model: "m"}, Designers: 4},
		ReviewFindingPublished{Key: "a.go:1:x", URL: "https://github.com/o/r/pull/7#discussion_r1"},
		InterviewSet{Enabled: true},
		InterviewSet{Enabled: true, URL: "https://github.com/o/r/pull/7", Checkouts: []Checkout{{URL: "https://github.com/o/r/pull/8", Worktree: WorktreeRef{Path: "/wt/8", Branch: "b8", Base: "main"}}}, Agents: 3},
		WorkflowRunSet{RunID: "run-1a2b3c4d5e6f"},
		ArtifactHeadSet{Head: "abc123"},
	}

	for _, payload := range payloads {
		ev := Event{Seq: 3, ThreadID: "t1", At: at, Payload: payload}

		data, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("%T: marshal: %v", payload, err)
		}

		var back Event
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatalf("%T: unmarshal: %v", payload, err)
		}

		if back.Type() != ev.Type() {
			t.Fatalf("%T: type = %s, want %s", payload, back.Type(), ev.Type())
		}
		if back.Seq != ev.Seq || back.ThreadID != ev.ThreadID {
			t.Fatalf("%T: envelope changed: %+v", payload, back)
		}
		// Re-marshalling must be byte-identical, proving the payload survived.
		again, err := json.Marshal(back)
		if err != nil {
			t.Fatalf("%T: re-marshal: %v", payload, err)
		}
		if string(again) != string(data) {
			t.Fatalf("%T: round trip changed the event\n a=%s\n b=%s", payload, data, again)
		}
	}
}

func TestUnmarshalPayloadRejectsUnknownType(t *testing.T) {
	if _, err := UnmarshalPayload("nope", []byte(`{}`)); err == nil {
		t.Fatal("expected an error for an unknown event type")
	}
}
