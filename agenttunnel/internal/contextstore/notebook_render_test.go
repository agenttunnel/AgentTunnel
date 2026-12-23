package contextstore

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestClipMiddleKeepsHeadAndTail(t *testing.T) {
	s := "HEAD" + strings.Repeat("x", 10000) + "STATUS: pass"
	got := ClipMiddle(s, 1000)
	if !strings.HasPrefix(got, "HEAD") || !strings.HasSuffix(got, "STATUS: pass") || !strings.Contains(got, "bytes clipped") {
		t.Fatalf("clip lost an end or its marker: %q", got)
	}
	if len(got) > 1100 {
		t.Fatalf("clipped to %d bytes, want about 1000", len(got))
	}
	if short := ClipMiddle("short", 1000); short != "short" {
		t.Fatalf("short value changed: %q", short)
	}
}

// A notebook that grew past the budget renders its newest entries and says how
// many it left out; the curated context key stays whatever its age.
func TestRenderDropsOldestEntriesPastTheBudget(t *testing.T) {
	n := NewNotebook()
	now := time.Unix(1_700_000_000, 0)
	n.clock = func() time.Time { now = now.Add(time.Second); return now }
	n.Set(ContextKey, "CURATED-SUMMARY", "curator")
	chunk := strings.Repeat("n", 4000)
	for i := 0; i < 20; i++ {
		n.Append("notes", chunk+string(rune('a'+i)), "agent")
	}
	got := n.Render()
	if len(got) > renderBudgetBytes+2000 {
		t.Fatalf("render is %d bytes, budget %d", len(got), renderBudgetBytes)
	}
	if !strings.Contains(got, "CURATED-SUMMARY") {
		t.Fatal("the curated context was dropped")
	}
	if !strings.Contains(got, string(rune('a'+19))) || strings.Contains(got, chunk+"a\n") {
		t.Fatal("render kept the oldest note instead of the newest")
	}
	if !strings.Contains(got, "older entries omitted") {
		t.Fatalf("render does not say it dropped entries:\n%.200s", got)
	}
}

func TestRenderUnderBudgetIsUnchanged(t *testing.T) {
	n := NewNotebook()
	n.Set("a", "one", "x")
	n.Append("b", "two", "y")
	if got, want := n.Render(), "## Shared context\n\n### a\n- [x] one\n\n### b\n- [y] two\n"; got != want {
		t.Fatalf("render = %q, want %q", got, want)
	}
}

// Results an agent depends on are never dropped for newer ones, however many
// there are: they share the budget instead.
func TestRenderWithAlwaysKeepsDependencies(t *testing.T) {
	n := NewNotebook()
	var always []string
	for i := range 20 {
		key := fmt.Sprintf("dep%d", i)
		n.Set(key, fmt.Sprintf("DEP%d. ", i)+strings.Repeat("d", 4200), "a")
		always = append(always, key)
	}
	for i := range 9 {
		n.Set(fmt.Sprintf("new%d", i), strings.Repeat("x", 4200), "b")
	}
	if strings.Contains(n.Render(), "DEP0.") {
		t.Fatal("test setup: the plain rendering should have dropped the oldest entry")
	}
	for _, keys := range [][]string{always[:1], always} {
		out := n.RenderWith(RenderOptions{Always: keys})
		for i := range keys {
			if !strings.Contains(out, fmt.Sprintf("DEP%d.", i)) {
				t.Fatalf("%d dependencies: dep%d missing", len(keys), i)
			}
		}
		if len(out) > renderBudgetBytes+4096 {
			t.Fatalf("%d dependencies: rendering is %d bytes", len(keys), len(out))
		}
	}
}
