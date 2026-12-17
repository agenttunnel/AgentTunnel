package remotelink

// The link against a real relay server and a hand-driven daemon socket. Waits
// are on typed frames and the link's own state signal, never on sleeps.

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	relaywire "github.com/agenttunnel/agenttunnel-go/pkg/relay"
)

const testWait = 10 * time.Second

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testWait)
	t.Cleanup(cancel)
	return ctx
}

// testRelay runs a relay and records every request line it was sent.
func testRelay(t *testing.T) (base string, urls func() []string) {
	t.Helper()
	srv, err := relaywire.New(relaywire.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	h := srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String())
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return "ws" + strings.TrimPrefix(ts.URL, "http"), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

// fakeDaemon is the far end of the relay, driven by the test.
type fakeDaemon struct {
	t  *testing.T
	ws *websocket.Conn
}

func startDaemon(t *testing.T, base string) *fakeDaemon {
	t.Helper()
	ws, _, err := websocket.Dial(testCtx(t), base+"/v1/daemon", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(relaywire.MaxFrameBytes)
	t.Cleanup(func() { ws.CloseNow() })
	d := &fakeDaemon{t: t, ws: ws}
	d.send(relaywire.Hello{T: "hello", Role: "daemon", Instance: strings.Repeat("a", 32), Secret: strings.Repeat("b", 64), Name: "office-pi"})
	if ack := d.next("ack"); ack["ok"] != true {
		t.Fatalf("daemon hello: %v", ack)
	}
	return d
}

func (d *fakeDaemon) send(v any) {
	d.t.Helper()
	if err := d.ws.Write(testCtx(d.t), websocket.MessageText, encode(v)); err != nil {
		d.t.Fatal(err)
	}
}

// next skips frames until a control frame of type want, or the request with
// method want.
func (d *fakeDaemon) next(want string) map[string]any {
	d.t.Helper()
	for {
		m := readMap(d.t, d.ws)
		if m["t"] == want || m["method"] == want {
			return m
		}
	}
}

func readMap(t *testing.T, ws *websocket.Conn) map[string]any {
	t.Helper()
	_, data, err := ws.Read(testCtx(t))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (d *fakeDaemon) pair(base string) Profile {
	d.t.Helper()
	const code = "ABCDE-12345"
	d.send(relaywire.PairOffer{T: "pair-offer", Code: code})
	// The relay answers a ping after the offer, so the offer is in place.
	d.send(map[string]string{"t": "ping"})
	d.next("pong")
	p, err := Pair(testCtx(d.t), base, "abcde 12345", "laptop")
	if err != nil {
		d.t.Fatalf("pair: %v", err)
	}
	if paired := d.next("paired"); paired["name"] != "laptop" {
		d.t.Fatalf("daemon was told %v", paired)
	}
	return p
}

func startLink(t *testing.T, p Profile, opts Options) *Link {
	t.Helper()
	l, err := Start(p, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	return l
}

func waitState(t *testing.T, l *Link, want State) {
	t.Helper()
	if err := l.Wait(testCtx(t), want); err != nil {
		t.Fatalf("link never became %s, it is %+v", want, l.Status())
	}
}

func dialLocal(t *testing.T, l *Link) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(testCtx(t), l.WSURL()+"?token="+l.Token(), nil)
	if err != nil {
		t.Fatalf("dial the link: %v", err)
	}
	ws.SetReadLimit(-1)
	t.Cleanup(func() { ws.CloseNow() })
	return ws
}

func sendLocal(t *testing.T, ws *websocket.Conn, frame string) {
	t.Helper()
	if err := ws.Write(testCtx(t), websocket.MessageText, []byte(frame)); err != nil {
		t.Fatal(err)
	}
}

func TestPairKeepsSecretsOutOfURLs(t *testing.T) {
	base, urls := testRelay(t)
	d := startDaemon(t, base)
	p := d.pair(base)
	if p.RelayURL != base || p.Name != "office-pi" || p.Instance != strings.Repeat("a", 32) || p.Token == "" || p.ClientID == "" {
		t.Fatalf("profile = %+v", p)
	}
	waitState(t, startLink(t, p, Options{}), Live)
	for _, u := range urls() {
		if strings.Contains(u, "?") || strings.Contains(u, p.Token) || strings.Contains(u, "12345") {
			t.Fatalf("a secret reached the URL %q", u)
		}
	}

	if _, err := Pair(testCtx(t), base, "ABCDE-12345", "laptop"); err == nil || !strings.Contains(err.Error(), "work once") {
		t.Fatalf("a used code: %v", err)
	}
	if _, err := Pair(testCtx(t), base, "nope", "laptop"); err == nil {
		t.Fatal("a malformed code must be refused before it is sent")
	}
	if _, err := Pair(testCtx(t), "ws://relay.example.com", "ABCDE-12345", "laptop"); err == nil {
		t.Fatal("plain ws:// to a public host must be refused")
	}
}

func TestProfileIsOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unpaired load: %v", err)
	}
	want := Profile{RelayURL: "wss://r", Token: "secret", ClientID: "c", Instance: "i", Name: "pi"}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(dir); err != nil || got != want {
		t.Fatalf("load = %+v, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(dir, profileFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
	for range 2 {
		if err := Remove(dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Load(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("load after remove: %v", err)
	}
}

func TestLinkFollowsTheDaemonsPresence(t *testing.T) {
	base, _ := testRelay(t)
	d := startDaemon(t, base)
	p := d.pair(base)
	d.ws.CloseNow()

	l := startLink(t, p, Options{})
	waitState(t, l, Offline)
	d = startDaemon(t, base)
	waitState(t, l, Live)
	if hello := d.next("client.hello"); hello["params"].(map[string]any)["push"] != true {
		t.Fatalf("the link must ask for pushes, sent %v", hello)
	}
	window := dialLocal(t, l)

	d.ws.CloseNow()
	waitState(t, l, Offline)
	if _, _, err := window.Read(testCtx(t)); err == nil {
		t.Fatal("a window must not look connected while the daemon is offline")
	}

	// The daemon owner unpairs the laptop.
	d = startDaemon(t, base)
	waitState(t, l, Live)
	d.send(relaywire.Revoke{T: "revoke", ClientID: p.ClientID})
	waitState(t, l, Revoked)

	// The saved token is refused from now on, which is also final.
	again := startLink(t, p, Options{})
	waitState(t, again, Revoked)
	res, err := http.Get(again.HTTPURL() + "/prefs?token=" + again.Token())
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("a revoked link answered %d", res.StatusCode)
	}
}

// A daemon that redials before the relay noticed the old socket reports online
// twice in a row. Its subscriptions are gone, so windows must start over.
func TestLinkRestartsWindowsWhenTheDaemonReplacesItsSocket(t *testing.T) {
	base, _ := testRelay(t)
	d := startDaemon(t, base)
	l := startLink(t, d.pair(base), Options{})
	waitState(t, l, Live)
	window := dialLocal(t, l)
	startDaemon(t, base)
	if _, _, err := window.Read(testCtx(t)); err == nil {
		t.Fatal("the window kept a connection whose subscriptions are gone")
	}
	waitState(t, l, Live)
}

func TestForgetRevokesAtTheRelay(t *testing.T) {
	base, _ := testRelay(t)
	d := startDaemon(t, base)
	p := d.pair(base)
	l := startLink(t, p, Options{})
	waitState(t, l, Live)
	if err := l.Forget(testCtx(t)); err != nil {
		t.Fatal(err)
	}
	if got := d.next("unpaired"); got["clientId"] != p.ClientID {
		t.Fatalf("daemon was told %v", got)
	}
}

// Two windows use the same request ids and follow different threads, over one
// relay client.
func TestLinkKeepsWindowsApart(t *testing.T) {
	base, _ := testRelay(t)
	d := startDaemon(t, base)
	l := startLink(t, d.pair(base), Options{})
	waitState(t, l, Live)
	a, b := dialLocal(t, l), dialLocal(t, l)

	// Subscribing marks the thread before the request is forwarded, so once the
	// daemon has both requests the routing is in place.
	sendLocal(t, a, `{"id":"1","method":"thread.subscribe","params":{"threadId":"th_a"}}`)
	ra := d.next("thread.subscribe")
	sendLocal(t, b, `{"id":"1","method":"thread.subscribe","params":{"threadId":"th_b"}}`)
	rb := d.next("thread.subscribe")
	if ra["id"] == rb["id"] {
		t.Fatalf("both windows reached the daemon as %v", ra["id"])
	}
	// Replies in the other order still find their window, under its own id.
	d.send(map[string]any{"c": rb["c"], "id": rb["id"], "result": "for b"})
	d.send(map[string]any{"c": ra["c"], "id": ra["id"], "error": map[string]any{"code": 1, "message": "for a"}})
	if m := readMap(t, b); m["id"] != "1" || m["result"] != "for b" {
		t.Fatalf("b got %v", m)
	}
	if m := readMap(t, a); m["id"] != "1" || m["error"].(map[string]any)["message"] != "for a" {
		t.Fatalf("a got %v", m)
	}

	event := func(thread string) map[string]any {
		return map[string]any{"c": ra["c"], "method": "thread.event", "params": map[string]any{"threadId": thread}}
	}
	d.send(event("th_a"))
	d.send(event("th_b"))
	d.send(map[string]any{"c": ra["c"], "method": "thread.changed", "params": map[string]any{"threadId": "th_a"}})
	d.send(map[string]any{"c": ra["c"], "t": "status", "resync": true})
	for ws, thread := range map[*websocket.Conn]string{a: "th_a", b: "th_b"} {
		if m := readMap(t, ws); m["method"] != "thread.event" || m["params"].(map[string]any)["threadId"] != thread {
			t.Fatalf("window on %s got %v", thread, m)
		}
		if m := readMap(t, ws); m["method"] != "thread.changed" {
			t.Fatalf("want the shared push, got %v", m)
		}
		if m := readMap(t, ws); m["method"] != "client.resync" {
			t.Fatalf("want a resync, got %v", m)
		}
	}
}

// Answered here: the relay closes a socket that sends a frame over its limit.
func TestLinkAnswersWhatItCannotForward(t *testing.T) {
	base, _ := testRelay(t)
	d := startDaemon(t, base)
	l := startLink(t, d.pair(base), Options{})
	waitState(t, l, Live)
	d.next("client.hello")
	w := dialLocal(t, l)
	sendLocal(t, w, `{"id":"1","method":"client.hello","params":{"shell":true}}`)
	if m := readMap(t, w); m["id"] != "1" || m["result"] == nil {
		t.Fatalf("hello got %v", m)
	}
	sendLocal(t, w, `{"id":"2","method":"thread.turn.start","params":{"text":"`+strings.Repeat("x", relaywire.MaxFrameBytes)+`"}}`)
	if m := readMap(t, w); m["id"] != "2" || m["error"] == nil {
		t.Fatalf("oversized request got %v", m["id"])
	}
	sendLocal(t, w, `{"id":"3","method":"thread.list"}`)
	for {
		m := readMap(t, d.ws)
		if m["method"] == "client.hello" {
			t.Fatal("a window's hello reached the remote daemon")
		}
		if m["method"] == "thread.list" {
			return
		}
	}
}

func TestLocalServerNeedsItsToken(t *testing.T) {
	base, _ := testRelay(t)
	d := startDaemon(t, base)
	l := startLink(t, d.pair(base), Options{})
	waitState(t, l, Live)
	for _, path := range []string{"/ws", "/prefs", "/attachments", "/prefs?token=wrong"} {
		res, err := http.Get(l.HTTPURL() + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s answered %d without the token", path, res.StatusCode)
		}
	}
}

// A relay that goes silent is a dead path, such as after a laptop slept.
func TestLinkRedialsASilentRelay(t *testing.T) {
	attached := make(chan struct{}, 8)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for range 2 { // hello, attach
			if _, _, err := ws.Read(r.Context()); err != nil {
				return
			}
			_ = ws.Write(r.Context(), websocket.MessageText, encode(relaywire.Ack{T: "ack", OK: true, Daemon: "offline"}))
		}
		select {
		case attached <- struct{}{}:
		default:
		}
		for {
			if _, _, err := ws.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(ts.Close)
	var sawReconnecting bool
	seen := make(chan Status, 64)
	startLink(t, Profile{RelayURL: "ws" + strings.TrimPrefix(ts.URL, "http"), Token: "t"}, Options{
		idle: 50 * time.Millisecond,
		OnStatus: func(st Status) {
			select {
			case seen <- st:
			default:
			}
		},
	})
	for range 2 {
		select {
		case <-attached:
		case <-time.After(testWait):
			t.Fatal("the link never redialed")
		}
	}
	for len(seen) > 0 {
		if st := <-seen; st.State == Reconnecting {
			sawReconnecting = true
		}
	}
	if !sawReconnecting {
		t.Fatal("the link hid the lost connection")
	}
}

// A reply the daemon sent in parts reaches its window whole; a part out of order
// abandons it.
func TestLinkJoinsPartedReplies(t *testing.T) {
	base, _ := testRelay(t)
	d := startDaemon(t, base)
	l := startLink(t, d.pair(base), Options{})
	waitState(t, l, Live)
	w := dialLocal(t, l)
	sendLocal(t, w, `{"id":"1","method":"thread.list"}`)
	req := d.next("thread.list")

	whole := encode(map[string]any{"c": req["c"], "id": req["id"], "result": strings.Repeat("y", 40)})
	part := func(id string, i, n int, data []byte) {
		d.send(map[string]any{"c": req["c"], "part": map[string]any{"id": id, "i": i, "n": n}, "data": data})
	}
	cut := len(whole) / 3
	part(req["id"].(string), 0, 3, whole[:cut])
	part(req["id"].(string), 2, 3, whole[2*cut:]) // out of order: abandons the reply
	part(req["id"].(string), 1, 3, whole[cut:2*cut])
	part(req["id"].(string), 0, 3, whole[:cut])
	part(req["id"].(string), 1, 3, whole[cut:2*cut])
	part(req["id"].(string), 2, 3, whole[2*cut:])
	if m := readMap(t, w); m["id"] != "1" || m["result"] != strings.Repeat("y", 40) {
		t.Fatalf("window got %v", m)
	}
}

// A relaunch can focus the window while the daemon is offline: /focus does not
// wait for the link to be Live, and still needs the token.
func TestFocusWorksWhileOffline(t *testing.T) {
	focused := make(chan string, 2)
	// Nothing listens on this port, so the link stays Attaching or Reconnecting.
	p := Profile{RelayURL: "ws://127.0.0.1:1", Token: strings.Repeat("t", 64), ClientID: "c", Name: "pi"}
	l := startLink(t, p, Options{OnFocus: func(thread string) { focused <- thread }})

	post := func(query, token string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, l.HTTPURL()+"/focus?"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := post("thread=th_1", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("focus without the token answered %d", code)
	}
	if code := post("thread=th_1", l.Token()); code != http.StatusNoContent {
		t.Fatalf("focus answered %d while offline", code)
	}
	if got := <-focused; got != "th_1" {
		t.Fatalf("focus named %q", got)
	}
}

// The daemon follows a thread once for the link: a second window on it is
// answered here, and the daemon hears unsubscribe only when the last one closes.
func TestLinkCountsThreadSubscriptions(t *testing.T) {
	base, _ := testRelay(t)
	d := startDaemon(t, base)
	l := startLink(t, d.pair(base), Options{})
	waitState(t, l, Live)
	a, b := dialLocal(t, l), dialLocal(t, l)

	sendLocal(t, a, `{"id":"1","method":"thread.subscribe","params":{"threadId":"th_x"}}`)
	if m := d.next("thread.subscribe"); m["params"].(map[string]any)["threadId"] != "th_x" {
		t.Fatalf("first subscribe = %v", m)
	}
	sendLocal(t, b, `{"id":"1","method":"thread.subscribe","params":{"threadId":"th_x"}}`)
	if m := readMap(t, b); m["id"] != "1" || m["result"].(map[string]any)["subscribed"] != "th_x" {
		t.Fatalf("second window's subscribe = %v", m)
	}
	// The barrier: the daemon's next frame must be this one, not a second subscribe.
	sendLocal(t, a, `{"id":"2","method":"thread.list"}`)
	if m := readMap(t, d.ws); m["method"] != "thread.list" {
		t.Fatalf("daemon saw %v, want no second subscribe", m)
	}

	_ = b.CloseNow() // one window left: the daemon keeps the thread
	sendLocal(t, a, `{"id":"3","method":"thread.list"}`)
	if m := readMap(t, d.ws); m["method"] != "thread.list" {
		t.Fatalf("daemon saw %v after one window closed", m)
	}

	_ = a.CloseNow()
	if m := d.next("thread.unsubscribe"); m["params"].(map[string]any)["threadId"] != "th_x" {
		t.Fatalf("unsubscribe = %v", m)
	}
}
