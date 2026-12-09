package transport

import (
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// thread.setRalph turns the loop on only for a solo thread, and the flag rides
// the thread's state to the client.
func TestSetRalphNeedsSoloAndReachesState(t *testing.T) {
	f := newWorktreeFixture(t)
	out := f.mustCall("thread.open", map[string]any{"dir": f.repo})
	id := out.(map[string]any)["threadId"].(contracts.ThreadID)

	if _, err := f.call("thread.setRalph", map[string]any{"threadId": id, "enabled": true}); err == nil {
		t.Fatal("ralph should need solo mode first")
	}
	f.mustCall("thread.setSolo", map[string]any{"threadId": id, "harness": "claude"})
	f.mustCall("thread.setRalph", map[string]any{"threadId": id, "enabled": true})
	if !f.state(id).Ralph {
		t.Fatal("thread.setRalph did not turn the ralph loop on")
	}
	f.mustCall("thread.setRalph", map[string]any{"threadId": id, "enabled": false})
	if f.state(id).Ralph {
		t.Fatal("thread.setRalph did not turn the ralph loop off")
	}
}
