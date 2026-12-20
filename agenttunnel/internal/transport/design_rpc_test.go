package transport

import (
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// thread.setDesign carries the designer count onto the thread summary, and
// clearing design drops both.
func TestSetDesignCarriesDesignerCount(t *testing.T) {
	f, _ := newReviewFixture(t)
	id := f.createThread("Queue", false)

	f.mustCall("thread.setDesign", map[string]any{
		"threadId": id, "harness": "opencode", "model": "design-model", "designers": 3,
	})
	st := f.state(id)
	if !st.Designing() || st.DesignerCount() != 3 {
		t.Fatalf("designing = %v, designers = %d, want designing with 3", st.Designing(), st.DesignerCount())
	}
	if st.DesignRuntime == nil || st.DesignRuntime.Model != "design-model" {
		t.Fatalf("design runtime = %+v, want the singular designer preserved", st.DesignRuntime)
	}

	res, err := f.disp.Handle(f.ctx, Request{Method: "thread.list"})
	if err != nil {
		t.Fatalf("thread.list: %v", err)
	}
	list, ok := res.([]ThreadSummary)
	if !ok {
		t.Fatalf("thread.list result = %T, want []ThreadSummary", res)
	}
	var summary *ThreadSummary
	for i := range list {
		if list[i].ID == id {
			summary = &list[i]
		}
	}
	if summary == nil || summary.Designers != 3 {
		t.Fatalf("summary designers = %+v, want 3", summary)
	}
	if summary.DesignRuntime == nil || summary.DesignRuntime.Model != "design-model" {
		t.Fatalf("summary design runtime = %+v", summary.DesignRuntime)
	}

	// A caller that changes only the designer keeps the panel size.
	f.mustCall("thread.setDesign", map[string]any{"threadId": id, "harness": "opencode", "model": "other-model"})
	if st = f.state(id); st.DesignerCount() != 3 || st.DesignRuntime.Model != "other-model" {
		t.Fatalf("omitted designers: count = %d, model = %+v, want 3 kept", st.DesignerCount(), st.DesignRuntime)
	}
	f.mustCall("thread.setDesign", map[string]any{"threadId": id, "harness": "opencode", "model": "other-model", "designers": 1})
	if st = f.state(id); st.DesignerCount() != 1 {
		t.Fatalf("explicit designers=1: count = %d, want 1", st.DesignerCount())
	}

	// Clearing design resets the count as well.
	f.mustCall("thread.setDesign", map[string]any{"threadId": id})
	st = f.state(id)
	if st.Designing() || st.Designers != 0 {
		t.Fatalf("after clear: designing = %v, designers = %d", st.Designing(), st.Designers)
	}
	if _, err := f.call("thread.setDesign", map[string]any{
		"threadId": id, "harness": "opencode", "designers": contracts.MaxDesigners + 1,
	}); err == nil {
		t.Fatal("more than MaxDesigners should be rejected")
	}
}
