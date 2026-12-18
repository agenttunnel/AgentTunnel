package transport

import (
	"context"
	"errors"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

func TestThreadNotFoundError(t *testing.T) {
	err := error(threadNotFoundError{"t-gone"})
	if got, want := err.Error(), `thread "t-gone" does not exist`; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if !errors.Is(err, domain.ErrThreadNotFound) {
		t.Fatal("errors.Is(err, domain.ErrThreadNotFound) = false")
	}
}

func TestRequireThread(t *testing.T) {
	_, disp := newCommandFixture(t)
	ctx := context.Background()

	st, err := disp.requireThread(ctx, "t1")
	if err != nil || st == nil || st.ID != "t1" {
		t.Fatalf("requireThread(t1) = %v, %v; want its state", st, err)
	}
	if _, err := disp.requireThread(ctx, "missing"); !errors.Is(err, domain.ErrThreadNotFound) ||
		err.Error() != `thread "missing" does not exist` {
		t.Fatalf("requireThread(missing) err = %v, want thread not found", err)
	}
}

func TestTurnSlotsHoldUntilRelease(t *testing.T) {
	var slots turnSlots
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !slots.Claim("t1", ctx, cancel) {
		t.Fatal("first Claim refused")
	}
	if slots.Claim("t1", context.Background(), func() {}) {
		t.Fatal("second Claim succeeded while the slot was held")
	}
	if got, ok := slots.Context("t1"); !ok || got != ctx {
		t.Fatalf("Context = %v, %v; want the claimed turn's context", got, ok)
	}

	if !slots.Cancel("t1") {
		t.Fatal("Cancel found no running turn")
	}
	if ctx.Err() == nil {
		t.Fatal("Cancel did not end the turn's context")
	}
	if !slots.Running("t1") {
		t.Fatal("Cancel freed the slot")
	}
	if slots.Claim("t1", context.Background(), func() {}) {
		t.Fatal("Claim succeeded on a cancelled turn that has not released")
	}

	slots.Release("t1")
	if slots.Running("t1") || slots.Cancel("t1") {
		t.Fatal("slot still held after Release")
	}
	if _, ok := slots.Context("t1"); ok {
		t.Fatal("Context found a released turn")
	}
	if !slots.Claim("t1", context.Background(), func() {}) {
		t.Fatal("Claim refused after Release")
	}
}
