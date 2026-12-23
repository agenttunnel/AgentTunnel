package orchestrator

import (
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

func TestUnfinishedReportReadsTheLastStatus(t *testing.T) {
	for _, tc := range []struct {
		role     contracts.RoleID
		findings string
		want     string
	}{
		{contracts.RoleExecutor, "CHECKS: go test fail; CHANGED: a.go; STATUS: blocked, tests fail", "reported blocked, tests fail"},
		{contracts.RoleTester, "**STATUS:** Blocked - no database\n", "reported Blocked - no database"},
		{contracts.RoleExecutor, "STATUS: blocked\nretried\nSTATUS: done", ""},
		{contracts.RoleExecutor, "the status: blocked label is now red", ""},
		{contracts.RoleExecutor, "no report at all", ""},
		{contracts.RoleReviewer, "STATUS: blocked", ""},
	} {
		if got := unfinishedReport(tc.role, tc.findings); got != tc.want {
			t.Errorf("%s %q = %q, want %q", tc.role, tc.findings, got, tc.want)
		}
	}
}

// A task that reports itself blocked exits cleanly, but it must not release the
// work that depends on it, and the lead must be told to retry it.
func TestBlockedReportFailsTheTaskAndItsDependents(t *testing.T) {
	r, eng, ctx := newHarness(t, `printf '{"type":"text","text":"STATUS: blocked, tests fail"}\n'`)
	tasks := []contracts.DispatchTask{
		{AgentID: "a1", Name: "impl", Role: contracts.RoleExecutor, Task: "impl"},
		{AgentID: "a2", Name: "next", Role: contracts.RoleExecutor, Task: "next", DependsOn: []string{"impl"}},
	}
	runBatch(t, r, tasks)
	st, _ := eng.State(ctx, "t1")
	if a := st.Agents["a1"]; a.Status != contracts.AgentFailed || !strings.Contains(a.Reason, "tests fail") {
		t.Fatalf("impl = %s (%q), want failed with its reason", a.Status, a.Reason)
	}
	if a := st.Agents["a2"]; a.Status != contracts.AgentCancelled {
		t.Fatalf("next = %s, want cancelled", a.Status)
	}
	if got := New(r).retryable(ctx, "t1", tasks); len(got) != 2 {
		t.Fatalf("retryable = %v, want both tasks", got)
	}
	if got := r.notebookFor("t1").Get("result_impl"); len(got) != 1 || !strings.Contains(got[0].Value, "tests fail") {
		t.Fatalf("the report was not kept: %+v", got)
	}
}

// Subagents work from the whole request and the images that came with it.
func TestSubagentGetsWholeRequestAndImages(t *testing.T) {
	for _, harness := range []contracts.Harness{contracts.HarnessOpenCode, contracts.HarnessCommandCode} {
		rec := &specRecorder{}
		r, _, _ := newHarnessInvoking(t, func(s providers.SessionSpec) (providers.CommandSpec, error) {
			rec.add(s)
			return shRun(doneScript), nil
		})
		r.setTurnRequest("t1", strings.Repeat("b", 2500)+" MUST-KEEP-API-STABLE")
		r.addTurnImages("t1", []providers.ImageInput{{Path: "/tmp/mock.png", Mime: "image/png", Name: "mock.png"}})
		spec := r.withImages(providers.SessionSpec{Harness: harness, Prompt: "p"}, r.turnImagesFor("t1"))
		native := r.registry.ImageSupport(harness) == providers.ImagesSupported
		if len(spec.Images) != 1 || native == strings.Contains(spec.Prompt, "/tmp/mock.png") {
			t.Fatalf("%s: images = %d, prompt %q", harness, len(spec.Images), spec.Prompt)
		}
		runBatch(t, r, []contracts.DispatchTask{{AgentID: "a1", Name: "impl", Role: contracts.RoleExecutor, Task: "impl"}})
		got := rec.all()[0]
		if len(got.Images) != 1 || !strings.Contains(got.Prompt, "MUST-KEEP-API-STABLE") {
			t.Fatalf("subagent images = %d, request tail present = %v", len(got.Images), strings.Contains(got.Prompt, "MUST-KEEP-API-STABLE"))
		}
		r.clearTurnRequest("t1")
		if len(r.turnImagesFor("t1")) != 0 {
			t.Fatal("the turn's images outlived it")
		}
	}
}
