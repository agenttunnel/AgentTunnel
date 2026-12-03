package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// startHold is a websocket proxy in front of a scriptedServer. Requests pass
// straight through, but each reply to thread.turn.start is held here until the
// test releases it, so a start stays in flight while the session keeps going.
// scriptedServer.gate would park the socket's read loop and stall the next RPC,
// which is exactly the RPC a thread switch needs.
type startHold struct {
	url     string // ws URL the TUI dials
	backend string // ws URL of the scriptedServer behind the proxy

	mu      sync.Mutex
	client  *websocket.Conn
	pending map[string]bool // ids of turn.start requests still awaiting a reply
	held    [][]byte        // held replies, oldest first
	heldCh  chan struct{}   // one token per held reply, for waitHeld
}

func newStartHold(t *testing.T, s *scriptedServer) *startHold {
	t.Helper()
	backend := httptest.NewServer(s)
	t.Cleanup(backend.Close)
	h := &startHold{
		backend: "ws" + strings.TrimPrefix(backend.URL, "http"),
		pending: map[string]bool{},
		heldCh:  make(chan struct{}, 16),
	}
	front := httptest.NewServer(h)
	t.Cleanup(front.Close)
	h.url = "ws" + strings.TrimPrefix(front.URL, "http")
	return h
}

func (h *startHold) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	client, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer client.CloseNow()
	ctx := r.Context()
	server, _, err := websocket.Dial(ctx, h.backend, nil)
	if err != nil {
		return
	}
	defer server.CloseNow()
	h.mu.Lock()
	h.client = client
	h.mu.Unlock()

	go func() {
		for {
			_, data, err := server.Read(ctx)
			if err != nil {
				return
			}
			if h.hold(data) {
				continue
			}
			if client.Write(ctx, websocket.MessageText, data) != nil {
				return
			}
		}
	}()
	for {
		_, data, err := client.Read(ctx)
		if err != nil {
			return
		}
		h.note(data)
		if server.Write(ctx, websocket.MessageText, data) != nil {
			return
		}
	}
}

// note remembers a turn.start request so its reply can be recognised.
func (h *startHold) note(data []byte) {
	var req struct {
		ID     string `json:"id"`
		Method string `json:"method"`
	}
	if json.Unmarshal(data, &req) != nil || req.Method != "thread.turn.start" {
		return
	}
	h.mu.Lock()
	h.pending[req.ID] = true
	h.mu.Unlock()
}

// hold keeps the reply to a pending turn.start and reports whether it did.
func (h *startHold) hold(data []byte) bool {
	var rep struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &rep) != nil || rep.ID == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.pending[rep.ID] {
		return false
	}
	delete(h.pending, rep.ID)
	h.held = append(h.held, data)
	h.heldCh <- struct{}{}
	return true
}

// waitHeld blocks until a turn.start reply has been held. The server has
// answered by then, so a test may change what the server answers next.
func (h *startHold) waitHeld(t *testing.T) {
	t.Helper()
	select {
	case <-h.heldCh:
	case <-time.After(5 * time.Second):
		t.Fatal("no turn.start reply was held")
	}
}

// releaseOldest sends the oldest held reply to the TUI.
func (h *startHold) releaseOldest(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	if len(h.held) == 0 {
		h.mu.Unlock()
		t.Fatal("no held turn.start reply to release")
	}
	data := h.held[0]
	h.held = h.held[1:]
	client := h.client
	h.mu.Unlock()
	if err := client.Write(context.Background(), websocket.MessageText, data); err != nil {
		t.Fatalf("release turn.start reply: %v", err)
	}
}

// releaseAll sends every reply still held, so a session ends with no start
// left waiting on the test.
func (h *startHold) releaseAll(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	n := len(h.held)
	h.mu.Unlock()
	for i := 0; i < n; i++ {
		h.releaseOldest(t)
	}
}

// startHeldSession is startTuiSession with the client dialing through h.
func startHeldSession(t *testing.T, s *scriptedServer, h *startHold, ref string) *tuiSessionRun {
	t.Helper()
	s.mu.Lock()
	if _, ok := s.results["thread.markSeen"]; !ok {
		s.results["thread.markSeen"] = map[string]any{"ok": true}
	}
	s.mu.Unlock()
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDial()
	c, err := Dial(dialCtx, h.url, "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	term := newFakeTuiTerm(120, 30)
	run := &tuiSessionRun{s: s, c: c, term: term, keys: make(chan tuiKey, 64), m: newTuiModel(time.Now()), done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		run.done <- tuiSession(ctx, c, run.m, ref, run.keys, term, nil)
	}()
	t.Cleanup(func() {
		cancel()
		c.Close()
	})
	// Registered after the cleanup above, so it runs first: held starts are
	// answered before the session is asked to leave.
	t.Cleanup(func() { h.releaseAll(t) })
	t.Cleanup(func() {
		run.keys <- tuiKey{Kind: keyCtrlC}
		select {
		case err := <-run.done:
			if err != nil {
				t.Errorf("tuiSession: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Ctrl-C did not leave the session")
		}
	})
	return run
}

// twoThreadServer lists two idle threads, th_1 first.
func twoThreadServer() *scriptedServer {
	s := tuiServer("th_1", "succeeded")
	now := time.Now()
	s.results["thread.list"] = []threadListRow{
		{ID: "th_1", Title: "the first job", ProjectID: "prj_1", Agents: 1, UpdatedAt: now},
		{ID: "th_2", Title: "the second job", ProjectID: "prj_1", Agents: 1, UpdatedAt: now.Add(-time.Minute)},
	}
	return s
}

// openListRow leaves the open thread for the list, moves the cursor down, and
// opens that row. It returns once a frame shows the row's title, its backlog
// and footer text want. The footer is read from the same frame, so the wait
// never depends on a later repaint.
func openListRow(t *testing.T, run *tuiSessionRun, down int, title, want string) {
	t.Helper()
	run.keys <- tuiKey{Kind: keyEsc}
	for i := 0; i < down; i++ {
		run.keys <- tuiKey{Kind: keyDown}
	}
	run.keys <- tuiKey{Kind: keyEnter}
	run.term.waitNextDraw(t, func(f string) bool {
		return strings.Contains(f, title) && strings.Contains(f, "backlog line") && strings.Contains(f, want)
	})
}

// setThreadTurn sets the turn count the daemon reports for any thread opened
// from now on.
func setThreadTurn(s *scriptedServer, turn int) {
	s.mu.Lock()
	s.results["thread.get"] = map[string]any{"turn": turn}
	s.mu.Unlock()
}

// A start in flight on one thread must not turn a submit on another idle
// thread into a steer: that steer is rejected and the prompt is lost.
func TestTUIStartOnOneThreadDoesNotSteerAnother(t *testing.T) {
	s := twoThreadServer()
	h := newStartHold(t, s)
	run := startHeldSession(t, s, h, "th_1")
	run.term.waitNextDraw(t, containsLine("backlog line"))

	typeLine(run.keys, "first job")
	s.waitCall(t, "thread.turn.start")
	h.waitHeld(t) // thread A's start is in flight

	openListRow(t, run, 1, "the second job", "backlog line")
	typeLine(run.keys, "second job")
	waitMoreCalls(t, s, "thread.turn.start", 1)

	var start runTurnStartParams
	if err := json.Unmarshal(s.waitCall(t, "thread.turn.start").params, &start); err != nil {
		t.Fatalf("thread.turn.start params: %v", err)
	}
	if start.ThreadID != "th_2" || start.Text != "second job" || !start.Detach {
		t.Fatalf("second submit = %+v, want a detached start on th_2", start)
	}
	if n := tuiCallCount(s, "thread.steer"); n != 0 {
		t.Fatalf("submit on an idle thread steered %d times, want 0", n)
	}
	frame := run.term.waitNextDraw(t, containsLine("backlog line"))
	if strings.Contains(frame, "queued") {
		t.Fatalf("a queued row was left on the idle thread:\n%s", frame)
	}
}

// A submit on the thread whose start is still in flight keeps steering.
func TestTUIStartInFlightOnThisThreadStillSteers(t *testing.T) {
	s := twoThreadServer()
	h := newStartHold(t, s)
	run := startHeldSession(t, s, h, "th_1")
	run.term.waitNextDraw(t, containsLine("backlog line"))

	typeLine(run.keys, "first job")
	s.waitCall(t, "thread.turn.start")
	h.waitHeld(t)

	typeLine(run.keys, "one more note")
	var steer struct {
		ThreadID string `json:"threadId"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.steer").params, &steer); err != nil {
		t.Fatalf("thread.steer params: %v", err)
	}
	if steer.ThreadID != "th_1" || steer.Text != "one more note" {
		t.Fatalf("steer = %+v, want the note on th_1", steer)
	}
	if n := tuiCallCount(s, "thread.turn.start"); n != 1 {
		t.Fatalf("a submit during a start sent %d turn.start calls, want 1", n)
	}
}

// A refused start on the open thread gives back exactly the one turn it bumped.
func TestTUIFailedStartRollsBackOneTurnOnItsThread(t *testing.T) {
	s := twoThreadServer()
	setThreadTurn(s, 2)
	tuiFailMethod(s, "thread.turn.start")
	h := newStartHold(t, s)
	run := startHeldSession(t, s, h, "th_1")
	run.term.waitNextDraw(t, containsLine("turn 2"))

	typeLine(run.keys, "first job")
	s.waitCall(t, "thread.turn.start")
	h.waitHeld(t)
	run.term.waitNextDraw(t, containsLine("turn 3"))

	h.releaseOldest(t)
	frame := run.term.waitNextDraw(t, containsLine("thread.turn.start: "))
	if !strings.Contains(frame, "turn 2") || strings.Contains(frame, "turn 1") || strings.Contains(frame, "turn 3") {
		t.Fatalf("refused start on the open thread left the wrong count:\n%s", frame)
	}
}

// A refused start after the user has moved to another thread leaves that
// thread's count alone.
func TestTUIFailedStartAfterSwitchLeavesOtherThreadTurnAlone(t *testing.T) {
	s := twoThreadServer()
	setThreadTurn(s, 2)
	tuiFailMethod(s, "thread.turn.start")
	h := newStartHold(t, s)
	run := startHeldSession(t, s, h, "th_1")
	run.term.waitNextDraw(t, containsLine("turn 2"))

	typeLine(run.keys, "first job")
	s.waitCall(t, "thread.turn.start")
	h.waitHeld(t)

	// B sits at the same count as the bump on A, so only the thread-id guard
	// stops the rollback from decrementing B to "turn 2".
	setThreadTurn(s, 3)
	openListRow(t, run, 1, "the second job", "turn 3")

	h.releaseOldest(t)
	frame := run.term.waitNextDraw(t, containsLine("thread.turn.start: "))
	if !strings.Contains(frame, "turn 3") || strings.Contains(frame, "turn 2") || strings.Contains(frame, "turn 4") {
		t.Fatalf("a start refused on another thread changed this thread's count:\n%s", frame)
	}
}

// Reopening the thread reseeds its count from the daemon while the start is in
// flight. The refused start must not take a second turn back off that count.
func TestTUIFailedStartAfterReopenDoesNotDoubleCount(t *testing.T) {
	s := twoThreadServer()
	setThreadTurn(s, 2)
	tuiFailMethod(s, "thread.turn.start")
	h := newStartHold(t, s)
	run := startHeldSession(t, s, h, "th_1")
	run.term.waitNextDraw(t, containsLine("turn 2"))

	typeLine(run.keys, "first job")
	s.waitCall(t, "thread.turn.start")
	h.waitHeld(t)
	run.term.waitNextDraw(t, containsLine("turn 3"))

	openListRow(t, run, 0, "the first job", "turn 2")

	h.releaseOldest(t)
	frame := run.term.waitNextDraw(t, containsLine("thread.turn.start: "))
	if !strings.Contains(frame, "turn 2") || strings.Contains(frame, "turn 1") {
		t.Fatalf("a refused start after a reopen double-counted the turn:\n%s", frame)
	}
}

// Two starts on two threads are outstanding at once. Each clears on its own
// reply: a refusal on A leaves B still starting, so a submit on B steers.
func TestTUIConcurrentStartsClearIndependently(t *testing.T) {
	s := twoThreadServer()
	tuiFailMethod(s, "thread.turn.start")
	h := newStartHold(t, s)
	run := startHeldSession(t, s, h, "th_1")
	run.term.waitNextDraw(t, containsLine("backlog line"))

	// Thread A's start is refused; the next start is accepted.
	typeLine(run.keys, "first job")
	s.waitCall(t, "thread.turn.start")
	h.waitHeld(t)
	s.mu.Lock()
	s.results["thread.turn.start"] = map[string]any{"ok": true}
	s.mu.Unlock()

	openListRow(t, run, 1, "the second job", "backlog line")
	typeLine(run.keys, "second job")
	waitMoreCalls(t, s, "thread.turn.start", 1)
	h.waitHeld(t)

	h.releaseOldest(t) // A's refusal arrives; B's start is still outstanding
	run.term.waitNextDraw(t, containsLine("thread.turn.start: "))

	typeLine(run.keys, "while b starts")
	var steer struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.steer").params, &steer); err != nil {
		t.Fatalf("thread.steer params: %v", err)
	}
	if steer.ThreadID != "th_2" {
		t.Fatalf("submit during B's start steered %q, want th_2", steer.ThreadID)
	}
}
