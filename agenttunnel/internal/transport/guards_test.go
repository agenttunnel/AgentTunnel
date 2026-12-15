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
