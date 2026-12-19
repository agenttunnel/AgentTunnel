package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func TestAgentLogsGates(t *testing.T) {
	ctx := context.Background()
	eng, runner, srv := newMessageFixture(t)
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c0", Type: contracts.CmdThreadCreate, ThreadID: "t1"}); err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if err := runner.Dispatch(ctx, "t1", []contracts.DispatchTask{
		{AgentID: "agent-hub", Name: "hub", Role: contracts.RoleExecutor, Task: "hub work"},
		{AgentID: "agent-watcher", Name: "watcher", Role: contracts.RoleBabysitter, Babysit: "hub", Task: "watch the hub"},
		{AgentID: "agent-other", Name: "other", Role: contracts.RoleExecutor, Task: "other work"},
		{AgentID: "agent-lonely", Name: "lonely", Role: contracts.RoleBabysitter, Task: "watch nobody"},
	}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	now := time.Unix(0, 0).UTC()
	if err := runner.Logs().Append("t1", contracts.LogEntry{AgentID: "agent-hub", Kind: contracts.LogText, Text: "hub line", At: now}); err != nil {
		t.Fatalf("append: %v", err)
	}

	// A member of the thread may read a teammate's log; a stranger to the
	// thread and an anonymous caller may not.
	if rec := postLocalToolCall(t, srv, `{"threadId":"t1","agentId":"agent-other","kind":"agent-logs","to":"hub"}`); rec.Code != http.StatusOK {
		t.Fatalf("teammate call = %d: %s", rec.Code, rec.Body.String())
	}
	// A babysitter paired with the target reads its pair's log live, by name
	// or id.
	for _, to := range []string{"hub", "agent-hub"} {
		body := `{"threadId":"t1","agentId":"agent-watcher","kind":"agent-logs","to":"` + to + `"}`
		rec := postLocalToolCall(t, srv, body)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hub line") {
			t.Fatalf("paired babysitter call (to %q) = %d body=%q, want 200 with the log", to, rec.Code, rec.Body.String())
		}
	}
	for _, agentID := range []string{"agent-elsewhere", ""} {
		body := `{"threadId":"t1","agentId":"` + agentID + `","kind":"agent-logs","to":"hub"}`
		if rec := postLocalToolCall(t, srv, body); rec.Code != http.StatusForbidden {
			t.Fatalf("outside call (%q) = %d, want 403", agentID, rec.Code)
		}
	}
	// The agent id is self-declared, so the peer decides: a remote lead is
	// refused too.
	if rec := postToolCall(t, srv, `{"threadId":"t1","agentId":"agent-orchestrator","kind":"agent-logs","to":"hub"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("remote call = %d, want 403", rec.Code)
	}

	cases := []struct {
		name string
		body string
		want string
	}{
		{"blank to", `{"threadId":"t1","agentId":"agent-orchestrator","kind":"agent-logs","to":"  "}`, "to is required"},
		{"unknown agent", `{"threadId":"t1","agentId":"agent-orchestrator","kind":"agent-logs","to":"ghost"}`, "unknown agent ghost"},
		{"unknown thread", `{"threadId":"t9","agentId":"agent-orchestrator","kind":"agent-logs","to":"hub"}`, "unknown thread t9"},
	}
	for _, tc := range cases {
		rec := postLocalToolCall(t, srv, tc.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s: status=%d body=%q, want 400 mentioning %q", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
	}
}

func TestAgentLogsReturnsTargetAgentsLines(t *testing.T) {
	ctx := context.Background()
	eng, runner, srv := newMessageFixture(t)
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c0", Type: contracts.CmdThreadCreate, ThreadID: "t1"}); err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if err := runner.Dispatch(ctx, "t1", []contracts.DispatchTask{
		{AgentID: "agent-hub", Name: "hub", Role: contracts.RoleExecutor, Task: "hub work"},
		{AgentID: "agent-spoke", Name: "spoke", Role: contracts.RoleExecutor, Task: "spoke work"},
	}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	logs := runner.Logs()
	now := time.Unix(0, 0).UTC()
	for _, e := range []contracts.LogEntry{
		{AgentID: "agent-hub", Kind: contracts.LogText, Text: "hub line one", At: now},
		{AgentID: "agent-spoke", Kind: contracts.LogText, Text: "spoke line one", At: now},
		{AgentID: "agent-hub", Kind: contracts.LogTool, Text: "$ go test ./...", At: now},
		{AgentID: "agent-hub", Kind: contracts.LogError, Text: "boom", At: now},
		{AgentID: "agent-spoke", Kind: contracts.LogText, Text: "spoke line two", At: now},
	} {
		if err := logs.Append("t1", e); err != nil {
			t.Fatalf("append: %v", err)
		}
	}

	rec := postLocalToolCall(t, srv, `{"threadId":"t1","agentId":"agent-orchestrator","kind":"agent-logs","to":"hub"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent-logs = %d: %s", rec.Code, rec.Body.String())
	}
	var reply struct {
		OK        bool   `json:"ok"`
		Agent     string `json:"agent"`
		Name      string `json:"name"`
		Lines     int    `json:"lines"`
		Truncated bool   `json:"truncated"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode reply: %v\n%s", err, rec.Body.String())
	}
	if !reply.OK || reply.Agent != "agent-hub" || reply.Name != "hub" || reply.Lines != 3 || reply.Truncated {
		t.Fatalf("reply = %+v, want hub agent, 3 lines, not truncated", reply)
	}
	for _, want := range []string{"hub line one", "[tool] $ go test ./...", "[error] boom"} {
		if !strings.Contains(reply.Text, want) {
			t.Fatalf("reply text lacks %q:\n%s", want, reply.Text)
		}
	}
	if strings.Contains(reply.Text, "spoke") {
		t.Fatalf("reply text carries another agent's lines:\n%s", reply.Text)
	}

	// An agent id selects that agent, and the entries keep file order.
	rec = postLocalToolCall(t, srv, `{"threadId":"t1","agentId":"agent-orchestrator","kind":"agent-logs","to":"agent-spoke"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent-logs by id = %d: %s", rec.Code, rec.Body.String())
	}
	reply = struct {
		OK        bool   `json:"ok"`
		Agent     string `json:"agent"`
		Name      string `json:"name"`
		Lines     int    `json:"lines"`
		Truncated bool   `json:"truncated"`
		Text      string `json:"text"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if reply.Agent != "agent-spoke" || reply.Name != "spoke" || reply.Lines != 2 {
		t.Fatalf("reply = %+v, want spoke agent, 2 lines", reply)
	}
	if !strings.Contains(reply.Text, "spoke line one\n") || strings.Index(reply.Text, "spoke line one") > strings.Index(reply.Text, "spoke line two") {
		t.Fatalf("spoke text is not oldest first:\n%s", reply.Text)
	}
}

// A babysitter polls incrementally: the first call returns the log and the
// offset to resume from, the next returns only the newer lines, and an
// out-of-range offset is refused rather than silently slicing.
func TestAgentLogsSincePollsIncrementally(t *testing.T) {
	ctx := context.Background()
	eng, runner, srv := newMessageFixture(t)
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c0", Type: contracts.CmdThreadCreate, ThreadID: "t1"}); err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if err := runner.Dispatch(ctx, "t1", []contracts.DispatchTask{
		{AgentID: "agent-hub", Name: "hub", Role: contracts.RoleExecutor, Task: "hub work"},
	}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	logs := runner.Logs()
	now := time.Unix(0, 0).UTC()
	for _, e := range []contracts.LogEntry{
		{AgentID: "agent-hub", Kind: contracts.LogText, Text: "line one", At: now},
		{AgentID: "agent-hub", Kind: contracts.LogText, Text: "line two", At: now},
	} {
		if err := logs.Append("t1", e); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	call := func(since int) (int, map[string]any) {
		body := `{"threadId":"t1","agentId":"agent-orchestrator","kind":"agent-logs","to":"hub","since":` + jsonNumber(since) + `}`
		rec := postLocalToolCall(t, srv, body)
		if rec.Code != http.StatusOK {
			return rec.Code, nil
		}
		var reply map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatalf("decode reply: %v", err)
		}
		return rec.Code, reply
	}

	code, reply := call(0)
	if code != http.StatusOK || reply["text"] != "line one\nline two\n" || reply["nextSince"].(float64) != 2 {
		t.Fatalf("first poll = %d %+v, want both lines and nextSince 2", code, reply)
	}
	if err := logs.Append("t1", contracts.LogEntry{AgentID: "agent-hub", Kind: contracts.LogText, Text: "line three", At: now}); err != nil {
		t.Fatalf("append: %v", err)
	}
	code, reply = call(2)
	if code != http.StatusOK || reply["text"] != "line three\n" || reply["nextSince"].(float64) != 3 {
		t.Fatalf("second poll = %d %+v, want only the new line and nextSince 3", code, reply)
	}
	for _, tc := range []struct {
		since int
		want  string
	}{
		{-1, "since must not be negative"},
		{99, "since is past the end of the log"},
	} {
		body := `{"threadId":"t1","agentId":"agent-orchestrator","kind":"agent-logs","to":"hub","since":` + jsonNumber(tc.since) + `}`
		rec := postLocalToolCall(t, srv, body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("since %d: status=%d body=%q, want 400 mentioning %q", tc.since, rec.Code, rec.Body.String(), tc.want)
		}
	}
}

// jsonNumber renders an int for a hand-built JSON body.
func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// A repeated roster name resolves to the newest agent carrying it, running or
// terminal: the latest run is the one whose log the lead wants.
func TestAgentLogsResolvesRepeatedNameToNewestRun(t *testing.T) {
	ctx := context.Background()
	eng, runner, srv := newMessageFixture(t)
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c0", Type: contracts.CmdThreadCreate, ThreadID: "t1"}); err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if err := runner.Dispatch(ctx, "t1", []contracts.DispatchTask{
		{AgentID: "agent-hub", Name: "hub", Role: contracts.RoleExecutor, Task: "hub work"},
	}); err != nil {
		t.Fatalf("dispatch hub: %v", err)
	}
	if err := runner.Dispatch(ctx, "t1", []contracts.DispatchTask{
		{AgentID: "agent-hub2", Name: "hub", Role: contracts.RoleExecutor, Task: "hub work again"},
	}); err != nil {
		t.Fatalf("dispatch hub again: %v", err)
	}
	logs := runner.Logs()
	now := time.Unix(0, 0).UTC()
	_ = logs.Append("t1", contracts.LogEntry{AgentID: "agent-hub", Kind: contracts.LogText, Text: "first run", At: now})
	_ = logs.Append("t1", contracts.LogEntry{AgentID: "agent-hub2", Kind: contracts.LogText, Text: "second run", At: now})

	rec := postLocalToolCall(t, srv, `{"threadId":"t1","agentId":"agent-orchestrator","kind":"agent-logs","to":"hub"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent-logs = %d: %s", rec.Code, rec.Body.String())
	}
	var reply struct {
		Agent string `json:"agent"`
		Lines int    `json:"lines"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if reply.Agent != "agent-hub2" || reply.Lines != 1 || reply.Text != "second run\n" {
		t.Fatalf("reply = %+v, want the newest hub run only", reply)
	}
}
