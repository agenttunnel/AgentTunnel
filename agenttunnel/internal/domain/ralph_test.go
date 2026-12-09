package domain

import (
	"errors"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func setRalphLoop(s *ThreadState, on bool) ([]contracts.EventPayload, error) {
	return Decide(contracts.Command{Type: contracts.CmdRalphSet, ThreadID: "t1", Ralph: &on}, s)
}

// The ralph loop is a solo thread's flag: it needs solo mode to turn on, and
// clearing solo mode takes it away.
func TestRalphNeedsSoloAndFollowsIt(t *testing.T) {
	s := NewThreadState("t1")
	s.Exists = true
	if _, err := setRalphLoop(s, true); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("ralph on a non-solo thread = %v, want ErrInvalidCommand", err)
	}
	if _, err := Decide(contracts.Command{Type: contracts.CmdRalphSet, ThreadID: "t1"}, s); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("ralph without a value = %v, want ErrInvalidCommand", err)
	}

	apply := func(evs []contracts.EventPayload, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if err := Project(s, contracts.Event{Payload: ev}); err != nil {
				t.Fatal(err)
			}
		}
	}
	apply(setSoloRuntime(s, contracts.LeadRuntime{Harness: contracts.HarnessClaude}))
	apply(setRalphLoop(s, true))
	if !s.Ralph {
		t.Fatal("ralph did not turn on for a solo thread")
	}
	if !s.Clone().Ralph {
		t.Fatal("clone dropped the ralph flag")
	}

	apply(setSoloRuntime(s, contracts.LeadRuntime{}))
	if s.Ralph {
		t.Fatal("clearing solo mode left the ralph loop on")
	}
}
