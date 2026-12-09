package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A General thread's agent may read another thread's transcript, and the reply
// names the project and worktree it runs in. The same call from a project
// thread is refused: thread-read is only for the thread kind that has no
// project to group threads under.
func TestThreadReadOnlyFromGeneralThread(t *testing.T) {
	ctx := context.Background()
	eng, _, srv := newMessageFixture(t)
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "c0", Type: contracts.CmdThreadCreate, ThreadID: "gen", General: true,
	}); err != nil {
		t.Fatalf("create general thread: %v", err)
	}
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "proj", ProjectID: "p1",
	}); err != nil {
		t.Fatalf("create project thread: %v", err)
	}
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "c2", Type: contracts.CmdThreadCreate, ThreadID: "other", ProjectID: "p1",
	}); err != nil {
		t.Fatalf("create target thread: %v", err)
	}
	msg := contracts.MessageSent{MessageID: "m1", Author: "user", Text: "the widget is broken"}
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "c3", Type: contracts.CmdMessageAppend, ThreadID: "other", Message: &msg,
	}); err != nil {
		t.Fatalf("append message: %v", err)
	}

	// From a General thread the read succeeds and carries the transcript and
	// the project/worktree header.
	rec := postLocalToolCall(t, srv, `{"threadId":"gen","agentId":"agent-orchestrator","kind":"thread-read","target":"other"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("general read = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool   `json:"ok"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if !out.OK || out.Text == "" {
		t.Fatalf("reply = %+v, want ok with text", out)
	}
	for _, want := range []string{"the widget is broken", "project: ", "worktree: "} {
		if !strings.Contains(out.Text, want) {
			t.Fatalf("transcript lacks %q:\n%s", want, out.Text)
		}
	}

	// From a project thread the same call is refused.
	if rec := postLocalToolCall(t, srv, `{"threadId":"proj","agentId":"agent-orchestrator","kind":"thread-read","target":"other"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("project-thread read = %d, want 403", rec.Code)
	}
}

// A General thread's agent cannot read a master conversation or a thread that
// does not exist, and must name a target.
func TestThreadReadRejectsUnknownTargets(t *testing.T) {
	ctx := context.Background()
	eng, _, srv := newMessageFixture(t)
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "c0", Type: contracts.CmdThreadCreate, ThreadID: "gen", General: true,
	}); err != nil {
		t.Fatalf("create general thread: %v", err)
	}
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "master",
		Owner: contracts.ThreadOwnerMaster,
	}); err != nil {
		t.Fatalf("create master thread: %v", err)
	}

	cases := []struct {
		name string
		body string
		want string
	}{
		{"blank target", `{"threadId":"gen","agentId":"agent-orchestrator","kind":"thread-read","target":"  "}`, "target thread id is required"},
		{"unknown thread", `{"threadId":"gen","agentId":"agent-orchestrator","kind":"thread-read","target":"ghost"}`, "unknown thread ghost"},
		{"master thread", `{"threadId":"gen","agentId":"agent-orchestrator","kind":"thread-read","target":"master"}`, "unknown thread master"},
	}
	for _, tc := range cases {
		rec := postLocalToolCall(t, srv, tc.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s: status=%d body=%q, want 400 mentioning %q", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
	}
}
