package remotelink

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/transport"
	"github.com/agenttunnel/agenttunnel-go/internal/webui"
	relaywire "github.com/agenttunnel/agenttunnel-go/pkg/relay"
)

const (
	// ownCalls is the id prefix of the link's own requests. Local clients are
	// numbered, so it cannot collide.
	ownCalls = "link"
	// holdTimeout is how long a local request waits for the link to come up
	// before it is refused. Holding a window's socket means it connects the
	// moment the daemon is back instead of at its next retry.
	holdTimeout = 20 * time.Second
	// localQueue bounds frames waiting for one window. A window that falls
	// behind is disconnected and re-reads, so it cannot stall the others.
	localQueue = 1024
	// localReadLimit is over the relay's limit on purpose: a frame too big for
	// the relay gets an error reply, not a dropped socket.
	localReadLimit = 4 * relaywire.MaxFrameBytes
	// routingRoom is space for the client tag the relay adds to each frame.
	routingRoom = 256
)

// rpcError is a refusal from the daemon or the relay.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

var errFrameTooLarge = &rpcError{
	Code:    http.StatusRequestEntityTooLarge,
	Message: fmt.Sprintf("the request is over the relay's %d MiB limit", relaywire.MaxFrameBytes>>20),
}

// local is one window's socket.
type local struct {
	id   int
	ws   *websocket.Conn
	out  chan []byte
	done chan struct{}
	// threads are those this client subscribed to. Link.mu guards it and closed.
	threads map[string]bool
	closed  bool
}

// push queues a frame, or drops a client that stopped reading. Callers hold Link.mu.
func (c *local) push(data []byte) {
	select {
	case c.out <- data:
	default:
		c.close()
	}
}

// close ends the client's socket. Callers hold Link.mu.
func (c *local) close() {
	if !c.closed {
		c.closed = true
		close(c.done)
	}
}

// handler is the loopback surface: what a window expects of a local daemon.
// /healthz answers whatever the link's state, since it describes this process.
func (l *Link) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("/ws", l.live(l.handleWS))
	mux.HandleFunc("/prefs", l.live(l.handlePrefs))
	mux.HandleFunc("/attachments", l.live(l.handleAttachments))
	mux.HandleFunc("/focus", l.authed(l.handleFocus))
	return webui.LoopbackHostGate(mux)
}

// authed checks the local token. Nothing else is asked of the request.
func (l *Link) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			// A browser cannot set headers on a WebSocket. This server is
			// loopback only, so the query form reaches no one's logs.
			token = r.URL.Query().Get("token")
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(l.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

// live checks the local token, then holds the request until the link is up.
func (l *Link) live(next http.HandlerFunc) http.HandlerFunc {
	return l.authed(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), holdTimeout)
		err := l.waitLive(ctx)
		cancel()
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		next(w, r)
	})
}

// handleFocus answers a relaunch that wants this app's window. It does not wait
// for the daemon: a window for a paired computer that is offline still opens.
func (l *Link) handleFocus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if l.opts.OnFocus != nil {
		l.opts.OnFocus(r.URL.Query().Get("thread"))
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- /ws ---

func (l *Link) handleWS(w http.ResponseWriter, r *http.Request) {
	// The webview's origin is not this server's; the token is the boundary.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(localReadLimit)

	c := &local{ws: ws, out: make(chan []byte, localQueue), done: make(chan struct{}), threads: map[string]bool{}}
	l.mu.Lock()
	if l.status.State != Live {
		l.mu.Unlock()
		return
	}
	l.nextID++
	c.id = l.nextID
	l.locals[c.id] = c
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.locals, c.id)
		c.close()
		gone := l.release(c)
		ws := l.ws
		if l.status.State != Live {
			ws = nil
		}
		l.mu.Unlock()
		// The daemon keeps a thread's events until told otherwise; this was the
		// last window on it.
		for _, thread := range gone {
			if ws != nil {
				_ = l.write(ws, encode(transport.Request{Method: "thread.unsubscribe", Params: encode(map[string]string{"threadId": thread})}))
			}
		}
	}()

	go c.writeLoop()
	for {
		_, data, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		l.fromLocal(c, data)
	}
}

// writeLoop drains the queue; leaving it closes the socket and ends the reader.
func (c *local) writeLoop() {
	defer c.ws.CloseNow()
	for {
		select {
		case <-c.done:
			return
		case data := <-c.out:
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := c.ws.Write(ctx, websocket.MessageText, data)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// fromLocal forwards one request under an id that names its client. A request
// that cannot be sent is answered here.
func (l *Link) fromLocal(c *local, data []byte) {
	var req transport.Request
	if json.Unmarshal(data, &req) != nil {
		return
	}
	id := req.ID
	answer := func(reply rpcReply) {
		l.mu.Lock()
		defer l.mu.Unlock()
		c.push(encode(reply))
	}
	if req.Method == "client.hello" {
		// Shell and launcher describe a window on this computer, which is
		// nothing the remote daemon can act on.
		answer(rpcReply{ID: id, Result: json.RawMessage(`{"ok":true}`)})
		return
	}
	req.ID = strconv.Itoa(c.id) + ":" + id
	out := encode(req)
	if len(out)+routingRoom > relaywire.MaxFrameBytes {
		answer(rpcReply{ID: id, Error: encode(errFrameTooLarge)})
		return
	}
	l.mu.Lock()
	ws := l.ws
	if l.status.State != Live {
		ws = nil
	}
	if req.Method == "thread.subscribe" {
		var p struct {
			ThreadID string `json:"threadId"`
		}
		if c.closed {
			// A window that is going away takes no new subscriptions.
			ws = nil
		} else if json.Unmarshal(req.Params, &p) == nil && p.ThreadID != "" {
			// The daemon follows a thread once per link. Only the first window
			// reaches it; the others are answered here.
			first := !c.threads[p.ThreadID]
			c.threads[p.ThreadID] = true
			if first {
				if l.refs == nil {
					l.refs = map[string]int{}
				}
				l.refs[p.ThreadID]++
			}
			if !first || l.refs[p.ThreadID] > 1 {
				c.push(encode(rpcReply{ID: id, Result: encode(map[string]string{"subscribed": p.ThreadID})}))
				ws = nil
			}
		}
	}
	l.mu.Unlock()
	if ws != nil {
		_ = l.write(ws, out) // a failure drops the link, which closes c
	}
}

// release drops one closing window's thread counts. It returns the threads no
// window follows any more. Callers hold Link.mu.
func (l *Link) release(c *local) []string {
	var gone []string
	for thread := range c.threads {
		if l.refs[thread] > 1 {
			l.refs[thread]--
			continue
		}
		delete(l.refs, thread)
		gone = append(gone, thread)
	}
	return gone
}

// --- /prefs and /attachments ---

// call makes one RPC of the link's own.
func (l *Link) call(ctx context.Context, method string, params, out any) error {
	ch := make(chan rpcReply, 1)
	l.mu.Lock()
	if l.status.State != Live {
		l.mu.Unlock()
		return errNotLive
	}
	ws := l.ws
	l.nextID++
	id := strconv.Itoa(l.nextID)
	l.pending[id] = ch
	l.mu.Unlock()
	forget := func() {
		l.mu.Lock()
		delete(l.pending, id)
		l.mu.Unlock()
	}

	data := encode(transport.Request{ID: ownCalls + ":" + id, Method: method, Params: encode(params)})
	if len(data)+routingRoom > relaywire.MaxFrameBytes {
		forget()
		return errFrameTooLarge
	}
	if err := l.write(ws, data); err != nil {
		forget()
		return err
	}
	select {
	case <-ctx.Done():
		forget()
		return ctx.Err()
	case reply, ok := <-ch:
		if !ok {
			return errNotLive
		}
		if len(reply.Error) > 0 {
			e := &rpcError{}
			if err := json.Unmarshal(reply.Error, e); err != nil {
				return err
			}
			return e
		}
		return json.Unmarshal(reply.Result, out)
	}
}

// httpError restores the status the daemon's own route would have answered. The
// resource RPCs carry it as the error code.
func httpError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	var re *rpcError
	if errors.As(err, &re) && re.Code >= 400 && re.Code < 600 {
		status = re.Code
	}
	http.Error(w, err.Error(), status)
}

func (l *Link) handlePrefs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var values map[string]string
		if err := l.call(r.Context(), "prefs.get", nil, &values); err != nil {
			httpError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(values)
	case http.MethodPost:
		var changes map[string]*string
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, localReadLimit)).Decode(&changes); err != nil {
			http.Error(w, "preferences must be a JSON object", http.StatusBadRequest)
			return
		}
		var ok struct{}
		if err := l.call(r.Context(), "prefs.set", transport.PrefsSet{Changes: changes}, &ok); err != nil {
			httpError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (l *Link) handleAttachments(w http.ResponseWriter, r *http.Request) {
	select {
	case l.transfer <- struct{}{}:
		defer func() { <-l.transfer }()
	case <-r.Context().Done():
		return
	}
	q := r.URL.Query()
	threadID := contracts.ThreadID(q.Get("threadId"))
	switch r.Method {
	case http.MethodPost:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, contracts.MaxImageBytes+1))
		if err != nil {
			http.Error(w, "image exceeds the size limit", http.StatusRequestEntityTooLarge)
			return
		}
		ref, err := l.putImage(r.Context(), threadID, q.Get("name"), body)
		if err != nil {
			httpError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ref)
	case http.MethodGet:
		ref, data, err := l.getImage(r.Context(), threadID, q.Get("id"))
		if err != nil {
			httpError(w, err)
			return
		}
		w.Header().Set("Content-Type", ref.Mime)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// putImage uploads data in chunks, each sent after the last was received. An
// empty image still sends one, so the daemon gives the refusal.
func (l *Link) putImage(ctx context.Context, threadID contracts.ThreadID, name string, data []byte) (contracts.ImageRef, error) {
	for off := 0; ; {
		end := min(off+transport.AttachmentChunkBytes, len(data))
		var res transport.AttachmentPutResult
		if err := l.call(ctx, "attachment.put", transport.AttachmentPut{
			ThreadID: threadID, Name: name, Size: len(data), Offset: off, Data: data[off:end],
		}, &res); err != nil {
			return contracts.ImageRef{}, err
		}
		if res.Ref != nil {
			return *res.Ref, nil
		}
		if end == len(data) {
			return contracts.ImageRef{}, errors.New("the daemon did not store the image")
		}
		off = end
	}
}

func (l *Link) getImage(ctx context.Context, threadID contracts.ThreadID, id string) (contracts.ImageRef, []byte, error) {
	var data []byte
	for {
		var res transport.AttachmentGetResult
		if err := l.call(ctx, "attachment.get", transport.AttachmentGet{ThreadID: threadID, ID: id, Offset: int64(len(data))}, &res); err != nil {
			return contracts.ImageRef{}, nil, err
		}
		data = append(data, res.Data...)
		if int64(len(data)) >= res.Ref.Size {
			return res.Ref, data, nil
		}
		if len(res.Data) == 0 {
			return contracts.ImageRef{}, nil, errors.New("the daemon sent an incomplete image")
		}
	}
}
