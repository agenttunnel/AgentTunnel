package transport

import (
	"context"
	"errors"
)

// RemoteItem is one connectivity row in the desktop's Remote section. State is
// one of off, connecting, pairing, connected, or error; QR is set only while a
// linked-device pairing is waiting to be scanned. Unavailable marks a surface
// this build cannot connect at all, so the UI must not offer a toggle.
type RemoteItem struct {
	ID     string `json:"id"` // "phone" | "whatsapp"
	Label  string `json:"label"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	QR     string `json:"qr,omitempty"`
	// Control is the persisted inbound-control setting. Only WhatsApp has one;
	// it is independent of the item's connection state.
	Control bool `json:"control,omitempty"`
	// ControlSupported says this surface can actually receive the messages that
	// drive control. An adapter with no inbound path reports false, so the UI
	// does not offer a toggle that would be silently inert.
	ControlSupported bool `json:"controlSupported,omitempty"`
	Unavailable      bool `json:"unavailable,omitempty"`
}

// ControlState is the remote.whatsapp.control payload: the current setting for
// a get, and the new setting for a set.
type ControlState struct {
	Enabled bool `json:"enabled"`
}

// RemoteStatus is the Remote section's whole payload.
type RemoteStatus struct {
	Items []RemoteItem `json:"items"`
}

// RemoteControl is the WhatsApp bridge as the RPC surface drives it. Nil means
// the daemon has no bridge, which reports the item as off.
type RemoteControl interface {
	// Status reports the WhatsApp item. The dispatcher owns its id and label.
	Status() RemoteItem
	Connect(ctx context.Context) error
	Disconnect() error
	// Control reports and sets inbound control, which lets the user's own chat
	// messages drive the selected thread's orchestrator.
	Control() bool
	SetControl(enabled bool) error
}

// RemoteStatus composes the section from the phone relay state and the WhatsApp
// bridge. The phone row is derived, never stored.
func (d *Dispatcher) RemoteStatus() RemoteStatus {
	return RemoteStatus{Items: []RemoteItem{
		phoneRemoteItem(d.relayControl()),
		d.whatsappRemoteItem(),
	}}
}

// whatsappRemoteItem reads the bridge, filling in the row's identity so the
// bridge only reports state.
func (d *Dispatcher) whatsappRemoteItem() RemoteItem {
	if d.remote == nil {
		return RemoteItem{ID: "whatsapp", Label: "WhatsApp", State: "off", Detail: "Unavailable", Unavailable: true}
	}
	item := d.remote.Status()
	item.ID = "whatsapp"
	item.Label = "WhatsApp"
	if item.State == "" {
		item.State = "off"
	}
	return item
}

// phoneRemoteItem derives the phone row from the existing relay tunnel: phones
// reach this daemon either through the in-app tunnel's LAN address or through
// the configured relay.
func phoneRemoteItem(rc RelayControl) RemoteItem {
	item := RemoteItem{ID: "phone", Label: "Phone"}
	tunnel := rc.TunnelStatus()
	relay := rc.Status()
	switch {
	case tunnel.Listening:
		item.State = "connected"
		item.Detail = "Paired phones can reach this daemon"
		if tunnel.LANURL != "" {
			item.Detail = "Reachable at " + tunnel.LANURL
		}
	case relay.Enabled && relay.Connected:
		item.State = "connected"
		item.Detail = "Connected through the relay"
	case relay.Enabled:
		item.State = "connecting"
		item.Detail = "Relay enabled, waiting for a connection"
	default:
		item.State = "off"
		item.Detail = "No phone paired"
	}
	return item
}

// SetRemoteNotifier installs the broadcast the daemon uses to push status
// changes to every client. Call it after the server exists.
func (d *Dispatcher) SetRemoteNotifier(f func(RemoteStatus)) { d.remoteNotifier = f }

// BroadcastRemoteStatus pushes the current section to connected clients. It is
// the bridge's change hook, and RPCs call it too so a synchronous transition is
// never missed.
func (d *Dispatcher) BroadcastRemoteStatus() {
	if d.remoteNotifier == nil {
		return
	}
	d.remoteNotifier(d.RemoteStatus())
}

// registerRemoteHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerRemoteHandlers(m map[string]handler) {
	addHandler(m, "remote.status", d.rpcRemoteStatus)
	addHandler(m, "remote.whatsapp.connect", d.rpcRemoteWhatsappConnect)
	addHandler(m, "remote.whatsapp.disconnect", d.rpcRemoteWhatsappDisconnect)
	addHandler(m, "remote.whatsapp.control", d.rpcRemoteWhatsappControl)
}

func (d *Dispatcher) rpcRemoteStatus(ctx context.Context, req Request) (any, error) {
	st := d.RemoteStatus()
	if isRelayedSession(ctx) {
		// A pairing QR is a secret: the phone that reaches this daemon
		// through the relay must never be handed another surface's link.
		for i := range st.Items {
			st.Items[i].QR = ""
		}
	}
	return st, nil
}

func (d *Dispatcher) rpcRemoteWhatsappConnect(ctx context.Context, req Request) (any, error) {
	if d.remote == nil {
		return nil, errors.New("WhatsApp is unavailable")
	}
	err := d.remote.Connect(ctx)
	// The bridge may finish connecting later, but a failure is already a
	// state change every client should see.
	d.BroadcastRemoteStatus()
	if err != nil {
		return nil, err
	}
	return d.RemoteStatus(), nil
}

func (d *Dispatcher) rpcRemoteWhatsappDisconnect(ctx context.Context, req Request) (any, error) {
	if d.remote == nil {
		return nil, errors.New("WhatsApp is unavailable")
	}
	err := d.remote.Disconnect()
	d.BroadcastRemoteStatus()
	if err != nil {
		return nil, err
	}
	return d.RemoteStatus(), nil
}

func (d *Dispatcher) rpcRemoteWhatsappControl(ctx context.Context, req Request) (any, error) {
	// Inbound control lets the linked account's own chat drive the
	// orchestrator, so it is a desktop-only setting: a relayed phone cannot
	// reach remote.whatsapp.* at all.
	if d.remote == nil {
		return nil, errors.New("WhatsApp is unavailable")
	}
	var p struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.Enabled != nil {
		if err := d.remote.SetControl(*p.Enabled); err != nil {
			return nil, err
		}
		d.BroadcastRemoteStatus()
	}
	return ControlState{Enabled: d.remote.Control()}, nil
}
