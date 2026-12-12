package transport

// The windowed thread.get: without params the read model ships whole; with a
// messagesLimit the messages hold only the newest window plus the counts a
// client needs to page older turns. The scale numbers behind this live in
// thread_get_scale_test.go: payloads grow linearly, and past a few hundred
// turns a window costs a fraction of the whole history.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// windowed runs thread.get with the raw params and returns the JSON shape the
// client sees, so field shadowing is part of what is tested.
func windowed(tb testing.TB, eng *domain.Engine, params string) map[string]any {
	tb.Helper()
	disp := NewDispatcher(DispatcherDeps{Engine: eng})
	res, err := disp.Handle(context.Background(), Request{ID: "1", Method: "thread.get", Params: json.RawMessage(params)})
	if err != nil {
		tb.Fatalf("thread.get %s: %v", params, err)
	}
	out, err := json.Marshal(res)
	if err != nil {
		tb.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		tb.Fatalf("unmarshal: %v", err)
	}
	return m
}

func windowIDs(tb testing.TB, m map[string]any) []string {
	tb.Helper()
	raw, ok := m["messages"].([]any)
	if !ok {
		tb.Fatalf("messages = %T, want a list", m["messages"])
	}
	ids := make([]string, len(raw))
	for i, r := range raw {
		msg, ok := r.(map[string]any)
		if !ok {
			tb.Fatalf("message %d = %T", i, r)
		}
		ids[i] = msg["id"].(string)
	}
	return ids
}

func number(tb testing.TB, m map[string]any, key string) int {
	tb.Helper()
	v, ok := m[key].(float64)
	if !ok {
		tb.Fatalf("%s = %T, want a number", key, m[key])
	}
	return int(v)
}

func newThread(tb testing.TB, turns int) (*domain.Engine, context.Context) {
	tb.Helper()
	eng := domain.NewEngine(domain.NewMemoryStore(), nil)
	eng.Start(context.Background())
	tb.Cleanup(eng.Close)
	return eng, buildThread(tb, eng, turns)
}

func TestThreadGetWithoutWindowShipsTheWholeModel(t *testing.T) {
	eng, _ := newThread(t, 3)
	m := windowed(t, eng, `{"threadId":"t1"}`)
	if _, ok := m["messagesTotal"]; ok {
		t.Error("a plain thread.get must not grow window fields")
	}
	if got := len(windowIDs(t, m)); got != 9 { // 3 turns x (prompt + two replies)
		t.Fatalf("plain messages = %d, want all 9", got)
	}
}

func TestThreadGetWindowShipsNewestMessagesAndCounts(t *testing.T) {
	eng, _ := newThread(t, 40)
	m := windowed(t, eng, `{"threadId":"t1","messagesLimit":10}`)
	ids := windowIDs(t, m)
	if len(ids) != 10 {
		t.Fatalf("window = %d messages, want 10", len(ids))
	}
	if got := ids[len(ids)-1]; got != "m-39-executor-1" {
		t.Fatalf("window ends at %q, want the newest message", got)
	}
	if got := number(t, m, "messagesTotal"); got != 120 {
		t.Fatalf("messagesTotal = %d, want 120", got)
	}
	if got := number(t, m, "messagesRemain"); got != 110 {
		t.Fatalf("messagesRemain = %d, want 110", got)
	}
	// Everything else the read model holds still ships.
	if m["id"] != "t1" {
		t.Fatalf("windowed view lost the thread id: %v", m["id"])
	}
}

func TestThreadGetPagesBackwardFromABeforeID(t *testing.T) {
	eng, _ := newThread(t, 40)
	first := windowed(t, eng, `{"threadId":"t1","messagesLimit":10}`)
	before := windowIDs(t, first)[0]
	page := windowed(t, eng, `{"threadId":"t1","messagesLimit":5,"messagesBefore":"`+before+`"}`)
	ids := windowIDs(t, page)
	if len(ids) != 5 {
		t.Fatalf("paged window = %d messages, want 5", len(ids))
	}
	for _, id := range ids {
		if id == before {
			t.Fatal("the before-id itself must not be in the window")
		}
	}
	if got := number(t, page, "messagesRemain"); got != 105 {
		t.Fatalf("messagesRemain = %d, want 105", got)
	}
	if got := number(t, page, "messagesTotal"); got != 120 {
		t.Fatalf("messagesTotal = %d, want the whole thread's count", got)
	}
}

func TestThreadGetWindowLargerThanHistoryShipsAll(t *testing.T) {
	eng, _ := newThread(t, 4)
	m := windowed(t, eng, `{"threadId":"t1","messagesLimit":1000}`)
	if got := len(windowIDs(t, m)); got != 12 {
		t.Fatalf("window = %d, want every message", got)
	}
	if got := number(t, m, "messagesRemain"); got != 0 {
		t.Fatalf("messagesRemain = %d, want 0", got)
	}
}

func TestThreadGetBeforeAnUnknownIDRefuses(t *testing.T) {
	eng, _ := newThread(t, 2)
	disp := NewDispatcher(DispatcherDeps{Engine: eng})
	_, err := disp.Handle(context.Background(), Request{
		ID: "1", Method: "thread.get",
		Params: json.RawMessage(`{"threadId":"t1","messagesLimit":5,"messagesBefore":"gone"}`),
	})
	if err == nil || !strings.Contains(err.Error(), "is not in thread") {
		t.Fatalf("err = %v, want the refused before-id", err)
	}
}
