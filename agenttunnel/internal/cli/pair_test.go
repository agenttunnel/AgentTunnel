package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// pairDaemon answers the relay RPCs. The relay connects after one status read,
// announced by the push the real daemon sends.
type pairDaemon struct {
	enabled   bool
	connected bool
	url       string
	calls     []string
	events    chan Event
}

func (d *pairDaemon) Call(_ context.Context, method string, params, out any) error {
	d.calls = append(d.calls, method)
	var reply string
	switch method {
	case "relay.enable":
		d.enabled, d.url = true, params.(map[string]string)["url"]
		return nil
	case "relay.status":
		st, _ := json.Marshal(relayStatusReply{Enabled: d.enabled, URL: d.url, Connected: d.connected, LANHost: "192.168.1.5"})
		reply = string(st)
		if d.enabled && !d.connected {
			d.connected = true
			d.events <- Event{Method: "remote.status.changed"}
		}
	case "relay.pair.start":
		reply = `{"code":"ABCDE-FGHJK","expires":"2026-01-02T15:04:05Z"}`
	}
	return json.Unmarshal([]byte(reply), out)
}

func TestPairEnablesTheRelayAndWaitsForIt(t *testing.T) {
	d := &pairDaemon{events: make(chan Event, 1)}
	res, err := startPairing(t.Context(), d, d.events, "wss://relay.example")
	if err != nil {
		t.Fatal(err)
	}
	if res.Relay != "wss://relay.example" || res.Code != "ABCDE-FGHJK" || res.Expires.IsZero() {
		t.Fatalf("result = %+v", res)
	}
	if got := strings.Join(d.calls, " "); got != "relay.enable relay.status relay.status relay.pair.start" {
		t.Fatalf("calls = %s", got)
	}
}

func TestPairWithoutARelayNamesTheFix(t *testing.T) {
	d := &pairDaemon{events: make(chan Event, 1)}
	if _, err := startPairing(t.Context(), d, d.events, ""); err == nil || !strings.Contains(err.Error(), "pair --relay") {
		t.Fatalf("err = %v", err)
	}
}

func TestPairGivesUpOnAnUnreachableRelay(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dead := callerFunc(func(method string, out any) error {
		return json.Unmarshal([]byte(`{"enabled":true,"url":"wss://relay.example"}`), out)
	})
	if _, err := startPairing(ctx, dead, nil, ""); err == nil || !strings.Contains(err.Error(), "wss://relay.example") {
		t.Fatalf("err = %v", err)
	}
}

type callerFunc func(method string, out any) error

func (f callerFunc) Call(_ context.Context, method string, _, out any) error { return f(method, out) }

func TestDialableRelay(t *testing.T) {
	for _, tc := range [][3]string{
		{"ws://127.0.0.1:7777", "192.168.1.5", "ws://192.168.1.5:7777"},
		{"ws://localhost:7777", "192.168.1.5", "ws://192.168.1.5:7777"},
		{"ws://127.0.0.1:7777", "", "ws://127.0.0.1:7777"},
		{"wss://relay.example/at", "192.168.1.5", "wss://relay.example/at"},
	} {
		if got := dialableRelay(tc[0], tc[1]); got != tc[2] {
			t.Errorf("dialableRelay(%q, %q) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestParsePairArgs(t *testing.T) {
	for _, args := range [][]string{{"--relay", "wss://r"}, {"--relay=wss://r"}} {
		if got, err := parsePairArgs(args); err != nil || got != "wss://r" {
			t.Errorf("%v = %q, %v", args, got, err)
		}
	}
	for _, args := range [][]string{{"--relay"}, {"--relay="}, {"wss://r"}} {
		if _, err := parsePairArgs(args); err == nil {
			t.Errorf("%v should be a usage error", args)
		}
	}
}
