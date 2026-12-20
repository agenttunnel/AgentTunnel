package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/attachments"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/prefs"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

// relayedClient is a session with the stores a remote desktop uses.
type relayedClient struct {
	t      *testing.T
	srv    *Server
	sess   *Session
	frames chan Response
}

func newRelayedClient(t *testing.T) *relayedClient {
	t.Helper()
	eng := domain.NewEngine(domain.NewMemoryStore(), nil)
	eng.Start(context.Background())
	t.Cleanup(eng.Close)
	store := attachments.New(t.TempDir())
	disp := NewDispatcher(DispatcherDeps{Engine: eng, Attachments: store})
	srv := NewServer(disp, eng, nil, "", toolbox.New(), store)
	srv.SetPrefs(prefs.Open(filepath.Join(t.TempDir(), "prefs.json")))
	c := &relayedClient{t: t, srv: srv, frames: make(chan Response, 32)}
	c.sess = srv.NewSession(func(r Response) { c.frames <- r })
	t.Cleanup(c.sess.Close)
	return c
}

func (c *relayedClient) next() Response {
	c.t.Helper()
	select {
	case r := <-c.frames:
		return r
	case <-time.After(5 * time.Second):
		c.t.Fatal("no frame from the session")
		return Response{}
	}
}

// call sends one request and returns its reply, skipping pushes.
func (c *relayedClient) call(method string, params any) Response {
	c.t.Helper()
	raw, _ := json.Marshal(params)
	data, _ := json.Marshal(Request{ID: "q", Method: method, Params: raw})
	c.sess.Handle(data)
	for {
		if r := c.next(); r.ID == "q" {
			return r
		}
	}
}

func (c *relayedClient) thread() contracts.ThreadID {
	c.t.Helper()
	r := c.call("thread.create", map[string]any{"title": "pi"})
	var out struct {
		ThreadID contracts.ThreadID `json:"threadId"`
	}
	if err := json.Unmarshal([]byte(mustMarshal(c.t, r.Result)), &out); err != nil || out.ThreadID == "" {
		c.t.Fatalf("thread.create = %+v", r)
	}
	return out.ThreadID
}

// testPNG is size bytes that sniff as a PNG.
func testPNG(size int) []byte {
	data := make([]byte, size)
	src := rand.NewChaCha8([32]byte{1})
	_, _ = src.Read(data)
	copy(data, "\x89PNG\r\n\x1a\n")
	return data
}

func TestAttachmentRPCsCarryAnImageInChunks(t *testing.T) {
	c := newRelayedClient(t)
	id := c.thread()
	want := testPNG(2*AttachmentChunkBytes + 77)

	var ref *contracts.ImageRef
	for off := 0; off < len(want); {
		end := min(off+AttachmentChunkBytes, len(want))
		r := c.call("attachment.put", AttachmentPut{ThreadID: id, Name: "shot.png", Size: len(want), Offset: off, Data: want[off:end]})
		res, ok := r.Result.(AttachmentPutResult)
		if !ok || res.Received != end {
			t.Fatalf("chunk at %d: %+v", off, r)
		}
		if (res.Ref != nil) != (end == len(want)) {
			t.Fatalf("only the last chunk may store the image: offset %d ref %v", off, res.Ref)
		}
		ref, off = res.Ref, end
	}
	if ref.Name != "shot.png" || ref.Mime != "image/png" || ref.Size != int64(len(want)) {
		t.Fatalf("stored ref = %+v", ref)
	}

	var got []byte
	for int64(len(got)) < ref.Size {
		r := c.call("attachment.get", AttachmentGet{ThreadID: id, ID: ref.ID, Offset: int64(len(got))})
		res, ok := r.Result.(AttachmentGetResult)
		if !ok || len(res.Data) == 0 || len(res.Data) > AttachmentChunkBytes {
			t.Fatalf("get at %d: %+v", len(got), r.Error)
		}
		got = append(got, res.Data...)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("the image read back differs from the one uploaded")
	}
}

func TestAttachmentPutRefusals(t *testing.T) {
	c := newRelayedClient(t)
	id := c.thread()
	chunk := testPNG(64)
	for _, tc := range []struct {
		name string
		put  AttachmentPut
		code int
	}{
		{"no upload started", AttachmentPut{ThreadID: id, Size: 128, Offset: 64, Data: chunk}, http.StatusConflict},
		{"more bytes than declared", AttachmentPut{ThreadID: id, Size: 10, Data: chunk}, http.StatusConflict},
		{"over the image cap", AttachmentPut{ThreadID: id, Size: contracts.MaxImageBytes + 1, Data: chunk}, http.StatusRequestEntityTooLarge},
		{"empty", AttachmentPut{ThreadID: id}, http.StatusBadRequest},
		{"oversized chunk", AttachmentPut{ThreadID: id, Size: contracts.MaxImageBytes, Data: make([]byte, AttachmentChunkBytes+1)}, http.StatusBadRequest},
		{"unknown thread", AttachmentPut{ThreadID: "th_missing", Size: 64, Data: chunk}, http.StatusNotFound},
		{"not an image", AttachmentPut{ThreadID: id, Size: 5, Data: []byte("hello")}, http.StatusBadRequest},
	} {
		if r := c.call("attachment.put", tc.put); r.Error == nil || r.Error.Code != tc.code {
			t.Errorf("%s: want code %d, got %+v", tc.name, tc.code, r.Error)
		}
	}
	if r := c.call("attachment.get", AttachmentGet{ThreadID: id, ID: "../../etc/passwd"}); r.Error == nil || r.Error.Code != http.StatusBadRequest {
		t.Errorf("a path as an id must be refused, got %+v", r)
	}
}

func TestPrefsRPCsShareTheStore(t *testing.T) {
	c := newRelayedClient(t)
	nord := "nord"
	if r := c.call("prefs.set", PrefsSet{Changes: map[string]*string{"at.theme": &nord}}); r.Error != nil {
		t.Fatalf("prefs.set: %+v", r.Error)
	}
	r := c.call("prefs.get", nil)
	if got, _ := r.Result.(map[string]string); got["at.theme"] != "nord" {
		t.Fatalf("prefs.get = %+v", r)
	}
	if r := c.call("prefs.set", PrefsSet{Changes: map[string]*string{"": &nord}}); r.Error == nil || r.Error.Code != http.StatusBadRequest {
		t.Fatalf("an empty key must be refused, got %+v", r)
	}
}

// A phone's session stays quiet; a remote desktop asks for the pushes the UI
// refreshes from, and never sees another surface's pairing QR.
func TestSessionReceivesPushesOnlyWhenItAsks(t *testing.T) {
	c := newRelayedClient(t)
	status := RemoteStatus{Items: []RemoteItem{{ID: "whatsapp", QR: "secret"}}}

	c.call("client.hello", map[string]any{"shell": true})
	c.srv.NotifyAll("remote.status.changed", status)
	if len(c.frames) != 0 {
		t.Fatalf("a session that did not ask was pushed %+v", c.next())
	}
	if c.srv.ShowLauncher() {
		t.Fatal("a relayed client must not take this machine's launcher press")
	}

	c.call("client.hello", map[string]any{"push": true})
	c.srv.NotifyAll("remote.status.changed", status)
	push := c.next()
	if got, ok := push.Params.(RemoteStatus); !ok || got.Items[0].QR != "" {
		t.Fatalf("push = %+v, want the status without its QR", push)
	}
	if status.Items[0].QR != "secret" {
		t.Fatal("hiding the QR from one client changed it for the others")
	}

	c.sess.Close()
	c.srv.NotifyAll("knowledge.changed", nil)
	if len(c.frames) != 0 {
		t.Fatal("a closed session is still pushed to")
	}
}

// A relayed laptop's app.open focuses that laptop only, not every paired client.
func TestRelayedAppOpenStaysWithItsCaller(t *testing.T) {
	a := newRelayedClient(t)
	otherFrames := make(chan Response, 8)
	other := a.srv.NewSession(func(r Response) { otherFrames <- r })
	t.Cleanup(other.Close)
	other.Handle([]byte(`{"id":"h","method":"client.hello","params":{"push":true}}`))
	<-otherFrames // the hello reply
	a.call("client.hello", map[string]any{"push": true})

	a.sess.Handle([]byte(`{"id":"q","method":"app.open","params":{}}`))
	if r := a.next(); r.Method != "app.open" {
		t.Fatalf("the caller should get app.open, got %+v", r)
	}
	if r := a.next(); r.ID != "q" || r.Error != nil {
		t.Fatalf("app.open reply = %+v", r)
	}
	select {
	case r := <-otherFrames:
		t.Fatalf("another client was sent %+v", r)
	default:
	}
}

// thread.unsubscribe removes the thread's forwarder, so the connection follows
// nothing afterwards. Replies only, so no test waits on an event that never comes.
func TestThreadUnsubscribeDropsTheSubscription(t *testing.T) {
	c := newRelayedClient(t)
	th := c.thread()
	c.call("thread.subscribe", map[string]any{"threadId": th})
	if r := c.call("thread.unsubscribe", map[string]any{"threadId": th}); r.Error != nil {
		t.Fatalf("unsubscribe: %+v", r)
	}
	c.sess.c.subMu.Lock()
	left := len(c.sess.c.subs)
	c.sess.c.subMu.Unlock()
	if left != 0 {
		t.Fatalf("%d subscriptions left after unsubscribe", left)
	}
}
