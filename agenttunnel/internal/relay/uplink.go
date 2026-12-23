package relay

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/agenttunnel/agenttunnel-go/internal/transport"
	relaywire "github.com/agenttunnel/agenttunnel-go/pkg/relay"
)

// Outbound bounds, from the protocol note: a per-socket queue of 256 frames or
// 4 MiB. Overflow drops the oldest push and leaves a resync hint for that
// client. RPC replies are never dropped: they wait for the writer, whose write
// timeout closes a socket that stopped moving.
const (
	queueFrames = 256
	queueBytes  = relaywire.MaxFrameBytes
)

// codeReplyTooLarge is the JSON-RPC error for a reply no relay frame can hold,
// and for one a client that did not ask for pushes cannot join from parts.
const codeReplyTooLarge = -32004

// A reply over the frame limit goes to a push client as parts of partBytes raw
// bytes each (base64 adds a third, so a part fits a frame). maxPartedReply caps
// the whole reply.
const (
	partBytes      = 2 << 20
	maxPartedReply = 32 * partBytes
)

// partFrame is one part of an oversized reply. The link joins the parts by id
// and reads the whole frame again, so Data is a slice of its JSON.
type partFrame struct {
	C    string  `json:"c"`
	Part partPos `json:"part"`
	Data []byte  `json:"data"`
}

// partPos names a part: the reply's id, its index, and how many parts make it.
type partPos struct {
	ID string `json:"id"`
	I  int    `json:"i"`
	N  int    `json:"n"`
}

// queued is one outbound frame. Pushes are the only ones overflow may drop; cid
// names the client a dropped push belonged to.
type queued struct {
	data  []byte
	event bool
	cid   string
}

// outbox is a bounded FIFO shared by every session on one daemon socket. Resync
// hints live beside the queue, one per client, so a hint never takes a slot
// that a frame needs.
type outbox struct {
	mu     sync.Mutex
	q      []queued
	bytes  int
	hints  []string
	hinted map[string]bool
	closed bool
	wake   chan struct{}
	room   *sync.Cond // on mu: a frame left the queue, or the outbox closed
}

func newOutbox() *outbox {
	o := &outbox{hinted: map[string]bool{}, wake: make(chan struct{}, 1)}
	o.room = sync.NewCond(&o.mu)
	return o
}

// push queues a frame for client cid. When the queue is full it drops the
// oldest push frames to make room, and each affected client gets one resync
// hint. It reports false when the frame cannot fit: the outbox is closed, or
// it is full of frames that may not be dropped.
func (o *outbox) push(data []byte, event bool, cid string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.pushLocked(data, event, cid)
}

// pushReply queues a frame that may not be dropped, waiting for the writer to
// make room. A desktop client opens with a burst of large reads, and their
// replies can exceed the queue together while the socket is healthy. It reports
// false only when the outbox closed; data must fit an empty queue.
func (o *outbox) pushReply(data []byte, cid string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	for !o.pushLocked(data, false, cid) {
		if o.closed {
			return false
		}
		o.room.Wait()
	}
	return true
}

// skip records that client cid missed a push, so it gets a resync hint.
func (o *outbox) skip(cid string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.hintLocked(cid)
	o.signal()
}

func (o *outbox) hintLocked(cid string) {
	if !o.hinted[cid] {
		o.hinted[cid] = true
		o.hints = append(o.hints, cid)
	}
}

// pushControl queues a control frame outside the bound. Control frames are
// small and paced by a timer, so the bound would only refuse them.
func (o *outbox) pushControl(data []byte) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return false
	}
	o.q = append(o.q, queued{data: data})
	o.bytes += len(data)
	o.signal()
	return true
}

func (o *outbox) pushLocked(data []byte, event bool, cid string) bool {
	if o.closed {
		return false
	}
	for len(o.q) >= queueFrames || o.bytes+len(data) > queueBytes {
		idx := o.oldestEvent()
		if idx < 0 {
			return false
		}
		dropped := o.q[idx]
		o.q = append(o.q[:idx], o.q[idx+1:]...)
		o.bytes -= len(dropped.data)
		o.hintLocked(dropped.cid)
	}
	o.q = append(o.q, queued{data: data, event: event, cid: cid})
	o.bytes += len(data)
	o.signal()
	return true
}

func (o *outbox) oldestEvent() int {
	for i, item := range o.q {
		if item.event {
			return i
		}
	}
	return -1
}

func (o *outbox) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// pop returns the next frame, blocking until one is queued or the outbox closes.
// Resync hints go first: they are small and tell a client to re-read.
func (o *outbox) pop(done <-chan struct{}) ([]byte, bool) {
	for {
		o.mu.Lock()
		if len(o.hints) > 0 {
			cid := o.hints[0]
			o.hints = o.hints[1:]
			delete(o.hinted, cid)
			o.mu.Unlock()
			return frame(resyncHint{T: "status", C: cid, Resync: true}), true
		}
		if len(o.q) > 0 {
			item := o.q[0]
			o.q = o.q[1:]
			o.bytes -= len(item.data)
			o.room.Broadcast()
			o.mu.Unlock()
			return item.data, true
		}
		closed := o.closed
		o.mu.Unlock()
		if closed {
			return nil, false
		}
		select {
		case <-o.wake:
		case <-done:
			return nil, false
		}
	}
}

func (o *outbox) close() {
	o.mu.Lock()
	o.closed = true
	o.room.Broadcast()
	o.mu.Unlock()
	o.signal()
}

// clientFrame tags a session's frame with the client it belongs to. Response
// fields are inlined, so the relay sees JSON-RPC with a `c` sibling.
type clientFrame struct {
	C string `json:"c"`
	transport.Response
}

// resyncHint tells a client its event stream lost frames, so it should re-read.
type resyncHint struct {
	T      string `json:"t"`
	C      string `json:"c"`
	Resync bool   `json:"resync"`
}

// uplink is one live daemon socket: its outbox, the per-client sessions that
// run on it, and the socket itself.
type uplink struct {
	ws   *websocket.Conn
	out  *outbox
	srv  *transport.Server
	done chan struct{}
	once sync.Once

	mu       sync.Mutex
	sessions map[string]*transport.Session
}

func newUplink(ws *websocket.Conn, srv *transport.Server) *uplink {
	return &uplink{
		ws:       ws,
		out:      newOutbox(),
		srv:      srv,
		done:     make(chan struct{}),
		sessions: map[string]*transport.Session{},
	}
}

// writeLoop drains the outbox onto the socket until the uplink closes.
func (u *uplink) writeLoop() {
	for {
		data, ok := u.out.pop(u.done)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout(len(data)))
		err := u.ws.Write(ctx, websocket.MessageText, data)
		cancel()
		if err != nil {
			u.close()
			return
		}
	}
}

// writeTimeout is how long one frame may take to leave. It allows 10 s plus one
// second per 256 KiB, so a slow uplink can finish a frame near the relay's
// limit instead of the socket closing on every large reply.
func writeTimeout(n int) time.Duration {
	return 10*time.Second + time.Duration(n/(256<<10))*time.Second
}

// send queues a control frame: a keepalive or its answer. These sit outside the
// queue bound, so a full queue of replies cannot make them close the socket.
// Only a closed uplink refuses one.
func (u *uplink) send(data []byte) {
	if !u.out.pushControl(data) {
		u.close()
	}
}

// session returns the virtual client for cid, creating it on first use.
func (u *uplink) session(cid string) *transport.Session {
	u.mu.Lock()
	defer u.mu.Unlock()
	if s := u.sessions[cid]; s != nil {
		return s
	}
	s := u.srv.NewSession(func(r transport.Response) { u.reply(cid, r) })
	u.sessions[cid] = s
	return s
}

// dropSession closes one client's subscriptions. The next frame from that
// client opens a fresh session.
func (u *uplink) dropSession(cid string) {
	u.mu.Lock()
	s := u.sessions[cid]
	delete(u.sessions, cid)
	u.mu.Unlock()
	if s != nil {
		s.Close()
	}
}

// reply tags a session's outbound frame with its client id and queues it. A push
// (any frame with a method) is a hint and may be dropped; a reply never is. A
// frame over the relay's limit would make the relay close this socket for every
// client, so an oversized push is skipped, and an oversized reply is sent in
// parts to a push client or becomes an error for anyone else.
func (u *uplink) reply(cid string, r transport.Response) {
	data := frame(clientFrame{C: cid, Response: r})
	if r.Method != "" {
		if len(data) > relaywire.MaxFrameBytes || !u.out.push(data, true, cid) {
			u.out.skip(cid)
		}
		return
	}
	if len(data) > relaywire.MaxFrameBytes {
		if len(data) <= maxPartedReply && u.wantsParts(cid) {
			u.sendParts(cid, r.ID, data)
			return
		}
		data = frame(clientFrame{C: cid, Response: transport.Response{ID: r.ID, Error: &transport.RPCError{
			Code:    codeReplyTooLarge,
			Message: fmt.Sprintf("the reply is %d MiB, over the relay's %d MiB limit", len(data)>>20, relaywire.MaxFrameBytes>>20),
		}}})
	}
	u.out.pushReply(data, cid)
}

// wantsParts reports whether client cid is a push client, which can join parts.
func (u *uplink) wantsParts(cid string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.sessions[cid]
	return s != nil && s.WantsPush()
}

// sendParts queues an oversized reply as ordered parts. They wait for room like
// any reply, and the link joins them before it routes the reply.
func (u *uplink) sendParts(cid, id string, data []byte) {
	n := (len(data) + partBytes - 1) / partBytes
	for i := range n {
		lo := i * partBytes
		hi := min(lo+partBytes, len(data))
		u.out.pushReply(frame(partFrame{C: cid, Part: partPos{ID: id, I: i, N: n}, Data: data[lo:hi]}), cid)
	}
}

// close tears the uplink down once: the socket shuts, the writer stops, and
// every session it hosted is closed.
func (u *uplink) close() {
	u.once.Do(func() {
		close(u.done)
		u.out.close()
		_ = u.ws.CloseNow()
		u.mu.Lock()
		sessions := u.sessions
		u.sessions = map[string]*transport.Session{}
		u.mu.Unlock()
		for _, s := range sessions {
			s.Close()
		}
	})
}
