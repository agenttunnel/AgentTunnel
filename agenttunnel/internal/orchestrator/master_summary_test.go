package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

func TestBusinessWeekStartIsMondayMidnight(t *testing.T) {
	want := time.Date(2026, 12, 7, 0, 0, 0, 0, time.Local)
	for _, now := range []time.Time{
		time.Date(2026, 12, 7, 0, 0, 0, 0, time.Local),    // Monday, first instant
		time.Date(2026, 12, 9, 15, 30, 0, 0, time.Local),  // Wednesday afternoon
		time.Date(2026, 12, 13, 23, 59, 0, 0, time.Local), // Sunday night
	} {
		if got := businessWeekStart(now); !got.Equal(want) {
			t.Fatalf("businessWeekStart(%v) = %v, want %v", now, got, want)
		}
	}
}

func TestMasterSummaryCoversThisWeeksThreads(t *testing.T) {
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	_, m, eng, ctx := newMasterHarness(t, masterScript(promptFile, "Parser rewrite is in progress."))
	m.settings.AddProject(settings.Project{ID: "p1", Name: "Proj One", Path: t.TempDir()})
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "th_p1", Title: "Parser rewrite", ProjectID: "p1"}); err != nil {
		t.Fatal(err)
	}

	// The harness clock is the Unix epoch, so the thread is stamped 1970. An hour
	// after the epoch falls in the week that began on Monday 29 December 1969,
	// which keeps the thread inside the window.
	res, err := m.Summarize(ctx, time.Unix(0, 0).Add(time.Hour))
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if res.Summary != "Parser rewrite is in progress." {
		t.Fatalf("summary = %q", res.Summary)
	}
	if res.Threads != 1 {
		t.Fatalf("threads = %d, want 1", res.Threads)
	}
	prompt := readPromptFile(t, promptFile)
	for _, want := range []string{"Proj One", "th_p1", "Parser rewrite", "Business week starts", "no action proposals"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestMasterSummarySkipsModelWhenNothingWasActive(t *testing.T) {
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	_, m, eng, ctx := newMasterHarness(t, masterScript(promptFile, "should not run"))
	m.settings.AddProject(settings.Project{ID: "p1", Name: "Proj One", Path: t.TempDir()})
	if err := eng.Dispatch(ctx, contracts.Command{ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "th_p1", Title: "Idle", ProjectID: "p1"}); err != nil {
		t.Fatal(err)
	}

	// The thread is stamped 1970 and never ran, so the real current week holds
	// nothing and the model must not be called.
	res, err := m.Summarize(ctx, time.Now())
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if res.Threads != 0 || res.Summary != "No threads were active this business week." {
		t.Fatalf("got %+v", res)
	}
	if _, err := os.Stat(promptFile); !os.IsNotExist(err) {
		t.Fatalf("the model was called for an empty week (stat err %v)", err)
	}
}
