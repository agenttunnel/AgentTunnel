package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/checkpoint"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// reviewNote waits for Autopilot's word on a review of the thread's turn.
func (f *wtFixture) reviewNote(id contracts.ThreadID) (st *domain.ThreadState, note string) {
	f.t.Helper()
	st = waitThreadState(f.t, f.eng, id, func(st *domain.ThreadState) bool {
		for _, m := range st.Messages {
			if m.Author == contracts.AuthorAutopilot && strings.Contains(m.Text, "review") {
				note = m.Text
				return true
			}
		}
		return false
	})
	return st, note
}

// A finished implementation turn opens the thread's review stage when Autopilot
// decides on a review, and only then.
func TestAutopilotReviewsAFinishedTurn(t *testing.T) {
	for name, tc := range map[string]struct {
		mode      contracts.AutopilotMode
		answer    string
		subthread bool
		reviews   int
		note      string
	}{
		"review":    {contracts.AutopilotOn, contracts.ReviewStart, false, 1, "Autopilot started a review"},
		"skip":      {contracts.AutopilotOn, contracts.ReviewSkip, false, 0, "no need to review"},
		"shadow":    {contracts.AutopilotShadow, contracts.ReviewStart, false, 0, "would start a review"},
		"subthread": {contracts.AutopilotOn, contracts.ReviewStart, true, 0, "recommends a review"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Questions map[string]json.RawMessage `json:"questions"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				picks := map[string]string{"flow": "solo", "subthreads": "keep", "workflow": "none", "review": tc.answer}
				out := map[string]any{}
				for q := range req.Questions {
					out[q] = map[string]any{"choice": picks[q], "confidence": 0.9}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"answers": out})
			}))
			t.Cleanup(srv.Close)

			f, _ := newReviewFixture(t)
			f.withTurnsRunning("echo 'package cache' > cache.go; echo done")
			f.disp.checkpoints = checkpoint.New(t.TempDir())
			f.disp.settings.SetAutopilot(contracts.AutopilotConfig{Mode: tc.mode, Endpoint: srv.URL,
				Models: []contracts.AutopilotModel{{Harness: contracts.HarnessOpenCode}}})

			build := f.createThread("Cache", true)
			if tc.subthread {
				parent := build
				build = f.disp.newThreadID()
				if err := f.eng.Dispatch(f.ctx, contracts.Command{
					ID: f.disp.nextID(), Type: contracts.CmdThreadCreate, ThreadID: build, Title: "Part",
					ProjectID: f.state(parent).ProjectID, ParentThreadID: parent,
				}); err != nil {
					t.Fatal(err)
				}
			}
			f.mustCall("thread.setSolo", map[string]any{"threadId": build, "harness": "opencode"})
			turn := contracts.Command{ID: f.disp.nextID(), Type: contracts.CmdTurnStart, ThreadID: build, Text: "add the cache"}
			if _, err := f.disp.startDetachedTurn(f.ctx, build, "add the cache", turn); err != nil {
				t.Fatal(err)
			}

			st, note := f.reviewNote(build)
			if !strings.Contains(note, tc.note) {
				t.Fatalf("note = %q, want %q", note, tc.note)
			}
			reviews := f.threadsFrom(build)
			if len(reviews) != tc.reviews {
				t.Fatalf("review threads = %v, want %d", reviews, tc.reviews)
			}
			if tc.reviews == 0 {
				return
			}
			review := f.received(reviews[0], reviewOpener)
			if review.Mode() != contracts.ModeReview || review.Worktree == nil || review.Worktree.Path != st.Worktree.Path {
				t.Fatalf("review = mode %q worktree %+v, want a review of %s", review.Mode(), review.Worktree, st.Worktree.Path)
			}
		})
	}
}
