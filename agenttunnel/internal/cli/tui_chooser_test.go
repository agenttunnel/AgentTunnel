package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The chooser's keys, against the real registry: digits name the first ten
// tabs, letters continue the sequence past the ninth, h/l step and stay, and
// any other key closes without jumping.
func TestTUIChooserJumpStepAndClose(t *testing.T) {
	order := tuiViewOrder()
	if len(order) < 11 {
		t.Fatalf("want at least eleven tabs for '9' and 'a', got %q", order)
	}
	nine, eleven, last := order[9], order[10], order[len(order)-1]
	m := newTuiModel(tuiTestClock())

	// h and l step one tab and keep the chooser open; h from the list wraps
	// to the last tab.
	m.openChooser()
	tuiChooserKey(m, tuiKey{Kind: keyRune, Rune: 'h'})
	if m.view != last {
		t.Fatalf("h should wrap to the last tab; view = %q", m.view)
	}
	if m.chooser == nil {
		t.Fatal("stepping must keep the chooser open")
	}
	tuiChooserKey(m, tuiKey{Kind: keyRune, Rune: 'l'})
	if m.view != tuiThreadsViewID || m.chooser == nil {
		t.Fatalf("l should step back to the list; view = %q", m.view)
	}

	// A digit jumps and closes; 0 is the thread list.
	m.openChooser()
	tuiChooserKey(m, tuiKey{Kind: keyRune, Rune: '9'})
	if m.view != nine || m.chooser != nil {
		t.Fatalf("9 should jump to the tenth tab and close; view = %q", m.view)
	}

	// Past the ninth tab the letters continue the sequence.
	m.openChooser()
	tuiChooserKey(m, tuiKey{Kind: keyRune, Rune: 'a'})
	if m.view != eleven || m.chooser != nil {
		t.Fatalf("'a' should jump to the eleventh tab and close; view = %q", m.view)
	}

	// Any other key closes without jumping: esc, a letter with no tab behind
	// it, and a non-rune key all leave the view alone.
	for _, k := range []tuiKey{
		{Kind: keyEsc},
		{Kind: keyRune, Rune: 'z'},
		{Kind: keyEnter},
	} {
		m.openChooser()
		tuiChooserKey(m, k)
		if m.chooser != nil {
			t.Fatalf("key %v should close the chooser", k)
		}
		if m.view != eleven {
			t.Fatalf("key %v should not move the view; view = %q", k, m.view)
		}
	}
}

// The chooser's letters never name the keys its own stepping eats: h and l
// step while the box is open, so the sequence past the ninth tab skips them,
// and the letter beside a skip jumps where the label says.
func TestTUIChooserLettersSkipTheStepKeys(t *testing.T) {
	for i := 0; i < 10+len(chooserLetters); i++ {
		if k := chooserKeyFor(i); k == 'h' || k == 'l' {
			t.Fatalf("chooserKeyFor(%d) = %q; stepping owns h and l", i, k)
		}
	}

	// Nineteen tabs: the eighteenth — h's slot, the seventh past the tenth
	// — is 'i'.
	views := make([]tuiView, 18)
	for i := range views {
		views[i] = bodyView(string(rune('A'+i)), i+1, "body")
	}
	tuiTestRegistry(t, views...)
	m := newTuiModel(tuiTestClock())
	m.openChooser()
	tuiChooserKey(m, tuiKey{Kind: keyRune, Rune: 'h'})
	if m.chooser == nil || m.view != "R" {
		t.Fatalf("h should step to the last tab and stay open; view = %q, open = %v", m.view, m.chooser != nil)
	}
	tuiChooserKey(m, tuiKey{Kind: keyRune, Rune: 'i'})
	if m.view != "Q" || m.chooser != nil {
		t.Fatalf("'i' should jump to order[17] and close; view = %q", m.view)
	}
}

// The chooser names every destination with its key, whatever the terminal
// width, and paints without panicking at the same small sizes the views do.
func TestTUIChooserRendersEveryDestination(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.rows = []psRow{{thread: threadListRow{ID: "th_1", Title: "api work"}}}
	m.openChooser()
	frame := tuiPlain(render(m, 100, 30))
	order := tuiViewOrder()
	nine, eleven := order[9], order[10]
	for _, want := range []string{
		"Go to", "0  Threads", "9  " + tuiTitleOf(nine), "a  " + tuiTitleOf(eleven), "h / l step",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("the chooser is missing %q:\n%s", want, frame)
		}
	}

	// The active tab carries the lit row, the way the bar lights it.
	m.view = nine
	frame = tuiPlain(render(m, 100, 30))
	key := tuiText("9  ", tuiInk{fg: tuiColInk, bg: tuiColSelect, bold: true})
	if !strings.Contains(frame, tuiPlain(key.render(tuiTheme{}))) {
		t.Fatalf("the active tab's row is not lit:\n%s", frame)
	}
	if !strings.Contains(frame, "0-9 jump") {
		t.Fatalf("the chooser's own footer is missing:\n%s", frame)
	}

	// A short terminal pairs the rows in two columns, and as the rows run out
	// it narrows into more — the hint's line given to a destination first,
	// since the footer carries those keys while the box is open. Eighteen tabs
	// need three columns of six rows at 80 columns (four do not fit the width),
	// so a 10-row terminal is the shortest that names every destination; below
	// it the box clips, as its doc comment says.
	for _, height := range []int{13, 12, 11, 10} {
		short := tuiPlain(render(m, 80, height))
		for _, id := range tuiViewOrder() {
			if !strings.Contains(short, tuiTabTitle(id)) {
				t.Errorf("the 80x%d chooser lost tab %q:\n%s", height, id, short)
			}
		}
		if !strings.Contains(short, "Go to") {
			t.Errorf("the 80x%d chooser lost its title:\n%s", height, short)
		}
	}

	// The hint stays while it fits — at 12 rows a three-column layout holds
	// every destination and the hint — and at 10 rows it is the line that
	// goes instead of a destination: the keys it names are already in the
	// footer under the box, which spells the same keys as "esc close".
	if twelve := tuiPlain(render(m, 80, 12)); !strings.Contains(twelve, "esc closes") {
		t.Errorf("the 80x12 chooser lost its hint:\n%s", twelve)
	}
	if ten := tuiPlain(render(m, 80, 10)); strings.Contains(ten, "esc closes") {
		t.Errorf("the 80x10 chooser kept its hint:\n%s", ten)
	}

	for _, sz := range [][2]int{{1, 1}, {2, 2}, {6, 3}, {10, 6}, {40, 12}, {80, 6}} {
		cols, rows := sz[0], sz[1]
		out := render(m, cols, rows)
		if got := len(strings.Split(out, "\n")); got != rows {
			t.Errorf("chooser at %dx%d: %d lines, want %d", cols, rows, got, rows)
		}
	}
}

// With a thread open, tab 0 holds that thread: the chooser row says so, and
// the palette's "show list" — which would close the thread — drops its 0 hint.
func TestTUIChooserNamesTheOpenThreadOnTabZero(t *testing.T) {
	m := tuiViewModel()
	m.screen = tuiScreenThread
	m.thread = threadListRow{ID: "th_1", Title: "api work"}
	m.openChooser()
	frame := tuiPlain(render(m, 100, 30))
	if !strings.Contains(frame, "0  Thread") || strings.Contains(frame, "0  Threads") {
		t.Fatalf("tab 0 should name the open thread:\n%s", frame)
	}
	for _, a := range m.allActions() {
		if a.Title == "Threads: show list" && a.Hint != "" {
			t.Fatalf("show list hints %q with a thread open; key 0 keeps the thread", a.Hint)
		}
	}
}

// The open thread's footer names the chord early in the row, where narrow-
// terminal clipping cannot take it: '?' is text in the composer, so the footer
// is the one place that tells a typing user the tabs are a chord away.
func TestTUIThreadFooterNamesTheChooserChord(t *testing.T) {
	now := tuiTestClock()
	m := newTuiModel(now)
	tuiOpenWith(m, threadListRow{ID: "th_open0000001", Title: "the open job"}, "demo", nil, nil)
	for _, r := range "half typed" {
		m.typeRune(r)
	}
	lines := strings.Split(render(m, 80, 24), "\n")
	footer := tuiPlain(lines[len(lines)-1])
	if !strings.Contains(footer, "ctrl+t go to") {
		t.Fatalf("the thread footer at 80 columns lost the chooser hint:\n%s", footer)
	}
}

// Every surface's footer names the chooser at 80 columns, where tail clipping
// bites: the list drops its optional hints to keep it, and every view carries
// it at the front of its row, where clipping cannot reach.
func TestTUIEveryFooterNamesTheChooserAt80Columns(t *testing.T) {
	list := tuiViewModel()
	footerAt := func(m *tuiModel) string {
		lines := strings.Split(render(m, 80, 24), "\n")
		return tuiPlain(lines[len(lines)-1])
	}
	if footer := footerAt(list); !strings.Contains(footer, "ctrl+t go to") {
		t.Fatalf("the list footer at 80 columns lost the chooser hint:\n%s", footer)
	}
	for _, v := range tuiViewRegistry {
		m := tuiViewModel()
		m.view = v.ID
		c := &tuiFakeCaller{replies: tuiViewReplies()}
		v.Load(context.Background(), c, m)
		tuiDrainJobs(t, m, c)
		if footer := footerAt(m); !strings.Contains(footer, "ctrl+t go to") {
			t.Errorf("view %s's footer at 80 columns lost the chooser hint:\n%s", v.ID, footer)
		}
	}
}

// ctrl+t raises the chooser and its keys own the session: a chord over an open
// thread's composer, where digits are text, jumps to a tab from a non-empty
// draft and comes back to find the thread and the draft as they were.
func TestTUIChooserRoutesFromAnOpenThread(t *testing.T) {
	tuiTestRegistry(t,
		bodyView("alpha", 10, "alpha body"),
		bodyView("beta", 20, "beta body"),
	)
	r := startRoutingSession(t, newTuiModel(time.Now()))
	r.term.waitNextDraw(t, containsLine("the tui job"))

	// Open the thread and type half a message.
	r.keys <- tuiEnter
	r.term.waitNextDraw(t, containsLine("backlog line"))
	for _, k := range tuiRunes("half 3") {
		r.keys <- k
	}
	r.term.waitNextDraw(t, containsLine("half 3"))

	// The chord opens the chooser over the composer.
	r.keys <- tuiKey{Kind: keyCtrlT}
	r.term.waitNextDraw(t, containsLine("Go to"))
	r.keys <- tuiKey{Kind: keyRune, Rune: '1'}
	r.term.waitNextDraw(t, containsLine("alpha body"))

	// Esc comes back to the thread: still open, draft intact.
	r.keys <- tuiKey{Kind: keyEsc}
	r.term.waitNextDraw(t, func(f string) bool {
		return strings.Contains(f, "backlog line") && strings.Contains(f, "half 3")
	})

	r.keys <- tuiKey{Kind: keyCtrlC}
	r.waitExit(t)
}

// A paste while the chooser is open closes it and lands whole on the surface
// under the box: the composer takes the text in one piece, and the digits in
// it never become jump keys.
func TestTUIChooserPasteClosesOnceAndLandsWhole(t *testing.T) {
	tuiTestRegistry(t,
		bodyView("alpha", 10, "alpha body"),
		bodyView("beta", 20, "beta body"),
	)
	r := startRoutingSession(t, newTuiModel(time.Now()))
	r.term.waitNextDraw(t, containsLine("the tui job"))

	// Open the thread and the chooser over its composer.
	r.keys <- tuiEnter
	r.term.waitNextDraw(t, containsLine("backlog line"))
	r.keys <- tuiKey{Kind: keyCtrlT}
	r.term.waitNextDraw(t, containsLine("Go to"))

	// The paste begins with a digit: split one rune at a time, it would open
	// alpha instead of the composer.
	r.keys <- tuiKey{Kind: keyPaste, Text: "1 and 2"}
	frame := r.term.waitNextDraw(t, containsLine("┃ 1 and 2"))
	if strings.Contains(frame, "Go to") {
		t.Fatalf("the chooser stayed open over the composer:\n%s", frame)
	}
	if !strings.Contains(frame, "backlog line") {
		t.Fatalf("the paste left the thread:\n%s", frame)
	}
	if strings.Contains(frame, "alpha body") {
		t.Fatalf("a pasted digit jumped tabs:\n%s", frame)
	}

	r.keys <- tuiKey{Kind: keyCtrlC}
	r.waitExit(t)
}

// tuiTitleOf is the bar's label for a registered tab.
func tuiTitleOf(id string) string {
	for _, v := range tuiViewRegistry {
		if v.ID == id {
			return v.Title
		}
	}
	return ""
}
