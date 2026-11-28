package cli

import (
	"strings"
	"testing"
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
	m.openPalette()
	grouped := tuiPlain(strings.Join(tuiPlainRows(mustPaletteBox(t, m, 80, 40)), "\n"))
	for _, heading := range []string{"Threads", "Actions", "Views"} {
		if !strings.Contains(grouped, heading) {
			t.Fatalf("unfiltered palette has no %q heading:\n%s", heading, grouped)
		}
	}

	typeKeys(m, "notes")
	filtered := tuiPlain(strings.Join(tuiPlainRows(mustPaletteBox(t, m, 80, 40)), "\n"))
	for _, heading := range []string{"Threads", "Actions", "Views"} {
		if strings.Contains(filtered, heading) {
			t.Fatalf("filtered palette kept the %q heading:\n%s", heading, filtered)
		}
	}
	if !strings.Contains(filtered, "Show Notes") {
		t.Fatalf("filtered palette lost its match:\n%s", filtered)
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
