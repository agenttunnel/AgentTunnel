package orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// eventsOf returns the thread's events of one type, in order.
func eventsOf(t *testing.T, eng *domain.Engine, ctx context.Context, typ contracts.EventType) []contracts.Event {
	t.Helper()
	all, err := eng.Events(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	var out []contracts.Event
	for _, ev := range all {
		if ev.Type() == typ {
			out = append(out, ev)
		}
	}
	return out
}

// lastStatus is the last status change recorded for an agent.
func lastStatus(t *testing.T, eng *domain.Engine, ctx context.Context, id contracts.AgentID) contracts.AgentStatusChanged {
	t.Helper()
	var last contracts.AgentStatusChanged
	for _, ev := range eventsOf(t, eng, ctx, contracts.EvtAgentStatusChanged) {
		if p, ok := ev.Payload.(contracts.AgentStatusChanged); ok && p.AgentID == id {
			last = p
		}
	}
	return last
}

func seedTwoAnchors(t *testing.T, o *Orchestrator, ctx context.Context) []contracts.AgentID {
	t.Helper()
	ids := []contracts.AgentID{leadAgentID(0), leadAgentID(1)}
	seed := []contracts.DispatchTask{
		{AgentID: ids[0], Name: leadName(0), Role: contracts.RoleOrchestrator, Task: "go"},
		{AgentID: ids[1], Name: leadName(1), Role: contracts.RoleOrchestrator, Task: "go"},
	}
	if err := o.seedAnchors(ctx, "t1", seed); err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestSeedAnchorsMarksEveryAnchorRunning(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	o := New(r)
	for _, id := range seedTwoAnchors(t, o, ctx) {
		if s := lastStatus(t, eng, ctx, id); s.Status != contracts.AgentRunning {
			t.Fatalf("anchor %s status = %+v, want running", id, s)
		}
	}
}

func TestFailAnchorsOnCancelledTurnRecordsTurnStopped(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	o := New(r)
	ids := seedTwoAnchors(t, o, ctx)

	turnCtx, cancel := context.WithCancel(ctx)
	cancel()
	o.failAnchors(turnCtx, "t1", turnCtx.Err(), ids...)

	for _, id := range ids {
		s := lastStatus(t, eng, ctx, id)
		if s.Status != contracts.AgentCancelled || s.Reason != "turn stopped" {
			t.Fatalf("anchor %s status = %+v, want cancelled with \"turn stopped\"", id, s)
		}
	}
}

func TestFailAnchorsRecordsTheError(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	o := New(r)
	ids := seedTwoAnchors(t, o, ctx)

	o.failAnchors(ctx, "t1", errors.New("harness broke"), ids...)

	for _, id := range ids {
		s := lastStatus(t, eng, ctx, id)
		if s.Status != contracts.AgentFailed || s.Reason != "harness broke" {
			t.Fatalf("anchor %s status = %+v, want failed with the error", id, s)
		}
	}
}

func TestFailAnchorsIgnoresASuccessfulTurn(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	o := New(r)
	ids := seedTwoAnchors(t, o, ctx)

	o.failAnchors(ctx, "t1", nil, ids...)

	for _, id := range ids {
		if s := lastStatus(t, eng, ctx, id); s.Status != contracts.AgentRunning {
			t.Fatalf("anchor %s status = %+v, want still running", id, s)
		}
	}
}

func TestDrainSteeringWithNothingQueuedEmitsNothing(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)

	steering, images, err := New(r).drainSteering(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(steering) != 0 || len(images) != 0 {
		t.Fatalf("drained %q / %d images from an empty box", steering, len(images))
	}
	for _, typ := range []contracts.EventType{contracts.EvtSteeringInjected, contracts.EvtSteeringConsumed} {
		if evs := eventsOf(t, eng, ctx, typ); len(evs) != 0 {
			t.Fatalf("%s emitted for an empty drain: %+v", typ, evs)
		}
	}
}

func TestDrainSteeringRecordsWhatItTook(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "s1", Type: contracts.CmdMessageAppend, ThreadID: "t1",
		Message: &contracts.MessageSent{MessageID: "steer-1", Author: "steering", Text: "focus on the parser"},
	}); err != nil {
		t.Fatal(err)
	}
	r.steering.Post("t1", "steer-1", "focus on the parser")
	r.steering.Post("t1", "", "and keep it small")

	steering, _, err := New(r).drainSteering(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(steering) != 2 || steering[0] != "focus on the parser" || steering[1] != "and keep it small" {
		t.Fatalf("steering = %q", steering)
	}
	injected := eventsOf(t, eng, ctx, contracts.EvtSteeringInjected)
	if len(injected) != 1 || injected[0].Payload.(contracts.SteeringInjected).Count != 2 {
		t.Fatalf("injected events = %+v, want one with count 2", injected)
	}
	consumed := eventsOf(t, eng, ctx, contracts.EvtSteeringConsumed)
	if len(consumed) != 1 {
		t.Fatalf("consumed events = %+v, want one", consumed)
	}
	if ids := consumed[0].Payload.(contracts.SteeringConsumed).MessageIDs; len(ids) != 1 || ids[0] != "steer-1" {
		t.Fatalf("consumed ids = %q, want only the one with an id", ids)
	}
	if r.HasSteering("t1") {
		t.Fatal("steering still queued after the drain")
	}
}

func TestFinishTurnSkipsABlankFinalMessage(t *testing.T) {
	r, eng, ctx := newHarness(t, `true`)
	o := New(r)

	if err := o.finishTurn(ctx, "t1", "solo", "do it", "  \n", time.Now()); err != nil {
		t.Fatal(err)
	}
	if evs := eventsOf(t, eng, ctx, contracts.EvtMessageSent); len(evs) != 0 {
		t.Fatalf("blank final text appended a message: %+v", evs)
	}

	if err := o.finishTurn(ctx, "t1", "solo", "do it", "done", time.Now()); err != nil {
		t.Fatal(err)
	}
	evs := eventsOf(t, eng, ctx, contracts.EvtMessageSent)
	if len(evs) != 1 {
		t.Fatalf("message events = %+v, want one", evs)
	}
	if m := evs[0].Payload.(contracts.MessageSent); m.Author != "solo" || m.Text != "done" {
		t.Fatalf("final message = %+v", m)
	}
}

// turnModes sets t1 up for each turn mode and names the anchor's final-message
// author, so a scaffold guarantee can be pinned once per mode.
var turnModes = []struct {
	name, author string
	setup        func(t *testing.T, eng *domain.Engine, ctx context.Context)
}{
	{"team", "orchestrator", func(*testing.T, *domain.Engine, context.Context) {}},
	{"solo", "solo", func(t *testing.T, eng *domain.Engine, ctx context.Context) {
		setSoloRuntime(t, eng, ctx, opencode("m"))
	}},
	{"plan", planAuthor, func(t *testing.T, eng *domain.Engine, ctx context.Context) {
		setPlanRuntimes(t, eng, ctx, opencode("m"))
	}},
	{"design", designAuthor, func(t *testing.T, eng *domain.Engine, ctx context.Context) {
		setDesignRuntime(t, eng, ctx, opencode("m"))
	}},
}

// A terminal anchor is the scheduler's "turn finished" signal, so in every mode
// the final message must land before the anchor turns succeeded.
func TestEveryModeAppendsTheFinalMessageBeforeTheAnchorSucceeds(t *testing.T) {
	for _, mode := range turnModes {
		t.Run(mode.name, func(t *testing.T) {
			r, eng, ctx := newHarness(t, `printf '{"type":"text","text":"# the result"}\n'`)
			mode.setup(t, eng, ctx)
			beginTurn(t, eng, ctx, "turn", "do it")
			if err := New(r).RunTurn(ctx, "t1", "do it"); err != nil {
				t.Fatalf("run turn: %v", err)
			}
			all, err := eng.Events(ctx, "t1")
			if err != nil {
				t.Fatal(err)
			}
			message, succeeded := -1, -1
			for i, ev := range all {
				switch p := ev.Payload.(type) {
				case contracts.MessageSent:
					if p.Author == mode.author && message < 0 {
						message = i
					}
				case contracts.AgentStatusChanged:
					if p.AgentID == "agent-orchestrator" && p.Status == contracts.AgentSucceeded {
						succeeded = i
					}
				}
			}
			if message < 0 || succeeded < 0 {
				t.Fatalf("final message at %d, anchor succeeded at %d; want both", message, succeeded)
			}
			if message > succeeded {
				t.Fatalf("final message at event %d, after the anchor succeeded at %d", message, succeeded)
			}
		})
	}
}

// A turn stopped while its agent is starting leaves the anchor cancelled with
// "turn stopped", in every mode.
func TestEveryModeRecordsTurnStoppedOnCancel(t *testing.T) {
	for _, mode := range turnModes {
		t.Run(mode.name, func(t *testing.T) {
			turnCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// Stop the turn at the anchor's own spawn, not the title's, which
			// can run before the anchor is seeded.
			var eng *domain.Engine
			r, eng, ctx := newHarnessInvoking(t, func(providers.SessionSpec) (providers.CommandSpec, error) {
				if st, err := eng.State(context.Background(), "t1"); err == nil && st.Agents["agent-orchestrator"].Status == contracts.AgentRunning {
					cancel()
				}
				return providers.CommandSpec{Binary: "sh", Args: []string{"-c", `printf '{"type":"text","text":"late"}\n'`}, PromptVia: "stdin"}, nil
			})
			mode.setup(t, eng, ctx)
			beginTurn(t, eng, ctx, "turn", "do it")
			if err := New(r).RunTurn(turnCtx, "t1", "do it"); err == nil {
				t.Fatal("cancelled turn returned nil")
			}
			s := lastStatus(t, eng, ctx, "agent-orchestrator")
			if s.Status != contracts.AgentCancelled || s.Reason != "turn stopped" {
				t.Fatalf("anchor status = %+v, want cancelled with \"turn stopped\"", s)
			}
		})
	}
}
