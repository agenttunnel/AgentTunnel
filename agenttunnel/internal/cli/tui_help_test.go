package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

// typeKeys feeds runes to the palette, the way the session does.
func typeKeys(m *tuiModel, text string) {
	for _, r := range text {
		tuiPaletteKey(m, tuiKey{Kind: keyRune, Rune: r})
	}
}

// '?' opens the help overlay on a list or a tab; esc, '?' and q close it.
func TestTUIHelpOpensOnQuestionMarkAndCloses(t *testing.T) {
	tuiTestRegistry(t, notesView())
	for name, tc := range map[string]struct {
		setup func(m *tuiModel)
		open  bool
	}{
		"thread list":      {func(m *tuiModel) {}, true},
		"registered tab":   {func(m *tuiModel) { m.switchView("notes") }, true},
		"filter typing":    {func(m *tuiModel) { m.filter = &tuiListFilter{typing: true} }, false},
		"open composer":    {func(m *tuiModel) { m.screen = tuiScreenThread; m.thread = threadListRow{ID: "th_1"} }, false},
		"thread with pane": {func(m *tuiModel) { m.screen = tuiScreenThread; m.pane = &tuiDetail{} }, true},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTuiModel(tuiTestClock())
			tc.setup(m)
			if got := tuiHelpOpens(m, tuiKey{Kind: keyRune, Rune: '?'}); got != tc.open {
				t.Fatalf("'?' opens help = %v, want %v", got, tc.open)
			}
		})
	}

	for _, closer := range []tuiKey{{Kind: keyEsc}, {Kind: keyRune, Rune: '?'}, {Kind: keyRune, Rune: 'q'}} {
		m := newTuiModel(tuiTestClock())
		m.help = &tuiHelp{}
		tuiHelpKey(m, closer, 24)
		if m.help != nil || m.quit {
			t.Fatalf("key %+v should close help without quitting: help=%v quit=%v", closer, m.help != nil, m.quit)
		}
	}

	// Other keys scroll but never close, and never reach the screen under it.
	m := newTuiModel(tuiTestClock())
	m.help = &tuiHelp{}
	tuiHelpKey(m, tuiKey{Kind: keyRune, Rune: 'x'}, 24)
	if m.help == nil {
		t.Fatal("an ordinary key closed help")
	}

	// The palette's Help entry opens the same overlay.
	m = newTuiModel(tuiTestClock())
	m.openPalette()
	typeKeys(m, "keyboard")
	tuiPaletteKey(m, tuiKey{Kind: keyEnter})
	if m.help == nil {
		t.Fatal("Help: keyboard shortcuts did not open the overlay")
	}
}

// In an open thread's composer '?' is text: it types, and help stays shut.
func TestTUIHelpDoesNotStealQuestionMarkFromComposer(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.screen = tuiScreenThread
	m.thread = threadListRow{ID: "th_1"}
	if tuiHelpOpens(m, tuiKey{Kind: keyRune, Rune: '?'}) {
		t.Fatal("'?' opened help over the composer")
	}
	var tracker *turnTracker
	tuiThreadKey(m, &tracker, tuiKey{Kind: keyRune, Rune: '?'}, 24, func(string) {})
	if m.help != nil {
		t.Fatal("help opened while typing")
	}
	if got := m.input.take(); got != "?" {
		t.Fatalf("composer got %q, want the question mark typed", got)
	}
}

// The overlay fits 80x24 and 40x10, keeps its key labels in view, and never
// draws past the body it was given.
func TestTUIHelpRendersAtSmallSizes(t *testing.T) {
	for _, tc := range []struct {
		cols, rows int
		want       []string
	}{
		{80, 24, []string{"Keys", "ctrl+k", "alt+enter"}},
		{40, 10, []string{"Keys", "ctrl+k"}},
	} {
		m := newTuiModel(tuiTestClock())
		m.help = &tuiHelp{}
		frame := strings.Split(render(m, tc.cols, tc.rows), "\n")
		if len(frame) != tc.rows {
			t.Fatalf("%dx%d: %d lines, want %d", tc.cols, tc.rows, len(frame), tc.rows)
		}
		joined := tuiPlain(strings.Join(frame, "\n"))
		for _, want := range tc.want {
			if !strings.Contains(joined, want) {
				t.Fatalf("%dx%d: %q missing from help:\n%s", tc.cols, tc.rows, want, joined)
			}
		}
		for i, line := range frame {
			if w := len([]rune(tuiPlain(line))); w > tc.cols {
				t.Fatalf("%dx%d: row %d is %d wide", tc.cols, tc.rows, i, w)
			}
		}
	}
}

// Scrolling reaches the bottom of a long table and stops there.
func TestTUIHelpScrollsToTheLastBinding(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.help = &tuiHelp{}
	box, _ := m.helpBox(80, 12)
	if box == nil {
		t.Fatal("no help box at 80x12")
	}
	for i := 0; i < 100; i++ {
		tuiHelpKey(m, tuiKey{Kind: keyDown}, 12)
		m.helpBox(80, 12)
	}
	box, _ = m.helpBox(80, 12)
	last := tuiPlain(strings.Join(tuiPlainRows(box), "\n"))
	if !strings.Contains(last, "esc") || !strings.Contains(last, "close") {
		t.Fatalf("scrolled to the end, want the palette rows:\n%s", last)
	}
	if m.help.scroll < 1 {
		t.Fatalf("scroll did not move: %d", m.help.scroll)
	}
}

// An unfiltered palette groups its commands under headings; a typed query
// drops them so the matches stay compact.
func TestTUIPaletteSectionsGroupAndCollapse(t *testing.T) {
	tuiTestRegistry(t, notesView())
	m := newTuiModel(tuiTestClock())
	m.rows = []psRow{{thread: threadListRow{ID: "th_1", Title: "api work"}}}
	m.openPalette()
	groupedRows := tuiPlainRows(mustPaletteBox(t, m, 80, 40))
	grouped := tuiPlain(strings.Join(groupedRows, "\n"))
	for _, heading := range []string{"Threads", "Actions", "Views"} {
		if !strings.Contains(grouped, heading) {
			t.Fatalf("unfiltered palette has no %q heading:\n%s", heading, grouped)
		}
	}
	for _, heading := range []string{"Threads", "Actions", "Views", "Open thread"} {
		if n := countHeadings(groupedRows, heading); n != 1 {
			t.Fatalf("unfiltered palette shows the %q heading %d times, want once:\n%s", heading, n, grouped)
		}
	}

	typeKeys(m, "notes")
	filteredRows := tuiPlainRows(mustPaletteBox(t, m, 80, 40))
	filtered := tuiPlain(strings.Join(filteredRows, "\n"))
	// The "Threads" command "Threads: new solo thread" fuzzy-matches "notes",
	// so its title would trip the heading substring. Command rows are not
	// headings, so the substring scan skips them; countHeadings below still
	// catches a real heading row.
	var headingText []string
	for _, r := range filteredRows {
		if !strings.Contains(r, "Threads: ") {
			headingText = append(headingText, r)
		}
	}
	headings := tuiPlain(strings.Join(headingText, "\n"))
	for _, heading := range []string{"Threads", "Actions", "Views"} {
		if strings.Contains(headings, heading) {
			t.Fatalf("filtered palette kept the %q heading:\n%s", heading, filtered)
		}
	}
	if !strings.Contains(filtered, "Show Notes") {
		t.Fatalf("filtered palette lost its match:\n%s", filtered)
	}
	for _, heading := range []string{"Threads", "Actions", "Views", "Open thread"} {
		if n := countHeadings(filteredRows, heading); n != 0 {
			t.Fatalf("filtered palette kept the %q heading:\n%s", heading, filtered)
		}
	}
}

// countHeadings counts the rows whose text is exactly heading once the box
// border and padding are set aside, so "Threads: show list" does not count.
func countHeadings(rows []string, heading string) int {
	n := 0
	for _, r := range rows {
		if strings.Trim(r, " │") == heading {
			n++
		}
	}
	return n
}

// Two threads can share a title. Both stay in the palette, and a Recent entry
// reopens the thread it was recorded for, not the first thread with that title.
func TestTUIPaletteRecentKeysOnThreadIdentity(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.rows = []psRow{
		{thread: threadListRow{ID: "th_aaaaaaaa", Title: "api work"}},
		{thread: threadListRow{ID: "th_bbbbbbbb", Title: "api work"}},
	}
	sameTitle := func() int {
		n := 0
		for _, a := range m.paletteMatches() {
			if strings.HasPrefix(a.Title, "Open thread: api work") {
				n++
			}
		}
		return n
	}
	pick := func(id string) {
		for i, a := range m.paletteMatches() {
			if a.identity() == "thread:"+id {
				m.palette.cursor = i
				return
			}
		}
		t.Fatalf("no palette row for %s", id)
	}

	m.openPalette()
	typeKeys(m, "api work")
	if n := sameTitle(); n != 2 {
		t.Fatalf("palette lists %d threads titled 'api work', want both", n)
	}
	pick("th_bbbbbbbb")
	tuiPaletteKey(m, tuiKey{Kind: keyEnter})
	if m.openID != "th_bbbbbbbb" {
		t.Fatalf("openID = %q, want the second thread", m.openID)
	}

	m.openID = ""
	m.openPalette()
	first := m.paletteMatches()[0]
	if first.Section != tuiRecentSection || first.identity() != "thread:th_bbbbbbbb" {
		t.Fatalf("first match = %q (%q, id %q), want the second thread under Recent", first.Title, first.Section, first.identity())
	}
	tuiPaletteKey(m, tuiKey{Kind: keyEnter})
	if m.openID != "th_bbbbbbbb" {
		t.Fatalf("recent entry opened %q, want th_bbbbbbbb", m.openID)
	}

	m.openPalette()
	if n := sameTitle(); n != 2 {
		t.Fatalf("after a recent run the palette lists %d threads titled 'api work', want both", n)
	}
}

// The thread entries are built once per thread list: a paint with the same
// list reuses them, and a new list replaces them.
func TestTUIPaletteThreadEntriesFollowTheList(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.rows = []psRow{{thread: threadListRow{ID: "th_1", Title: "first"}}}
	m.openPalette()
	before := m.paletteMatches()
	_ = render(m, 80, 40)
	if got := m.threadActions(); len(got) != 1 || &m.palette.threadActs[0] != &got[0] {
		t.Fatal("a paint rebuilt the thread entries")
	}
	m.setList([]psRow{{thread: threadListRow{ID: "th_2", Title: "second"}}})
	after := m.paletteMatches()
	if last := after[len(after)-1]; last.Title != "Open thread: second" || before[len(before)-1].Title != "Open thread: first" {
		t.Fatalf("palette did not follow the new thread list: last entries %q, want the new thread", last.Title)
	}
}

// A command run from the palette is listed first under Recent the next time
// it opens, once, and only while the query is empty.
func TestTUIPaletteRecentActionsFirst(t *testing.T) {
	tuiTestRegistry(t, notesView())
	m := newTuiModel(tuiTestClock())
	m.openPalette()
	typeKeys(m, "notes")
	tuiPaletteKey(m, tuiKey{Kind: keyEnter})
	if m.view != "notes" {
		t.Fatalf("Show Notes did not run: view=%q", m.view)
	}

	m.switchView(tuiThreadsViewID)
	m.openPalette()
	first := m.paletteMatches()[0]
	if first.Title != "Show Notes" || first.Section != tuiRecentSection {
		t.Fatalf("first match = %q in %q, want Show Notes under Recent", first.Title, first.Section)
	}
	count := 0
	for _, a := range m.paletteMatches() {
		if a.Title == "Show Notes" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("Show Notes listed %d times, want once", count)
	}

	typeKeys(m, "show")
	for _, a := range m.paletteMatches() {
		if a.Section == tuiRecentSection {
			t.Fatalf("a typed query still shows Recent: %q", a.Title)
		}
	}
}

// Recent keeps the newest commands only, one per title, capped.
func TestTUIPaletteRecentIsCapped(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	for _, title := range []string{"a", "b", "c", "d", "e", "f", "c"} {
		m.rememberAction(title)
	}
	want := []string{"c", "f", "e", "d", "b"}
	if strings.Join(m.recent, ",") != strings.Join(want, ",") {
		t.Fatalf("recent = %v, want %v", m.recent, want)
	}
}

// Degenerate terminals draw nothing and never panic.
func TestTUISmallTerminalPaletteAndHelpDoNotPanic(t *testing.T) {
	for _, size := range []struct{ cols, rows int }{
		{0, 0}, {1, 1}, {10, 3}, {19, 10}, {20, 3}, {20, 4}, {40, 2}, {40, 10},
	} {
		m := newTuiModel(tuiTestClock())
		m.openPalette()
		_ = render(m, size.cols, size.rows)
		m.palette = nil
		m.help = &tuiHelp{scroll: 50}
		_ = render(m, size.cols, size.rows)
		if box, _ := m.helpBox(size.cols, size.rows); size.rows < 4 && box != nil {
			t.Fatalf("%dx%d: help drew a box in %d rows", size.cols, size.rows, size.rows)
		}
	}
}

// mustPaletteBox is the palette panel at cols x rows, failing when it is absent.
func mustPaletteBox(t *testing.T, m *tuiModel, cols, rows int) []tuiRow {
	t.Helper()
	box, _ := m.paletteBox(cols, rows)
	if box == nil {
		t.Fatalf("no palette box at %dx%d", cols, rows)
	}
	return box
}

// Every thread in the list is a palette entry under Threads; running it asks
// the loop to open that thread.
func TestTUIPaletteOpensAThreadFromTheList(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.rows = []psRow{{thread: threadListRow{ID: "th_abcdef12", Title: "api work"}}}
	m.openPalette()
	typeKeys(m, "api work")
	tuiPaletteKey(m, tuiKey{Kind: keyEnter})
	if m.openID != "th_abcdef12" {
		t.Fatalf("openID = %q, want the listed thread", m.openID)
	}
}

// The list footer names '?' at 80x24, where the trailing hints are clipped.
func TestTUIListFooterShowsTheHelpKeyAt80x24(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	if got := tuiPlain(render(m, 80, 24)); !strings.Contains(got, "? keys") {
		t.Fatalf("the list footer at 80x24 hides '? keys':\n%s", got)
	}
}

// Drawing the overlay never moves its scroll; a key clamps it, so one press
// always moves the view, however far past the end the stored scroll was.
func TestTUIHelpRenderIsPureAndKeysClamp(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.help = &tuiHelp{scroll: 500}
	if box, _ := m.helpBox(80, 12); box == nil {
		t.Fatal("no help box at 80x12")
	}
	if m.help.scroll != 500 {
		t.Fatalf("render moved the scroll to %d", m.help.scroll)
	}
	tuiHelpKey(m, tuiKey{Kind: keyUp}, 12)
	if want := tuiHelpLineCount() - (12 - 2); m.help.scroll != want {
		t.Fatalf("scroll after up = %d, want the clamped end %d", m.help.scroll, want)
	}
}

// tuiRoutingSession is a thread list session the key routing test drives.
type tuiRoutingSession struct {
	term *fakeTuiTerm
	keys chan tuiKey
	done chan error
}

// startRoutingSession runs tuiSession on the thread list with m as its state.
// The session is cancelled when the test ends.
func startRoutingSession(t *testing.T, m *tuiModel) tuiRoutingSession {
	t.Helper()
	c := dialScripted(t, tuiServer("th_1", "running"))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := tuiRoutingSession{term: newFakeTuiTerm(100, 30), keys: make(chan tuiKey, 16), done: make(chan error, 1)}
	go func() { r.done <- tuiSession(ctx, c, m, "", r.keys, r.term, nil) }()
	return r
}

// waitExit fails unless the session returns nil within a few seconds.
func (r tuiRoutingSession) waitExit(t *testing.T) {
	t.Helper()
	select {
	case err := <-r.done:
		if err != nil {
			t.Fatalf("tuiSession: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session did not exit")
	}
}

// Key routing through the real session loop: help, dialogs and quit each take
// the keys they own, and nothing else leaks through.
func TestTUIKeyRoutingHelpDialogAndQuit(t *testing.T) {
	helpOpen := containsLine("Keys")
	helpClosed := func(f string) bool { return !strings.Contains(f, "Keys") }

	t.Run("ctrl+c quits with help open", func(t *testing.T) {
		r := startRoutingSession(t, newTuiModel(time.Now()))
		r.keys <- tuiKey{Kind: keyRune, Rune: '?'}
		r.term.waitNextDraw(t, helpOpen)
		r.keys <- tuiKey{Kind: keyCtrlC}
		r.waitExit(t)
	})

	t.Run("q closes help and does not quit", func(t *testing.T) {
		r := startRoutingSession(t, newTuiModel(time.Now()))
		r.keys <- tuiKey{Kind: keyRune, Rune: '?'}
		r.term.waitNextDraw(t, helpOpen)
		r.keys <- tuiKey{Kind: keyRune, Rune: 'q'}
		r.term.waitNextDraw(t, helpClosed)
		// The session is still answering keys: '?' opens help again.
		r.keys <- tuiKey{Kind: keyRune, Rune: '?'}
		r.term.waitNextDraw(t, helpOpen)
		r.keys <- tuiKey{Kind: keyCtrlC}
		r.waitExit(t)
	})

	t.Run("q on the list quits", func(t *testing.T) {
		r := startRoutingSession(t, newTuiModel(time.Now()))
		r.term.waitNextDraw(t, containsLine("the tui job"))
		r.keys <- tuiKey{Kind: keyRune, Rune: 'q'}
		r.waitExit(t)
	})

	t.Run("? with a dialog open does not open help", func(t *testing.T) {
		m := newTuiModel(time.Now())
		m.openPrompt("Rename thread", "", func(*tuiModel, string) {})
		r := startRoutingSession(t, m)
		r.term.waitNextDraw(t, containsLine("Rename thread"))
		r.keys <- tuiKey{Kind: keyRune, Rune: '?'}
		r.keys <- tuiKey{Kind: keyEsc}
		// Esc closes the dialog the '?' went to. Had '?' opened help instead,
		// Esc would have closed that and left the dialog on screen.
		r.term.waitNextDraw(t, func(f string) bool { return !strings.Contains(f, "Rename thread") && !strings.Contains(f, "Keys") })
		r.keys <- tuiKey{Kind: keyCtrlC}
		r.waitExit(t)
	})
}

// The thread list's keys that the table once omitted are rows of their own, in
// the list group. The thread's ctrl+b row stays as the sidebar toggle.
func TestTUIKeyTableListRowsArePresent(t *testing.T) {
	for _, want := range []tuiKeyBinding{
		{tuiCtxList, "tab / shift+tab / ←/→ / h / l", "next / previous view"},
		{tuiCtxList, "0-9", "jump to the first ten tabs"},
		{tuiCtxList, "s", "new solo thread"},
		{tuiCtxList, "ctrl+b", "show or hide preview (90+ columns; sidebar on a thread)"},
		{tuiCtxThread, "ctrl+b", "show or hide sidebar"},
		{tuiCtxThread, "tab / shift+tab", "next / previous tab"},
		{tuiCtxThread, "←/→ (empty prompt)", "next / previous tab"},
		{tuiCtxThread, "ctrl+t", "tab chooser: jump without closing the thread"},
		{tuiCtxTabs, "0-9", "jump to the first ten tabs"},
		{tuiCtxTabs, "ctrl+t", "tab chooser: every tab with its key"},
		{tuiCtxTabs, "tab / shift+tab / h / l", "next / previous tab (files keeps h/l for its tree)"},
	} {
		found := false
		for _, b := range tuiKeyTable {
			if b == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("help table has no row %+v", want)
		}
	}
}

// The list footer keeps ? keys, ctrl+k commands and q quit at 80 columns, where
// the optional hints drop out first (the chooser hint among the last to go).
// At 120 columns the full set returns, including the ctrl+b preview; the
// footer names the tab chooser where it once named the arrows, which still
// step and stay in the help table.
func TestTUIListFooterKeepsImportantHintsAt80Columns(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.rows = []psRow{{thread: threadListRow{ID: "th_1", Title: "api work"}}}
	footer := func(cols int) string {
		frame := strings.Split(render(m, cols, 24), "\n")
		return tuiPlain(frame[len(frame)-1])
	}
	narrow := footer(80)
	// The chooser hint stays beside the pinned trio: ↑/↓ drops before it,
	// because the chord is how a new user finds the tabs at all.
	for _, want := range []string{"ctrl+t go to", "? keys", "ctrl+k commands", "q quit"} {
		if !strings.Contains(narrow, want) {
			t.Fatalf("80-column list footer lost %q:\n%s", want, narrow)
		}
	}
	wide := footer(120)
	for _, want := range []string{"ctrl+b preview", "ctrl+t go to", "/ filter", "? keys", "ctrl+k commands", "q quit"} {
		if !strings.Contains(wide, want) {
			t.Fatalf("120-column list footer lost %q:\n%s", want, wide)
		}
	}
}
