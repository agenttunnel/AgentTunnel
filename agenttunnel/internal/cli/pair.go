package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

func init() {
	Register(Command{
		Name:    "pair",
		Summary: "Print a one-time code that pairs a laptop or phone with this daemon",
		Usage:   "agenttunnel pair [--relay <url>]",
		Run:     runPair,
	})
}

// pairResync re-reads the relay status while it connects; status pushes are
// hints a slow client may miss. pairConnectWait bounds that wait.
const (
	pairResync      = 2 * time.Second
	pairConnectWait = 20 * time.Second
)

type relayStatusReply struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url"`
	Connected bool   `json:"connected"`
	LANHost   string `json:"lanHost"`
}

type pairOfferReply struct {
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
}

// pairResult is what `pair` prints: the two values the other device asks for.
type pairResult struct {
	Relay   string    `json:"relay"`
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
	// local says the daemon dials the relay on loopback, which does not prove
	// any other device can reach it.
	local bool
}

func runPair(ctx context.Context, env *Env, args []string) error {
	relay, err := parsePairArgs(args)
	if err != nil {
		return err
	}
	c, _, err := env.Connect(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	wait, cancel := context.WithTimeout(ctx, pairConnectWait)
	defer cancel()
	res, err := startPairing(wait, c, c.Events(), relay)
	if err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(res)
	}
	fmt.Fprintf(env.Out, "Relay  %s\nCode   %s\n\n", res.Relay, res.Code)
	fmt.Fprintf(env.Out, "On the other device, open Remote and enter both. The code works once, until %s.\n",
		res.Expires.Local().Format("15:04"))
	if res.local {
		fmt.Fprintln(env.Err, "note: the relay runs on this machine; other devices reach it only if atrelay listens on the network, such as --listen 0.0.0.0:7777")
	}
	return nil
}

func parsePairArgs(args []string) (relay string, err error) {
	const usage = "usage: agenttunnel pair [--relay <url>]"
	for i := 0; i < len(args); i++ {
		v, ok := strings.CutPrefix(args[i], "--relay=")
		if !ok {
			if args[i] != "--relay" || i+1 >= len(args) {
				return "", usageError(usage)
			}
			i++
			v = args[i]
		}
		if v == "" {
			return "", usageError(usage)
		}
		relay = v
	}
	return relay, nil
}

// startPairing turns the relay on when an address was given, waits for the
// daemon's relay socket, and asks for a code.
func startPairing(ctx context.Context, c cliCaller, events <-chan Event, relay string) (pairResult, error) {
	var st relayStatusReply
	if relay != "" {
		if err := c.Call(ctx, "relay.enable", map[string]string{"url": relay}, nil); err != nil {
			return pairResult{}, err
		}
	}
	if err := c.Call(ctx, "relay.status", nil, &st); err != nil {
		return pairResult{}, err
	}
	if !st.Enabled {
		return pairResult{}, errors.New("no relay is set up; run `agenttunnel pair --relay wss://your-relay.example`")
	}
	resync := time.NewTicker(pairResync)
	defer resync.Stop()
	for !st.Connected {
		select {
		case <-ctx.Done():
			return pairResult{}, fmt.Errorf("the daemon has not reached the relay at %s; check the address and that atrelay is running", st.URL)
		case ev, ok := <-events:
			if !ok {
				return pairResult{}, errors.New("lost the connection to the daemon")
			}
			if ev.Method != "remote.status.changed" {
				continue
			}
		case <-resync.C:
		}
		if err := c.Call(ctx, "relay.status", nil, &st); err != nil && ctx.Err() == nil {
			return pairResult{}, err
		}
	}
	var offer pairOfferReply
	if err := c.Call(ctx, "relay.pair.start", nil, &offer); err != nil {
		return pairResult{}, err
	}
	return pairResult{Relay: dialableRelay(st.URL, st.LANHost), Code: offer.Code, Expires: offer.Expires, local: loopbackURL(st.URL)}, nil
}

// dialableRelay swaps a loopback relay address for this machine's LAN address,
// since another device cannot dial the daemon's loopback. The saved address is
// unchanged.
func dialableRelay(raw, lanHost string) string {
	u, err := url.Parse(raw)
	if err != nil || lanHost == "" || !loopbackURL(raw) {
		return raw
	}
	if port := u.Port(); port != "" {
		lanHost = net.JoinHostPort(lanHost, port)
	}
	u.Host = lanHost
	return u.String()
}

func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Hostname() == "localhost" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}
