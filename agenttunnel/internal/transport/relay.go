package transport

import (
	"context"
	"errors"
)

// registerRelayHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerRelayHandlers(m map[string]handler) {
	addHandler(m, "relay.status", d.rpcRelayStatus)
	addHandler(m, "relay.enable", d.rpcRelayEnable)
	addHandler(m, "relay.disable", d.rpcRelayDisable)
	addHandler(m, "relay.pair.start", d.rpcRelayPairStart)
	addHandler(m, "relay.devices.list", d.rpcRelayDevicesList)
	addHandler(m, "relay.tunnel.start", d.rpcRelayTunnelStart)
	addHandler(m, "relay.tunnel.stop", d.rpcRelayTunnelStop)
	addHandler(m, "relay.tunnel.status", d.rpcRelayTunnelStatus)
	addHandler(m, "relay.unpair", d.rpcRelayUnpair)
}

func (d *Dispatcher) rpcRelayStatus(ctx context.Context, req Request) (any, error) {
	return d.relayControl().Status(), nil
}

func (d *Dispatcher) rpcRelayEnable(ctx context.Context, req Request) (any, error) {
	var p struct {
		URL string `json:"url"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	rc := d.relayControl()
	if err := rc.Enable(p.URL); err != nil {
		return nil, err
	}
	// The phone row is derived from the relay, so its state changed too.
	d.BroadcastRemoteStatus()
	return rc.Status(), nil
}

func (d *Dispatcher) rpcRelayDisable(ctx context.Context, req Request) (any, error) {
	rc := d.relayControl()
	if err := rc.Disable(); err != nil {
		return nil, err
	}
	d.BroadcastRemoteStatus()
	return rc.Status(), nil
}

func (d *Dispatcher) rpcRelayPairStart(ctx context.Context, req Request) (any, error) {
	return d.relayControl().PairStart(ctx)
}

func (d *Dispatcher) rpcRelayDevicesList(ctx context.Context, req Request) (any, error) {
	return map[string]any{"devices": d.relayControl().Devices()}, nil
}

func (d *Dispatcher) rpcRelayTunnelStart(ctx context.Context, req Request) (any, error) {
	st, err := d.relayControl().StartTunnel(ctx)
	if err != nil {
		return nil, err
	}
	d.BroadcastRemoteStatus()
	return st, nil
}

func (d *Dispatcher) rpcRelayTunnelStop(ctx context.Context, req Request) (any, error) {
	rc := d.relayControl()
	if err := rc.StopTunnel(); err != nil {
		return nil, err
	}
	d.BroadcastRemoteStatus()
	return rc.TunnelStatus(), nil
}

func (d *Dispatcher) rpcRelayTunnelStatus(ctx context.Context, req Request) (any, error) {
	return d.relayControl().TunnelStatus(), nil
}

func (d *Dispatcher) rpcRelayUnpair(ctx context.Context, req Request) (any, error) {
	var p struct {
		ClientID string `json:"clientId"`
		All      bool   `json:"all"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.ClientID == "" && !p.All {
		return nil, errors.New("clientId or all is required")
	}
	rc := d.relayControl()
	if err := rc.Unpair(ctx, p.ClientID, p.All); err != nil {
		return nil, err
	}
	return map[string]any{"devices": rc.Devices()}, nil
}

// relayControl returns the relay client, or one that refuses every call when
// the daemon was built without a relay.
func (d *Dispatcher) relayControl() RelayControl {
	if d.relay == nil {
		return noRelay{}
	}
	return d.relay
}

// noRelay answers the relay RPCs for a daemon with no relay client wired in.
type noRelay struct{}

var errNoRelay = errors.New("relay is not available")

func (noRelay) Status() RelayStatus                          { return RelayStatus{} }
func (noRelay) Enable(string) error                          { return errNoRelay }
func (noRelay) Disable() error                               { return errNoRelay }
func (noRelay) PairStart(context.Context) (PairOffer, error) { return PairOffer{}, errNoRelay }
func (noRelay) Devices() []RelayDevice                       { return []RelayDevice{} }
func (noRelay) Unpair(context.Context, string, bool) error   { return errNoRelay }
func (noRelay) StartTunnel(context.Context) (TunnelStatus, error) {
	return TunnelStatus{}, errNoRelay
}
func (noRelay) StopTunnel() error          { return errNoRelay }
func (noRelay) TunnelStatus() TunnelStatus { return TunnelStatus{} }
