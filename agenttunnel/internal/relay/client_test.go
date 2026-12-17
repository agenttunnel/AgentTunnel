package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/settings"
	"github.com/agenttunnel/agenttunnel-go/internal/transport"
	relaywire "github.com/agenttunnel/agenttunnel-go/pkg/relay"
)

// Overflow drops the oldest thread.event and leaves one resync hint for its
// client. RPC replies keep their place.
func TestOutboxDropsOldestEventAndKeepsReplies(t *testing.T) {
	o := newOutbox()
	if !o.push([]byte(`{"method":"thread.event","c":"a"}`), true, "a") {
		t.Fatal("first event should queue")
	}
	for i := 0; i < queueFrames-1; i++ {
		if !o.push([]byte(`{"id":"r"}`), false, "a") {
			t.Fatalf("reply %d should queue", i)
		}
	}
	// The queue is full. A new reply must make room by dropping the event.
	if !o.push([]byte(`{"id":"last"}`), false, "a") {
		t.Fatal("a reply must not be refused while an event can be dropped")
	}

	done := make(chan struct{})
	defer close(done)
	first, ok := o.pop(done)
	if !ok || !bytes.Contains(first, []byte(`"resync":true`)) || !bytes.Contains(first, []byte(`"c":"a"`)) {
		t.Fatalf("the hint for client a must come first, got %s", first)
	}
	// Closing lets pop report empty instead of waiting for more frames.
	o.close()
	replies := 0
	for {
		data, ok := o.pop(done)
		if !ok {
			break
		}
		if bytes.Contains(data, []byte("thread.event")) {
			t.Fatalf("the dropped event must not be delivered: %s", data)
		}
		replies++
	}
	if replies != queueFrames {
		t.Fatalf("every reply should survive, got %d of %d", replies, queueFrames)
	}
}

// When the queue holds only frames that may not be dropped, the push fails so
// the caller can close the socket instead of growing without bound.
func TestOutboxRefusesWhenNothingCanBeDropped(t *testing.T) {
	o := newOutbox()
	for i := 0; i < queueFrames; i++ {
		if !o.push([]byte(`{"id":"r"}`), false, "") {
			t.Fatalf("reply %d should queue", i)
		}
	}
	if o.push([]byte(`{"id":"one-too-many"}`), false, "") {
		t.Fatal("a full queue of replies must refuse, not grow")
	}
}

func TestBackoffIsJitteredWithinTheCeiling(t *testing.T) {
	for attempt := 0; attempt < 12; attempt++ {
		ceiling := time.Second << min(attempt, 6)
		if ceiling > maxBackoff {
			ceiling = maxBackoff
		}
		for i := 0; i < 50; i++ {
			d := backoff(attempt)
			if d <= 0 || d > ceiling+time.Millisecond {
				t.Fatalf("attempt %d: backoff %v outside (0, %v]", attempt, d, ceiling)
			}
		}
	}
}

// The relay is off by default: a fresh daemon dials nothing.
func TestDisabledRelayDialsNothing(t *testing.T) {
	var dials atomic.Int32
	relayHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/daemon" {
			dials.Add(1)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(relayHTTP.Close)

	store := settings.New(t.TempDir())
	c, err := New(Options{StateDir: t.TempDir(), Settings: store})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	c.Start(context.Background())
	st := c.Status()
	if st.Enabled || st.Connected || st.Instance != "" {
		t.Fatalf("a fresh daemon must report relay off and not minted, got %+v", st)
	}
	c.Close()
	if n := dials.Load(); n != 0 {
		t.Fatalf("a disabled relay must not dial, saw %d", n)
	}
}

func TestPairingNeedsALiveConnection(t *testing.T) {
	c, err := New(Options{StateDir: t.TempDir(), Settings: settings.New("")})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if _, err := c.PairStart(context.Background()); err == nil {
		t.Fatal("a pairing code cannot be minted without a relay socket")
	}
	if err := c.Unpair(context.Background(), "x", false); err == nil {
		t.Fatal("unpair needs the relay to revoke on")
	}
}

// Status reports the LAN host read on each call, and that read happens outside
// c.mu so a slow interface lookup never blocks other relay RPCs.
func TestStatusReportsLANHostOutsideTheLock(t *testing.T) {
	store := settings.New("")
	store.SetRelay(settings.Relay{Enabled: true, URL: "ws://127.0.0.1:7777"})
	c, err := New(Options{StateDir: t.TempDir(), Settings: store})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	host := "192.168.1.42"
	calls := 0
	lockFree := true
	c.lanHost = func() string {
		calls++
		if !c.mu.TryLock() {
			lockFree = false
		} else {
			c.mu.Unlock()
		}
		return host
	}

	st := c.Status()
	if st.LANHost != "192.168.1.42" {
		t.Fatalf("LANHost = %q, want 192.168.1.42", st.LANHost)
	}
	if !lockFree {
		t.Fatal("the LAN lookup ran while c.mu was held")
	}
	host = "10.0.0.7"
	if st := c.Status(); st.LANHost != "10.0.0.7" || calls != 2 {
		t.Fatalf("LANHost = %q after %d lookups, want 10.0.0.7 after 2", st.LANHost, calls)
	}
}

func TestEnableRefusesInsecureRemoteURL(t *testing.T) {
	store := settings.New("")
	c, err := New(Options{StateDir: t.TempDir(), Settings: store})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if err := c.Enable("ws://relay.example.com"); err == nil {
		t.Fatal("plain ws to a public host must be refused")
	}
	if store.Relay().Enabled {
		t.Fatal("a refused URL must not enable the relay")
	}
}

// The identity holds the daemon secret, so it is written owner-only and reads
// back unchanged.
func TestIdentityIsSavedOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json")
	id, err := newIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if len(id.Instance) != 32 || len(id.Secret) != 64 {
		t.Fatalf("instance %d chars, secret %d chars", len(id.Instance), len(id.Secret))
	}
	if err := saveIdentity(path, id); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("identity mode = %v, want 0600", info.Mode().Perm())
	}
	back, err := loadIdentity(path)
	if err != nil || back == nil {
		t.Fatalf("load: %v", err)
	}
	a, _ := json.Marshal(id)
	b, _ := json.Marshal(back)
	if !bytes.Equal(a, b) {
		t.Fatalf("round trip changed the identity:\n%s\n%s", a, b)
	}
}

// Replies larger than the queue together are the normal opening of a desktop
// client, so they wait for the writer instead of closing a healthy socket.
func TestOutboxReplyWaitsForRoom(t *testing.T) {
	o := newOutbox()
	big := make([]byte, queueBytes)
	if !o.pushReply(big, "a") {
		t.Fatal("a reply that fits an empty queue was refused")
	}
	queued := make(chan bool, 1)
	go func() { queued <- o.pushReply(big, "a") }()
	for range 2 {
		if data, ok := o.pop(nil); !ok || len(data) != len(big) {
			t.Fatalf("pop = %d bytes, %v", len(data), ok)
		}
	}
	if !<-queued {
		t.Fatal("the waiting reply was not queued once there was room")
	}

	if !o.pushReply(big, "a") {
		t.Fatal("push after drain")
	}
	go func() { queued <- o.pushReply(big, "a") }()
	o.close()
	if <-queued {
		t.Fatal("a reply waiting on a closed outbox must give up")
	}
}

// One frame over the relay's limit would cost every client the socket.
func TestOversizedFramesDoNotReachTheSocket(t *testing.T) {
	u := &uplink{out: newOutbox()}
	huge := strings.Repeat("x", relaywire.MaxFrameBytes)
	u.reply("a", transport.Response{ID: "7", Result: huge})
	data, _ := u.out.pop(nil)
	var got struct {
		C     string              `json:"c"`
		ID    string              `json:"id"`
		Error *transport.RPCError `json:"error"`
	}
	if err := json.Unmarshal(data, &got); err != nil || got.ID != "7" || got.C != "a" || got.Error == nil || got.Error.Code != codeReplyTooLarge {
		t.Fatalf("oversized reply became %.200s", data)
	}
	u.reply("a", transport.Response{Method: "thread.event", Params: huge})
	data, _ = u.out.pop(nil)
	if !strings.Contains(string(data), `"resync":true`) {
		t.Fatalf("oversized push should leave a resync hint, got %.200s", data)
	}
}

// A push client gets an oversized reply as ordered parts; any other client gets
// the error, since it cannot join them.
func TestOversizedReplyGoesInPartsToPushClients(t *testing.T) {
	u := &uplink{out: newOutbox(), srv: &transport.Server{}, sessions: map[string]*transport.Session{}}
	u.session("a").Handle([]byte(`{"id":"h","method":"client.hello","params":{"push":true}}`))
	u.session("b").Handle([]byte(`{"id":"h","method":"client.hello","params":{}}`))
	u.out.pop(nil)
	u.out.pop(nil)

	huge := strings.Repeat("x", relaywire.MaxFrameBytes)
	// The queue holds about two parts, so the writer must drain while they are queued.
	go u.reply("a", transport.Response{ID: "7", Result: huge})
	var whole []byte
	for i := 0; ; i++ {
		var p partFrame
		data, _ := u.out.pop(nil)
		if err := json.Unmarshal(data, &p); err != nil || p.C != "a" || p.Part.ID != "7" || p.Part.I != i {
			t.Fatalf("part %d: %.200s", i, data)
		}
		whole = append(whole, p.Data...)
		if i == p.Part.N-1 {
			if p.Part.N < 2 {
				t.Fatalf("a %d-byte reply should need several parts, got %d", len(whole), p.Part.N)
			}
			break
		}
	}
	var got struct {
		ID     string `json:"id"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal(whole, &got); err != nil || got.ID != "7" || got.Result != huge {
		t.Fatalf("parts did not join to the reply: %v", err)
	}

	u.reply("b", transport.Response{ID: "8", Result: huge})
	data, _ := u.out.pop(nil)
	if !strings.Contains(string(data), `"code":-32004`) {
		t.Fatalf("a non-push client should get the error, got %.200s", data)
	}
}

// A control frame gets out even when the queue is full of replies, since the
// relay's keepalive must not close the socket over a busy queue.
func TestControlFramesPassAFullQueue(t *testing.T) {
	o := newOutbox()
	for range queueFrames {
		if !o.push([]byte("r"), false, "") {
			t.Fatal("the queue should take up to its frame bound")
		}
	}
	if o.push([]byte("r"), false, "") {
		t.Fatal("a full queue of replies must refuse more replies")
	}
	if !o.pushControl([]byte(`{"t":"pong"}`)) {
		t.Fatal("a pong must not be refused by a full queue")
	}
}

// A large frame gets time to leave: 10 s plus one second per 256 KiB.
func TestWriteTimeoutScalesWithFrameSize(t *testing.T) {
	if got := writeTimeout(64); got != 10*time.Second {
		t.Fatalf("small frame timeout = %v", got)
	}
	if got := writeTimeout(relaywire.MaxFrameBytes); got != 26*time.Second {
		t.Fatalf("4 MiB frame timeout = %v", got)
	}
}
