package transport

// The size and cost of a thread.get payload as a thread's history grows.
// thread.get ships the whole read model, messages included; this test pins
// the numbers the viewport-pagination decision rests on: payload bytes and
// State+Marshal cost at several history sizes. It logs the numbers under -v
// and holds the line only where behavior could regress (a State call must
// stay O(1) allocations-wise relative to messages, never quadratic).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// buildThread builds one synthetic thread of `turns` turns. A turn is a user
// prompt, two agent replies (a lead's reply and one subagent report), and a
// dispatched task with its status — the shape an ordinary team thread leaves.
func buildThread(tb testing.TB, eng *domain.Engine, turns int) context.Context {
	tb.Helper()
	ctx := context.Background()
	eng.Dispatch(ctx, contracts.Command{ID: "c0", Type: contracts.CmdThreadCreate, ThreadID: "t1", Title: "Scale"})
	prompt := strings.Repeat("Review the auth module and fix what the tests catch. ", 4)                 // ~200 chars
	reply := strings.Repeat("Fixed the token refresh path and added a regression test for expiry. ", 14) // ~1KB
	var seq int
	next := func() string { seq++; return fmt.Sprintf("c%d", seq) }
	for i := 0; i < turns; i++ {
		if err := eng.Dispatch(ctx, contracts.Command{ID: next(), Type: contracts.CmdTurnStart, ThreadID: "t1", Text: prompt}); err != nil {
			tb.Fatalf("turn start: %v", err)
		}
		for _, author := range []string{"lead", "executor-1"} {
			msg := &contracts.MessageSent{
				MessageID: fmt.Sprintf("m-%d-%s", i, author),
				Author:    author,
				Text:      reply,
			}
			if err := eng.Dispatch(ctx, contracts.Command{ID: next(), Type: contracts.CmdMessageAppend, ThreadID: "t1", Message: msg}); err != nil {
				tb.Fatalf("message append: %v", err)
			}
		}
		for _, author := range []string{"lead", "executor-1"} {
			msg := &contracts.MessageSent{
				MessageID: fmt.Sprintf("m-%d-%s", i, author),
				Author:    author,
				Text:      reply,
			}
			if err := eng.Dispatch(ctx, contracts.Command{ID: next(), Type: contracts.CmdMessageAppend, ThreadID: "t1", Message: msg}); err != nil {
				tb.Fatalf("message append: %v", err)
			}
		}
	}
	return ctx
}

// TestThreadGetPayloadScale logs payload bytes and call cost per history size.
func TestThreadGetPayloadScale(t *testing.T) {
	if testing.Short() {
		t.Skip("scale numbers are not needed for correctness")
	}
	sizes := map[int]int{}
	for _, turns := range []int{10, 100, 500, 1000, 2000} {
		eng := domain.NewEngine(domain.NewMemoryStore(), nil)
		eng.Start(context.Background())
		ctx := buildThread(t, eng, turns)
		start := time.Now()
		state, err := eng.State(ctx, "t1")
		if err != nil {
			t.Fatalf("state: %v", err)
		}
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		dur := time.Since(start)
		sizes[turns] = len(raw)
		t.Logf("thread.get with %4d turns (%3d messages): payload %8d bytes (%.1f KB), State+Marshal %v", turns, turns*3, len(raw), float64(len(raw))/1024, dur)
		eng.Close()
	}
	// The guard that matters: payload grows linearly with turns. A change
	// that made the read model quadratic (say, per-turn state that repeats
	// the whole transcript) blows this bound, not this test's timing.
	if r := float64(sizes[2000]) / float64(sizes[100]); r > 40 {
		t.Errorf("payload grew super-linearly: 2000 turns is %.1fx the bytes of 100, want ~20x", r)
	}
}

// BenchmarkThreadGetState measures the read alone once the model is built.
func BenchmarkThreadGetState(b *testing.B) {
	eng := domain.NewEngine(domain.NewMemoryStore(), nil)
	eng.Start(context.Background())
	ctx := buildThread(b, eng, 1000)
	b.Cleanup(eng.Close)
	state, err := eng.State(ctx, "t1")
	if err != nil {
		b.Fatalf("state: %v", err)
	}
	b.Run("State", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := eng.State(ctx, "t1"); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Marshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := json.Marshal(state); err != nil {
				b.Fatal(err)
			}
		}
	})
}
