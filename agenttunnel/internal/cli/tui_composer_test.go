package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// composerModel is a thread screen with a running lead and the given prompt
// history, ready for keys.
func composerModel(hist ...string) *tuiModel {
	m := newTuiModel(time.Now())
	m.view, m.screen = tuiThreadsViewID, tuiScreenThread
	m.thread = threadListRow{ID: "th_1", Title: "the tui job", Agents: 1, RunningAgents: 1}
	m.input.hist = hist
	m.input.hidx = len(hist)
	return m
}

func typeSearch(m *tuiModel, s string) {
	for _, r := range s {
		tuiSearchKey(m, tuiKey{Kind: keyRune, Rune: r})
	}
}

// The queued row is on screen while the steer is in flight and gone once the
// daemon answers it; the test holds the answer with a gate.
func TestTUIQueuedRowAppearsAndClearsOnSteerReply(t *testing.T) {
	s := tuiServer("th_1", "running")
	release := s.gate("thread.steer")
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	typeLine(run.keys, "also run the race detector")
	s.waitCall(t, "thread.steer")
	frame := run.term.waitNextDraw(t, containsLine("queued · steers after this step"))
	if !strings.Contains(frame, "┃ also run the race detector") {
		t.Fatalf("the queued row does not name its message:\n%s", frame)
	}
	close(release)
	run.term.waitNextDraw(t, func(frame string) bool {
		return !strings.Contains(frame, "queued · steers")
	})
}

// Answering one steer drops only its own row, and an answer repeated or for an
// unknown steer changes nothing.
func TestTUIQueueAnswersOnlyTheMatchingSteer(t *testing.T) {
	var q tuiQueue
	id := q.add("th_1", "first")
	other := q.add("th_1", "second")
	q.done(id)
	if len(q.items) != 1 || q.items[0].id != other {
		t.Fatalf("answering one steer dropped the wrong row: %+v", q.items)
	}
	q.done(id) // answered twice, or unknown: a no-op
	if len(q.items) != 1 {
		t.Fatalf("a repeat answer changed the queue: %+v", q.items)
	}
}

func TestTUIQueueRowsCapTheShownSteers(t *testing.T) {
	m := composerModel()
	for _, text := range []string{"one", "two", "three", "four", "five"} {
		m.queue.add(m.thread.ID, text)
	}
	rows := m.queueRows(80)
	if len(rows) != tuiQueueShown+1 {
		t.Fatalf("queue rows = %d, want %d shown plus a count", len(rows), tuiQueueShown+1)
	}
	if got := rows[len(rows)-1].plain(); !strings.Contains(got, "+2 more queued") {
		t.Fatalf("the count row = %q", got)
	}
}

// ctrl+r in the composer opens the search on the newest prompt; typing narrows
// it, and ctrl+r again moves to the next older match.
func TestTUISearchFilterAndCycle(t *testing.T) {
	m := composerModel("fix the lint", "run go test", "fix the race", "ship it")
	tuiSearchKey(m, tuiKey{Kind: keyCtrlR})
	if m.input.search == nil || m.input.search.match != 3 {
		t.Fatalf("ctrl+r did not open on the newest prompt: %+v", m.input.search)
	}
	typeSearch(m, "fix")
	if got := m.input.search.match; got != 2 {
		t.Fatalf("query fix shows entry %d, want the newest fix (2)", got)
	}
	tuiSearchKey(m, tuiKey{Kind: keyCtrlR})
	if got := m.input.search.match; got != 0 {
		t.Fatalf("ctrl+r shows entry %d, want the older fix (0)", got)
	}
	tuiSearchKey(m, tuiKey{Kind: keyCtrlR})
	if got := m.input.search.match; got != 0 {
		t.Fatalf("ctrl+r past the oldest match moved to %d", got)
	}
	line, _ := m.input.searchLine()
	if line != "(reverse-i-search)`fix': fix the lint" {
		t.Fatalf("search line = %q", line)
	}
}

// Enter puts the shown match into the composer as a draft; it does not send.
func TestTUISearchAcceptPutsTheMatchInTheComposer(t *testing.T) {
	m := composerModel("fix the lint", "run go test")
	tuiSearchKey(m, tuiKey{Kind: keyCtrlR})
	typeSearch(m, "lint")
	tuiSearchKey(m, tuiKey{Kind: keyEnter})
	if m.input.search != nil {
		t.Fatal("enter left the search open")
	}
	if got := m.input.string(); got != "fix the lint" {
		t.Fatalf("composer = %q, want the accepted prompt", got)
	}
	if len(m.input.hist) != 2 {
		t.Fatalf("accepting changed the history: %q", m.input.hist)
	}
}

// Esc ends the search and gives back the composer exactly as it was, cursor
// included, with the history position it had.
func TestTUISearchCancelRestoresTheComposer(t *testing.T) {
	m := composerModel("fix the lint", "run go test")
	for _, r := range "half typed" {
		m.input.insert(r)
	}
	m.input.left()
	tuiSearchKey(m, tuiKey{Kind: keyCtrlR})
	typeSearch(m, "go")
	tuiSearchKey(m, tuiKey{Kind: keyEsc})
	if m.input.search != nil {
		t.Fatal("esc left the search open")
	}
	if got := m.input.string(); got != "half typed" || m.input.cur != len("half typed")-1 {
		t.Fatalf("composer = %q cur %d, want the draft back with its cursor", got, m.input.cur)
	}
	if m.input.hidx != len(m.input.hist) {
		t.Fatalf("cancel moved the history position to %d", m.input.hidx)
	}
}

// A query with no match shows as failing, and accepting it keeps the draft.
func TestTUISearchNoMatchKeepsTheDraft(t *testing.T) {
	m := composerModel("fix the lint")
	m.input.insert('x')
	tuiSearchKey(m, tuiKey{Kind: keyCtrlR})
	typeSearch(m, "zzz")
	line, _ := m.input.searchLine()
	if !strings.HasPrefix(line, "(failing reverse-i-search)") {
		t.Fatalf("no-match line = %q", line)
	}
	tuiSearchKey(m, tuiKey{Kind: keyEnter})
	if got := m.input.string(); got != "x" {
		t.Fatalf("accepting a failing search changed the composer to %q", got)
	}
}

// Backspace shortens the query and searches again from the newest prompt, so a
// shorter query can reach an entry the longer one had passed.
func TestTUISearchBackspaceWidensTheMatch(t *testing.T) {
	m := composerModel("fix the lint", "ship it")
	tuiSearchKey(m, tuiKey{Kind: keyCtrlR})
	typeSearch(m, "ship")
	if m.input.search.match != 1 {
		t.Fatalf("ship matched entry %d", m.input.search.match)
	}
	tuiSearchKey(m, tuiKey{Kind: keyBackspace})
	typeSearch(m, "x")
	if m.input.search.match != -1 {
		t.Fatalf("shipx matched entry %d", m.input.search.match)
	}
	tuiSearchKey(m, tuiKey{Kind: keyBackspace})
	tuiSearchKey(m, tuiKey{Kind: keyBackspace})
	if m.input.search.match != 1 {
		t.Fatalf("after backspacing to an empty query the match is %d, want the newest", m.input.search.match)
	}
}

// ctrl+r only opens the search in the composer; elsewhere it is not consumed.
func TestTUISearchOnlyOpensInTheComposer(t *testing.T) {
	m := composerModel("fix the lint")
	m.screen = tuiScreenList
	if tuiSearchKey(m, tuiKey{Kind: keyCtrlR}) || m.input.search != nil {
		t.Fatal("ctrl+r opened the search outside the composer")
	}
}

// A ':' or '?' typed into the search is query text, not the palette or help.
func TestTUISearchTakesEveryPrintableKey(t *testing.T) {
	m := composerModel("why?")
	tuiSearchKey(m, tuiKey{Kind: keyCtrlR})
	typeSearch(m, "?")
	if string(m.input.search.query) != "?" || m.input.search.match != 0 {
		t.Fatalf("query = %q match %d", string(m.input.search.query), m.input.search.match)
	}
}

// The footer keeps the status word and drops its pieces from the end as the
// bar narrows: spend first, then the turn, then the lead's runtime.
func TestTUIFooterDegradesByWidth(t *testing.T) {
	m := composerModel()
	m.roster = map[string]contracts.AgentStatus{"agent-orchestrator": contracts.AgentRunning}
	m.role = map[string]string{"agent-orchestrator": string(contracts.RoleOrchestrator)}
	m.parent = map[string]string{}
	m.harness = map[string]string{"agent-orchestrator": "claude"}
	m.model = map[string]string{"agent-orchestrator": "opus"}
	m.usage = map[string]contracts.TokenUsage{"agent-orchestrator": {InputTokens: 60_000, OutputTokens: 1_000, CostUSD: 0.42}}
	m.turn = 4

	wide := m.threadStatus(200).plain()
	for _, want := range []string{"running", "1/1 agents", "claude/opus", "turn 4", "$0.42", "61.0k tok"} {
		if !strings.Contains(wide, want) {
			t.Fatalf("wide footer %q is missing %q", wide, want)
		}
	}

	medium := m.threadStatus(40).plain()
	if strings.Contains(medium, "tok") || strings.Contains(medium, "$") {
		t.Fatalf("40-wide footer %q kept the spend", medium)
	}
	if !strings.Contains(medium, "running") || !strings.Contains(medium, "1/1 agents") {
		t.Fatalf("40-wide footer %q lost the status", medium)
	}

	narrow := m.threadStatus(10).plain()
	if !strings.Contains(narrow, "running") || strings.Contains(narrow, "agents") {
		t.Fatalf("10-wide footer %q should keep only the status word", narrow)
	}
}

// Through the whole bar at each width: the bar never exceeds the terminal,
// and the status word stays on it.
func TestTUIThreadBarDegradesAt40And80And120(t *testing.T) {
	m := composerModel()
	m.roster = map[string]contracts.AgentStatus{"agent-orchestrator": contracts.AgentRunning}
	m.role = map[string]string{"agent-orchestrator": string(contracts.RoleOrchestrator)}
	m.parent = map[string]string{}
	m.harness = map[string]string{"agent-orchestrator": "claude"}
	m.model = map[string]string{"agent-orchestrator": "opus"}
	m.usage = map[string]contracts.TokenUsage{"agent-orchestrator": {InputTokens: 60_000, OutputTokens: 1_000, CostUSD: 0.42}}
	m.turn = 4

	for _, cols := range []int{40, 80, 120} {
		bar := m.threadBar(cols)
		if bar.width() != cols {
			t.Fatalf("%d-col bar is %d cells wide", cols, bar.width())
		}
		if got := bar.plain(); !strings.Contains(got, "running") {
			t.Fatalf("%d-col bar %q lost the status", cols, got)
		}
	}
	if got := m.threadBar(120).plain(); !strings.Contains(got, "$0.42") {
		t.Fatalf("120-col bar %q is missing the spend", got)
	}
	if got := m.threadBar(40).plain(); strings.Contains(got, "$0.42") {
		t.Fatalf("40-col bar %q kept the spend", got)
	}
}

// A zero spend is left out of the footer rather than shown as $0.0000 or 0 tok.
func TestTUIFooterOmitsZeroSpend(t *testing.T) {
	m := composerModel()
	if got := m.threadStatus(200).plain(); strings.Contains(got, "$") || strings.Contains(got, "tok") {
		t.Fatalf("no usage yet, footer %q still shows spend", got)
	}
	m.usage = map[string]contracts.TokenUsage{"a": {}}
	if got := m.spendLabel(); got != "" {
		t.Fatalf("zero usage label = %q", got)
	}
	m.usage = map[string]contracts.TokenUsage{"a": {InputTokens: 2_000}}
	if got := m.spendLabel(); got != "2.0k tok" {
		t.Fatalf("tokens without cost label = %q, want the tokens alone", got)
	}
	m.usage = map[string]contracts.TokenUsage{"a": {CostUSD: 0.0001}}
	if got := m.spendLabel(); got != "<$0.01" {
		t.Fatalf("a tiny cost label = %q", got)
	}
}

// The turn count and the runtime are left out until they are known.
func TestTUIFooterOmitsUnknownTurnAndRuntime(t *testing.T) {
	m := composerModel()
	got := m.threadStatus(200).plain()
	if strings.Contains(got, "turn") || strings.Contains(got, "claude") {
		t.Fatalf("footer %q shows a turn or runtime that is unknown", got)
	}
}

// The reverse search runs through the real key path: the composer shows the
// search line, Enter accepts the match, and a second Enter sends it.
func TestTUISessionReverseSearchAcceptsIntoTheComposer(t *testing.T) {
	s := tuiServer("th_1", "running")
	run := startTuiSession(t, s, "th_1", newFakeTuiTerm(100, 30), nil)
	run.term.waitNextDraw(t, containsLine("backlog line"))

	typeLine(run.keys, "first thing")
	s.waitCall(t, "thread.steer")

	run.keys <- tuiKey{Kind: keyCtrlR}
	for _, r := range "thing" {
		run.keys <- tuiKey{Kind: keyRune, Rune: r}
	}
	run.term.waitNextDraw(t, containsLine("(reverse-i-search)`thing': first thing"))
	run.keys <- tuiKey{Kind: keyEnter}
	run.term.waitNextDraw(t, containsLine("┃ first thing▌"))

	run.keys <- tuiKey{Kind: keyEnter}
	waitSteerCalls(t, s, 2)
	var steer map[string]string
	s.callsMu.Lock()
	last := s.calls[len(s.calls)-1]
	s.callsMu.Unlock()
	if err := json.Unmarshal(last.params, &steer); err != nil {
		t.Fatal(err)
	}
	if steer["text"] != "first thing" {
		t.Fatalf("the accepted match sent %q", steer["text"])
	}
}

// waitSteerCalls blocks until the server has recorded n thread.steer calls.
func waitSteerCalls(t *testing.T, s *scriptedServer, n int) {
	t.Helper()
	for {
		s.callsMu.Lock()
		got := 0
		for _, c := range s.calls {
			if c.method == "thread.steer" {
				got++
			}
		}
		s.callsMu.Unlock()
		if got >= n {
			return
		}
		select {
		case <-s.recorded:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d thread.steer calls recorded, want %d", got, n)
		}
	}
}

// A steer in flight belongs to the thread it was sent to: switching to another
// thread shows none of its rows, and the first thread's rows are still there
// when the user comes back.
func TestTUIQueueRowsStayOnTheirThread(t *testing.T) {
	m := composerModel()
	m.thread.ID = "th_a"
	m.queue.add("th_a", "steer for a")
	m.thread.ID = "th_b"
	if rows := m.queueRows(80); len(rows) != 0 {
		t.Fatalf("thread b shows thread a's queued steer: %q", rows[0].plain())
	}
	m.queue.add("th_b", "steer for b")
	rows := m.queueRows(80)
	if len(rows) != 1 || !strings.Contains(rows[0].plain(), "steer for b") {
		t.Fatalf("thread b rows = %d, want its own steer only", len(rows))
	}
	m.thread.ID = "th_a"
	if rows := m.queueRows(80); len(rows) != 1 || !strings.Contains(rows[0].plain(), "steer for a") {
		t.Fatalf("thread a lost its queued steer when the user left it")
	}
}
