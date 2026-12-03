package orchestrator

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
)

func TestSaveContextKeepsOwnerAndReachesPrompts(t *testing.T) {
	r, eng, ctx := newHarness(t, `printf '{"type":"text","text":"ok"}\n'`)
	if err := r.SaveContext(ctx, "t1", "agent-impl", "  API   shape ", " POST /v1/items returns 201 "); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveContext(ctx, "t1", "", "Goal", "ship it"); err != nil {
		t.Fatal(err)
	}
	st, _ := eng.State(ctx, "t1")
	if got := st.Shared["API shape"]; got != "POST /v1/items returns 201" {
		t.Fatalf("card text = %q", got)
	}
	if got := st.SharedAuthors["API shape"]; got != "agent-impl" {
		t.Fatalf("card owner = %q, want the saving agent", got)
	}
	if got := st.SharedAuthors["Goal"]; got != orchestratorAgentID {
		t.Fatalf("an unattributed card is owned by %q, want the orchestrator", got)
	}
	// Teammates read the hub through the notebook.
	if rendered := r.Notebook("t1").Render(); !strings.Contains(rendered, "### API shape") || !strings.Contains(rendered, "[agent-impl] POST /v1/items") {
		t.Fatalf("notebook does not carry the card:\n%s", rendered)
	}
}

func TestSaveContextSameTitleReplacesAndTakesOver(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	_ = r.SaveContext(ctx, "t1", "agent-a", "Plan", "v1")
	_ = r.SaveContext(ctx, "t1", "agent-b", "Plan", "v2")
	st, _ := eng.State(ctx, "t1")
	if st.Shared["Plan"] != "v2" || st.SharedAuthors["Plan"] != "agent-b" || len(st.SharedOrder) != 1 {
		t.Fatalf("plan = %q by %q, order %v", st.Shared["Plan"], st.SharedAuthors["Plan"], st.SharedOrder)
	}
	if got := r.Notebook("t1").Get("Plan"); len(got) != 1 || got[0].Value != "v2" {
		t.Fatalf("notebook entries = %+v, want only v2", got)
	}
}

func TestSaveContextRefusesBadCards(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	cases := map[string][2]string{
		"no title":   {"", "text"},
		"no text":    {"title", "  "},
		"long title": {strings.Repeat("t", maxCardTitle+1), "text"},
		"long text":  {"title", strings.Repeat("x", maxCardText+1)},
		"notes key":  {"notes", "text"},
		"summary":    {ContextKey, "text"},
		"result key": {"result_impl", "text"},
	}
	for name, c := range cases {
		if err := r.SaveContext(ctx, "t1", "agent-a", c[0], c[1]); !errors.Is(err, ErrInvalidCard) {
			t.Errorf("%s: err = %v, want ErrInvalidCard", name, err)
		}
	}
	st, _ := eng.State(ctx, "t1")
	if len(st.Shared) != 0 {
		t.Fatalf("refused cards were stored: %v", st.Shared)
	}
}

func TestSaveContextCapsTheHubButStillUpdates(t *testing.T) {
	r, _, ctx := newHarness(t, `true`)
	for i := range maxCards {
		if err := r.SaveContext(ctx, "t1", "agent-a", fmt.Sprintf("card %d", i), "t"); err != nil {
			t.Fatalf("card %d: %v", i, err)
		}
	}
	if err := r.SaveContext(ctx, "t1", "agent-a", "one too many", "t"); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("over the cap: err = %v, want ErrInvalidCard", err)
	}
}

func TestSaveContextUnknownThread(t *testing.T) {
	r, _, ctx := newHarness(t, `true`)
	if err := r.SaveContext(ctx, "nope", "agent-a", "t", "x"); err == nil {
		t.Fatal("saved a card on a thread that does not exist")
	}
}

func TestSyncCardFollowsNotebookEditsAndDeletes(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	if err := r.SaveContext(ctx, "t1", "agent-a", "Plan", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveContext(ctx, "t1", "agent-b", "Goal", "ship"); err != nil {
		t.Fatal(err)
	}
	nb := r.Notebook("t1")

	if err := nb.Edit("Plan", 0, "v2", contextstore.UserAuthor); err != nil {
		t.Fatal(err)
	}
	if err := r.SyncCard(ctx, "t1", "Plan"); err != nil {
		t.Fatal(err)
	}
	st, _ := eng.State(ctx, "t1")
	if st.Shared["Plan"] != "v2" || st.SharedAuthors["Plan"] != "agent-a" {
		t.Fatalf("edited card = %q by %q, want v2 still owned by agent-a", st.Shared["Plan"], st.SharedAuthors["Plan"])
	}

	if err := nb.Remove("Plan", 0); err != nil {
		t.Fatal(err)
	}
	if err := r.SyncCard(ctx, "t1", "Plan"); err != nil {
		t.Fatal(err)
	}
	st, _ = eng.State(ctx, "t1")
	if _, ok := st.Shared["Plan"]; ok || st.SharedAuthors["Plan"] != "" {
		t.Fatalf("removed card is still shared: %v", st.Shared)
	}
	if len(st.SharedOrder) != 1 || st.SharedOrder[0] != "Goal" {
		t.Fatalf("order = %v, want only Goal", st.SharedOrder)
	}

	// A notebook key that never was a card is left alone.
	nb.Append("notes", "a note", "orchestrator")
	if err := r.SyncCard(ctx, "t1", "notes"); err != nil {
		t.Fatal(err)
	}
	st, _ = eng.State(ctx, "t1")
	if _, ok := st.Shared["notes"]; ok {
		t.Fatal("syncing a note created a card")
	}
}
