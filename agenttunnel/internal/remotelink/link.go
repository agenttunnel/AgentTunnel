package remotelink

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/agenttunnel/agenttunnel-go/internal/transport"
	relaywire "github.com/agenttunnel/agenttunnel-go/pkg/relay"
)

// State is where a link is. An unpaired computer has no link at all.
type State string

const (
	// Attaching: authenticating with the relay.
	Attaching State = "attaching"
	// Live: the daemon is reachable and local clients are served.
	Live State = "live"
	// Offline: the relay is up but the daemon is not connected to it.
	Offline State = "offline"
	// Reconnecting: the relay socket was lost and is being redialed.
	Reconnecting State = "reconnecting"
	// Revoked: the relay no longer accepts this computer's token. Final; the
	// way out is to pair again.
	Revoked State = "revoked"
)

// Status is the state with a sentence about why, when there is one.
type Status struct {
	State  State  `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// Reconnect timing matches the daemon's side of the relay: full jitter from 1 s
// to 60 s, reset once a connection has lasted 30 s.
const (
	maxBackoff   = 60 * time.Second
	healthyAfter = 30 * time.Second
	writeTimeout = 30 * time.Second
	// idleTimeout drops a socket that went quiet. The relay pings every 30 s, so
	// three missed pings mean a dead path: a laptop that slept keeps a socket
	// that looks open and never reads again.
	idleTimeout = 3 * relaywire.PingInterval
)

var (
	errRevoked  = errors.New("this computer was unpaired")
	errReplaced = errors.New("another AgentTunnel window on this computer took over the connection")
	errNotLive  = errors.New("the remote daemon is not reachable")
)

// Options configure a link.
type Options struct {
	// OnStatus hears every state change, in order. It must not block for long or
	// call back into the link.
	OnStatus func(Status)
	// OnFocus hears a relaunch asking for this app's window, with the thread to
	// show or "". It runs whatever the link's state: the window is local.
	OnFocus func(thread string)
	Logf    func(format string, args ...any)

	idle time.Duration // tests shorten idleTimeout
}

// Link keeps one relay connection and the loopback server in front of it.
type Link struct {
	profile Profile
	opts    Options
	token   string // guards the loopback server; unrelated to the relay token
	addr    string
	srv     *http.Server
	cancel  context.CancelFunc
	done    chan struct{}
	kick    chan struct{}

	// transfer is held for one image at a time: the daemon's relay queue holds
	// about three chunks and is shared with everything else it sends.
	transfer chan struct{}

	mu      sync.Mutex
	status  Status
	moved   chan struct{}   // closed and replaced on every status change
	ws      *websocket.Conn // the relay socket while attached
	locals  map[int]*local
	nextID  int
	pending map[string]chan rpcReply // the link's own calls, by wire id
	refs    map[string]int           // local windows following each thread; the daemon sees one
	parts   map[string]*partial      // replies arriving in parts, by reply id

	writeMu sync.Mutex
}

// Start serves the paired daemon on a loopback port and keeps the relay
// connection up until Close. It returns at once, in state Attaching.
func Start(p Profile, opts Options) (*Link, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	var secret [16]byte
	_, _ = crand.Read(secret[:]) // never fails
	if opts.idle == 0 {
		opts.idle = idleTimeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &Link{
		profile:  p,
		opts:     opts,
		token:    hex.EncodeToString(secret[:]),
		addr:     ln.Addr().String(),
		cancel:   cancel,
		done:     make(chan struct{}),
		kick:     make(chan struct{}, 1),
		transfer: make(chan struct{}, 1),
		status:   Status{State: Attaching},
		moved:    make(chan struct{}),
		locals:   map[int]*local{},
		pending:  map[string]chan rpcReply{},
	}
	l.srv = &http.Server{Handler: l.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = l.srv.Serve(ln) }()
	go func() {
		defer close(l.done)
		l.run(ctx)
	}()
	return l, nil
}

// WSURL, HTTPURL and Token are the connection a local client uses.
func (l *Link) WSURL() string   { return "ws://" + l.addr + "/ws" }
func (l *Link) HTTPURL() string { return "http://" + l.addr }
func (l *Link) Token() string   { return l.token }

// Status is the current state.
func (l *Link) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status
}

// Close drops the relay connection and the loopback server.
func (l *Link) Close() {
	l.cancel()
	<-l.done
	l.opts.OnStatus = nil // the owner asked; only run called it, and run ended
	l.set(nil, Status{State: Reconnecting, Detail: "closed"})
	_ = l.srv.Close()
}

// Forget asks the relay to revoke this computer's token and waits for it to
// confirm. It fails when the relay is unreachable; the daemon's owner can still
// unpair the device there.
func (l *Link) Forget(ctx context.Context) error {
	l.mu.Lock()
	ws := l.ws
	l.mu.Unlock()
	if ws == nil {
		return errors.New("the relay is not reachable")
	}
	if err := l.write(ws, encode(relaywire.Revoke{T: "revoke"})); err != nil {
		return err
	}
	return l.Wait(ctx, Revoked)
}

// Wait blocks until the link is in state want, or ctx ends.
func (l *Link) Wait(ctx context.Context, want State) error {
	for {
		l.mu.Lock()
		now, moved := l.status.State, l.moved
		l.mu.Unlock()
		if now == want {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-moved:
		}
	}
}

// waitLive is Wait(Live) for a local client. Asking means someone is at the
// window, so it also cuts a reconnect backoff short. A revoked link never
// comes back, so it fails at once.
func (l *Link) waitLive(ctx context.Context) error {
	for {
		l.mu.Lock()
		st, moved := l.status.State, l.moved
		l.mu.Unlock()
		switch st {
		case Live:
			return nil
		case Revoked:
			return errRevoked
		}
		// Kick only while not Live: a kick sent to a live link would sit in the
		// channel and cut the next disconnect's backoff short.
		select {
		case l.kick <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return errNotLive
		case <-moved:
		}
	}
}

// run redials until the link is closed or revoked.
func (l *Link) run(ctx context.Context) {
	attempt := 0
	for {
		started := time.Now()
		err := l.connectOnce(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, errRevoked):
			l.set(nil, Status{State: Revoked, Detail: "This computer was unpaired. Pair it again to reconnect."})
			return
		}
		if time.Since(started) >= healthyAfter {
			attempt = 0
		}
		l.logf("remote link: %v", err)
		l.set(nil, Status{State: Reconnecting, Detail: err.Error()})

		delay, kick := backoff(attempt), l.kick
		if errors.Is(err, errReplaced) {
			// Two windows sharing a token would otherwise take the connection
			// from each other without end.
			delay, kick = maxBackoff, nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-kick:
			timer.Stop()
		case <-timer.C:
		}
		attempt++
	}
}

func backoff(attempt int) time.Duration {
	return rand.N(min(time.Second<<min(attempt, 6), maxBackoff)) + time.Millisecond
}

// connectOnce dials, attaches, and serves the socket until it ends.
func (l *Link) connectOnce(ctx context.Context) error {
	ws, err := dial(ctx, l.profile.RelayURL)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	l.set(nil, Status{State: Attaching})

	if err := l.write(ws, encode(relaywire.Hello{T: "hello", V: relaywire.Version, Role: "client", Token: l.profile.Token})); err != nil {
		return err
	}
	ack, _, err := readAck(ctx, ws)
	if err != nil {
		return err
	}
	if ack.Error == relaywire.ErrBadToken {
		return errRevoked
	}
	if !ack.OK {
		return fmt.Errorf("the relay refused this computer: %s", ack.Error)
	}
	if err := l.write(ws, encode(relaywire.Attach{T: "attach", Instance: l.profile.Instance})); err != nil {
		return err
	}
	ack, presence, err := readAck(ctx, ws)
	if err != nil {
		return err
	}
	if !ack.OK {
		return fmt.Errorf("the relay refused to attach: %s", ack.Error)
	}
	if presence == "" {
		presence = ack.Daemon
	}
	if err := l.setPresence(ws, presence); err != nil {
		return err
	}

	for {
		rctx, cancel := context.WithTimeout(ctx, l.opts.idle)
		_, data, err := ws.Read(rctx)
		quiet := rctx.Err() != nil && ctx.Err() == nil
		cancel()
		if quiet {
			return errors.New("the relay stopped answering")
		}
		if err != nil {
			return fmt.Errorf("lost the relay: %w", err)
		}
		if err := l.handleFrame(ws, data); err != nil {
			return err
		}
	}
}

// wireFrame is any frame from the relay: a control frame has T, a reply has ID,
// a push has Method.
type wireFrame struct {
	T      string          `json:"t"`
	Reason string          `json:"reason"`
	Daemon string          `json:"daemon"`
	Resync bool            `json:"resync"`
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
	Part   *partPos        `json:"part"`
	Data   []byte          `json:"data"`
}

// partPos names one part of a reply the daemon sent in pieces.
type partPos struct {
	ID string `json:"id"`
	I  int    `json:"i"`
	N  int    `json:"n"`
}

// maxParts bounds a reply's parts. It matches the daemon's cap, so a broken
// daemon cannot make the link buffer more than that.
const maxParts = 32

// partial is a reply being joined: the next part index it expects and the bytes so far.
type partial struct {
	n, next int
	buf     []byte
}

// join adds one part to its reply. It returns the whole reply once the last part
// arrives, and nil otherwise. A part out of order abandons that reply.
func (l *Link) join(p *partPos, data []byte) []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.parts == nil {
		l.parts = map[string]*partial{}
	}
	if p.I == 0 {
		delete(l.parts, p.ID)
		if p.N < 1 || p.N > maxParts {
			return nil
		}
		l.parts[p.ID] = &partial{n: p.N}
	}
	pr := l.parts[p.ID]
	if pr == nil || p.I != pr.next || p.N != pr.n {
		delete(l.parts, p.ID)
		return nil
	}
	pr.buf = append(pr.buf, data...)
	pr.next++
	if pr.next < pr.n {
		return nil
	}
	delete(l.parts, p.ID)
	return pr.buf
}

// rpcReply is one reply in wire form, with the id the caller used.
type rpcReply struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

// handleFrame acts on one relay frame. An error ends the connection.
func (l *Link) handleFrame(ws *websocket.Conn, data []byte) error {
	var f wireFrame
	if json.Unmarshal(data, &f) != nil {
		return nil
	}
	switch f.T {
	case "":
		if f.Part != nil {
			whole := l.join(f.Part, f.Data)
			if whole == nil {
				return nil
			}
			var full wireFrame
			if json.Unmarshal(whole, &full) == nil {
				l.route(full, whole)
			}
			return nil
		}
		l.route(f, data)
	case "ping":
		return l.write(ws, []byte(`{"t":"pong"}`))
	case "status":
		if f.Resync {
			// The daemon dropped pushes for this client. Every window re-reads.
			l.broadcast([]byte(`{"method":"client.resync"}`), "")
		}
		if f.Daemon != "" {
			return l.setPresence(ws, f.Daemon)
		}
	case "bye":
		switch f.Reason {
		case "revoked":
			return errRevoked
		case "replaced":
			return errReplaced
		}
		return fmt.Errorf("the relay closed the connection: %s", f.Reason)
	}
	return nil
}

// route hands a daemon frame to whoever it is for. A reply's id names the local
// client and the id it used ("3:17"); the link's own calls use "link:n".
func (l *Link) route(f wireFrame, data []byte) {
	if f.Method != "" {
		threadID := ""
		if f.Method == "thread.event" {
			var ev struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(f.Params, &ev)
			threadID = ev.ThreadID
		}
		l.broadcast(data, threadID)
		return
	}
	owner, id, ok := strings.Cut(f.ID, ":")
	if !ok {
		return
	}
	reply := rpcReply{ID: id, Result: f.Result, Error: f.Error}
	l.mu.Lock()
	defer l.mu.Unlock()
	if owner == ownCalls {
		if ch := l.pending[id]; ch != nil {
			delete(l.pending, id)
			ch <- reply // buffered, and sent once
		}
		return
	}
	n, _ := strconv.Atoi(owner)
	if c := l.locals[n]; c != nil {
		c.push(encode(reply))
	}
}

// broadcast sends a push to every local client, or for a thread's event only to
// those following that thread: the daemon sees them all as one client.
func (l *Link) broadcast(data []byte, threadID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.locals {
		if threadID == "" || c.threads[threadID] {
			c.push(data)
		}
	}
}

// setPresence follows the daemon's connection to the relay. Going live asks for
// the pushes a local client gets; the daemon reads frames in order, so this
// lands before any local client's first call.
func (l *Link) setPresence(ws *websocket.Conn, daemon string) error {
	if daemon != "online" {
		l.set(ws, Status{State: Offline, Detail: "The daemon is not connected to the relay."})
		return nil
	}
	if l.Status().State == Live {
		// The daemon replaced its relay socket, so its side of every
		// subscription is gone. Local clients reconnect and subscribe again.
		l.set(ws, Status{State: Offline})
	}
	hello := transport.Request{ID: ownCalls + ":hello", Method: "client.hello", Params: json.RawMessage(`{"push":true}`)}
	if err := l.write(ws, encode(hello)); err != nil {
		return err
	}
	l.set(ws, Status{State: Live})
	return nil
}

// set moves the link to st, with the relay socket it holds there (nil when it
// has none). Leaving Live closes every local client and fails
// the link's own calls: their replies are gone, and a client that reconnects
// re-reads what it shows.
func (l *Link) set(ws *websocket.Conn, st Status) {
	l.mu.Lock()
	l.ws = ws
	changed := l.status != st
	l.status = st
	if st.State != Live {
		l.parts = nil
		l.refs = nil
		for id, c := range l.locals {
			delete(l.locals, id)
			c.close()
			c.threads = nil // the daemon's side is gone; nothing to release
		}
		for id, ch := range l.pending {
			delete(l.pending, id)
			close(ch)
		}
	}
	if changed {
		close(l.moved)
		l.moved = make(chan struct{})
	}
	l.mu.Unlock()
	if changed && l.opts.OnStatus != nil {
		l.opts.OnStatus(st)
	}
}

// write sends one frame to the relay. A failed write closes the socket, which
// ends the read loop and starts a reconnect.
func (l *Link) write(ws *websocket.Conn, data []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	if err := ws.Write(ctx, websocket.MessageText, data); err != nil {
		_ = ws.CloseNow()
		return fmt.Errorf("lost the relay: %w", err)
	}
	return nil
}

func (l *Link) logf(format string, args ...any) {
	if l.opts.Logf != nil {
		l.opts.Logf(format, args...)
	}
}
