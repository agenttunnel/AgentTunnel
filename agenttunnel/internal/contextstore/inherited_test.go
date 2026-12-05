package contextstore

import (
	"fmt"
	"strings"
	"testing"
)

func TestInheritedRenderKeepsNewestLearnings(t *testing.T) {
	c := NewInheritedContext(t.TempDir())
	if err := c.Ensure(); err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		if err := c.Record(fmt.Sprintf("learning %03d %s", i, strings.Repeat("z", 200))); err != nil {
			t.Fatal(err)
		}
	}
	out, _ := c.Render()
	if !strings.Contains(out, "# Learnings log") || !strings.Contains(out, "learning 099") {
		t.Fatalf("render should keep the heading and the newest learning:\n%s", out)
	}
	if strings.Contains(out, "learning 000") || !strings.Contains(out, "older lines omitted") {
		t.Fatalf("render should drop and count the oldest learnings:\n%s", out)
	}
	if guide, _ := c.Guide(); !strings.Contains(out, guide) {
		t.Fatal("the guide must render whole")
	}
	if log, _ := c.Log(); !strings.Contains(log, "learning 000") {
		t.Fatal("LOG.md must keep every learning")
	}
}

func TestInheritedRenderShortLogIsWhole(t *testing.T) {
	c := NewInheritedContext(t.TempDir())
	if err := c.Record("prefer table-driven tests"); err != nil {
		t.Fatal(err)
	}
	out, _ := c.Render()
	if !strings.Contains(out, "prefer table-driven tests") || strings.Contains(out, "omitted") {
		t.Fatalf("a short log should render whole:\n%s", out)
	}
}

func TestInheritedRecordStoresOneClippedLine(t *testing.T) {
	c := NewInheritedContext(t.TempDir())
	if err := c.Record("first\nsecond " + strings.Repeat("w", 2000)); err != nil {
		t.Fatal(err)
	}
	log, _ := c.Log()
	lines := strings.Split(strings.TrimSpace(log), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "- first second ") || len(last) > learningBytes+40 {
		t.Fatalf("learning should be one clipped line, got %d bytes", len(last))
	}
}
