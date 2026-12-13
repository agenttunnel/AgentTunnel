package transport

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// thread.setGroup labels a thread, trims the label, and the label reaches the
// thread's summary so the sidebar can cluster by it. An empty label ungroups.
func TestSetGroupLabelsThreadInSummary(t *testing.T) {
	ctx := context.Background()
	eng, runner, _ := newMessageFixture(t)
	disp := NewDispatcher(DispatcherDeps{Engine: eng, Runner: runner})
	createThreadForTool(t, eng, "t1", nil)

	params, _ := json.Marshal(map[string]any{"threadId": "t1", "group": "  Auth refactor  "})
	if _, err := disp.Handle(ctx, Request{ID: "1", Method: "thread.setGroup", Params: params}); err != nil {
		t.Fatalf("setGroup: %v", err)
	}
	st, err := eng.State(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Group != "Auth refactor" {
		t.Fatalf("state group = %q", st.Group)
	}

	list, err := disp.Handle(ctx, Request{ID: "2", Method: "thread.list", Params: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("thread.list: %v", err)
	}
	raw, _ := json.Marshal(list)
	if !strings.Contains(string(raw), `"group":"Auth refactor"`) {
		t.Fatalf("thread.list does not carry the group: %s", raw)
	}

	params, _ = json.Marshal(map[string]any{"threadId": "t1", "group": ""})
	if _, err := disp.Handle(ctx, Request{ID: "3", Method: "thread.setGroup", Params: params}); err != nil {
		t.Fatalf("clear group: %v", err)
	}
	st, _ = eng.State(ctx, "t1")
	if st.Group != "" {
		t.Fatalf("group after clear = %q", st.Group)
	}
}
