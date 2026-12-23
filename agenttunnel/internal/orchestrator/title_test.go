package orchestrator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// titleScript fakes a harness for every title generation. A title call is
// recognized by its prompt ("Name this coding session"); the start-of-turn call
// sees only the user message while the after-turn reviews carry the current
// title, so each turn answers a distinct title. Every other invocation is a
// turn pass, which spins until gate exists — the test writes it only once the
// first rename has landed, so the turn cannot finish before the start title
// does.
func titleScript(gate string) string {
	return fmt.Sprintf(`case "$1" in
*"Name this coding session"*)
  case "$1" in
  *"Current title: Titled After The Cycle"*)
    case "$1" in
    *"round two, other priorities"*) printf '{"type":"text","text":"Titled After Round Two"}\n' ;;
    *) printf '{"type":"text","text":"Titled After The Cycle"}\n' ;;
    esac
    exit 0 ;;
  *"What the team did"*) printf '{"type":"text","text":"Titled After The Cycle"}\n' ;;
  *) printf '{"type":"text","text":"Titled From The Prompt"}\n' ;;
  esac
  exit 0 ;;
esac
while [ ! -f %q ]; do :; done
printf '{"type":"text","text":"the first cycle is done"}\n'`, gate)
}

// nextTitle waits for the next thread.renamed event. The deadline only fails
// the test; the success path is driven by typed events.
func nextTitle(t *testing.T, renames <-chan string) string {
	t.Helper()
	select {
	case title := <-renames:
		return title
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for a thread.renamed event")
		return ""
	}
}

// TestRunTurnTitlesThreadAtStartAndAfterEveryTurn pins the title behavior on
// every turn shape: a fresh thread is named from the prompt alone while its
// first turn is still running, and every completed turn reviews the title
// against the current request and summary, replacing it when the review says
// it no longer fits.
func TestRunTurnTitlesThreadAtStartAndAfterEveryTurn(t *testing.T) {
	modes := []struct {
		name  string
		setup func(t *testing.T, eng *domain.Engine, ctx context.Context)
	}{
		{name: "team", setup: func(*testing.T, *domain.Engine, context.Context) {}},
		{name: "solo", setup: func(t *testing.T, eng *domain.Engine, ctx context.Context) {
			setSoloRuntime(t, eng, ctx, contracts.LeadRuntime{Harness: contracts.HarnessOpenCode})
		}},
		{name: "plan", setup: func(t *testing.T, eng *domain.Engine, ctx context.Context) {
			setPlanRuntimes(t, eng, ctx, opencode("plan-model"))
		}},
		{name: "design", setup: func(t *testing.T, eng *domain.Engine, ctx context.Context) {
			setDesignRuntime(t, eng, ctx, opencode("design-model"))
		}},
	}
	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			gate := filepath.Join(t.TempDir(), "titled")
			r, eng, ctx := newPromptHarness(t, titleScript(gate))
			tc.setup(t, eng, ctx)
			events, unsub := eng.Subscribe("t1")
			defer unsub()

			renames := make(chan string, 8)
			go func() {
				for ev := range events {
					if renamed, ok := ev.Payload.(contracts.ThreadRenamed); ok {
						renames <- renamed.Title
					}
				}
			}()

			turnDone := make(chan error, 1)
			go func() { turnDone <- New(r).RunTurn(ctx, "t1", "please summarize the work") }()

			// The turn's pass is parked on the gate until this rename lands, so
			// the turn is provably still running when the thread gets its first title.
			if title := nextTitle(t, renames); title != "Titled From The Prompt" {
				t.Fatalf("start-of-thread title = %q", title)
			}
			if err := os.WriteFile(gate, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := <-turnDone; err != nil {
				t.Fatalf("run turn: %v", err)
			}

			// The completed cycle renames again, now from the prompt plus the summary.
			if title := nextTitle(t, renames); title != "Titled After The Cycle" {
				t.Fatalf("after-cycle title = %q", title)
			}
			state, _ := eng.State(ctx, "t1")
			if state.Title != "Titled After The Cycle" {
				t.Fatalf("thread title = %q", state.Title)
			}

			// Every later turn reviews the title too, and a better title lands.
			if err := New(r).RunTurn(ctx, "t1", "round two, other priorities"); err != nil {
				t.Fatalf("second turn: %v", err)
			}
			if title := nextTitle(t, renames); title != "Titled After Round Two" {
				t.Fatalf("after-second-turn title = %q", title)
			}
			state, _ = eng.State(ctx, "t1")
			if state.Title != "Titled After Round Two" {
				t.Fatalf("thread title after second turn = %q", state.Title)
			}
		})
	}
}

// TestTitleReviewKeepsAnUnchangedTitle pins that a review returning the current
// title leaves the thread alone instead of emitting a no-op rename.
func TestTitleReviewKeepsAnUnchangedTitle(t *testing.T) {
	r, eng, ctx := newPromptHarness(t, `case "$1" in
*"Current title: Existing Title"*) printf '{"type":"text","text":"Existing Title"}\n' ;;
*) printf '{"type":"text","text":"Wrong Prompt Title"}\n' ;;
esac`)
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "rename", Type: contracts.CmdThreadRename, ThreadID: "t1", Title: "Existing Title",
	}); err != nil {
		t.Fatal(err)
	}
	role, _ := r.roles.Get(contracts.RoleOrchestrator)
	r.generateTitle(ctx, "t1", role, "Existing Title", "next request", "what changed")
	state, _ := eng.State(ctx, "t1")
	if state.Title != "Existing Title" {
		t.Fatalf("title = %q, want the unchanged title", state.Title)
	}
}

// TestTitleReviewDoesNotOverwriteAConcurrentRename pins that a user's rename
// during the model call wins over the earlier title decision.
func TestTitleReviewDoesNotOverwriteAConcurrentRename(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		close(started)
		<-release
		return providers.CommandSpec{
			Binary:    "sh",
			Args:      []string{"-c", `printf '{"type":"text","text":"Model Title"}\n'`},
			PromptVia: "stdin",
		}, nil
	})
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "rename-1", Type: contracts.CmdThreadRename, ThreadID: "t1", Title: "Existing Title",
	}); err != nil {
		t.Fatal(err)
	}
	role, _ := r.roles.Get(contracts.RoleOrchestrator)
	done := make(chan struct{})
	go func() {
		r.generateTitle(ctx, "t1", role, "Existing Title", "next request", "what changed")
		close(done)
	}()
	<-started
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "rename-2", Type: contracts.CmdThreadRename, ThreadID: "t1", Title: "User Title",
	}); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	state, _ := eng.State(ctx, "t1")
	if state.Title != "User Title" {
		t.Fatalf("title = %q, want the user's rename to stand", state.Title)
	}
}

// TestBuildTitleReviewPrompt pins what the review model sees: the opening that
// marks a title session, the current title, the turn's request and summary.
func TestBuildTitleReviewPrompt(t *testing.T) {
	prompt := BuildTitleReviewPrompt("Old Title", "add the tests", "the tests pass")
	for _, want := range []string{
		"Name this coding session",
		"Current title: Old Title",
		"reply with the current title unchanged",
		"add the tests",
		"What the team did:",
		"the tests pass",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("review prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(BuildTitlePrompt("add the tests", "the tests pass"), "Current title:") {
		t.Fatal("the first-naming prompt should not claim an existing title")
	}
}
