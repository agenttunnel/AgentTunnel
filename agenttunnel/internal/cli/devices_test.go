package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/transport"
)

// deviceDaemon answers the relay device RPCs and records the unpair call.
type deviceDaemon struct {
	method string
	params any
}

func (d *deviceDaemon) Call(_ context.Context, method string, params, out any) error {
	d.method, d.params = method, params
	if method == "relay.devices.list" {
		raw, _ := json.Marshal(devicesReply{Devices: []transport.RelayDevice{{ClientID: "c1", Name: "Pixel 9", PairedAt: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)}}})
		return json.Unmarshal(raw, out)
	}
	return nil
}

func TestDevicesListShowsPairedDevices(t *testing.T) {
	d := &deviceDaemon{}
	devices, err := listDevices(context.Background(), d)
	if err != nil || d.method != "relay.devices.list" {
		t.Fatalf("list = %v, %s", err, d.method)
	}
	var out bytes.Buffer
	if err := renderDevices(&out, devices); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "c1") || !strings.Contains(out.String(), "Pixel 9") {
		t.Fatalf("table = %q", out.String())
	}
}

func TestDevicesUnpairTargetsOneOrAll(t *testing.T) {
	d := &deviceDaemon{}
	if err := unpairDevice(context.Background(), d, "c1"); err != nil {
		t.Fatal(err)
	}
	if d.method != "relay.unpair" || d.params.(map[string]any)["clientId"] != "c1" {
		t.Fatalf("unpair sent %s %v", d.method, d.params)
	}
	if err := unpairDevice(context.Background(), d, "--all"); err != nil {
		t.Fatal(err)
	}
	if d.params.(map[string]any)["all"] != true {
		t.Fatalf("--all sent %v", d.params)
	}
	for _, args := range [][]string{{}, {"-x"}, {"a", "b"}} {
		if err := runDevicesUnpair(context.Background(), &Env{}, args); err == nil {
			t.Fatalf("unpair %v should be a usage error", args)
		}
	}
}
