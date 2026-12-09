package transport

import (
	"context"
	"encoding/json"
	"testing"
)

// listenerFor registers a sink-backed client, so a broadcast lands in the
// returned channel synchronously before the call that caused it returns.
func listenerFor(srv *Server) chan Response {
	frames := make(chan Response, 8)
	srv.connMu.Lock()
	defer srv.connMu.Unlock()
	if srv.conns == nil {
		srv.conns = map[*conn]struct{}{}
	}
	srv.conns[&conn{sink: func(r Response) { frames <- r }}] = struct{}{}
	return frames
}

func TestSettingsSetPushesToEveryClient(t *testing.T) {
	disp, srv, _ := newOpenFixture(t)
	disp.SetSettingsNotifier(func(v SettingsView) { srv.NotifyAll("settings.changed", v) })
	frames := listenerFor(srv)
	ctx := context.Background()

	// Reads are not changes, so they push nothing.
	if _, err := disp.Handle(ctx, Request{ID: "1", Method: "settings.get"}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-frames:
		t.Fatalf("settings.get pushed %q", r.Method)
	default:
	}

	if _, err := disp.Handle(ctx, Request{ID: "2", Method: "settings.set", Params: json.RawMessage(`{"autoMode":true}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-frames:
		if r.Method != "settings.changed" {
			t.Fatalf("pushed %q, want settings.changed", r.Method)
		}
		data, _ := json.Marshal(r.Params)
		var got SettingsView
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if !got.AutoMode {
			t.Fatalf("settings.changed carried autoMode=%v, want true", got.AutoMode)
		}
	default:
		t.Fatal("settings.set pushed no settings.changed frame")
	}
}
