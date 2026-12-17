package cli

import "strings"

// The tab chooser is the TUI's which-key: ctrl+t raises a small box naming
// every destination with the key that jumps to it. Digits 0-9 name the first
// ten tabs (0 the thread list, vim's line start); tabs past the ninth take
// letters that continue the sequence, so every tab has a key — h and l
// excepted, which step while the box is open. The chord works wherever the
// user is — including over the composer of an open thread, where runes are
// text and bare digits cannot reach the tabs.

// tuiChooser is the open tab chooser. It keeps no state of its own: the rows
// and their keys derive from the view registry, so a registry change shows up
// on the next paint without moving anything here.
type tuiChooser struct{}

// openChooser shows the tab chooser over the current screen.
func (m *tuiModel) openChooser() {
	m.chooser = &tuiChooser{}
}

// tuiChooserKey runs the open chooser: a digit, or the letter a tab past the
// ninth takes, jumps and closes; h and l step one tab and stay, so the bar
// can be walked from inside the box; any other key closes.
func tuiChooserKey(m *tuiModel, k tuiKey) {
	if k.Kind != keyRune {
		m.chooser = nil
		return
	}
	switch k.Rune {
	case 'h':
		m.cycleView(-1)
	case 'l':
		m.cycleView(1)
	default:
		// Digits name the first ten tabs, then chooserLetters continues the
		// sequence — h and l excepted — so it is its own mapping; the box
		// shows both. An out-of-range key (a letter with no tab yet) only
		// closes.
		order := tuiViewOrder()
		i := -1
		switch {
		case k.Rune >= '0' && k.Rune <= '9':
			i = int(k.Rune - '0')
		case k.Rune >= 'a' && k.Rune <= 'z':
			if pos := strings.IndexByte(chooserLetters, byte(k.Rune)); pos >= 0 {
				i = 10 + pos
			}
		}
		if i >= 0 && i < len(order) {
			m.switchView(order[i])
		}
		m.chooser = nil
	}
}

// chooserLetters continues the chooser's keys past the ninth tab, in order.
// h and l are missing from it: the box's own stepping owns them, so no column
// may promise a key the dispatcher would eat.
const chooserLetters = "abcdefgijkmnopqrstuvwxyz"

// chooserKeyFor is the key that jumps to tab i of the bar order.
func chooserKeyFor(i int) byte {
	if i < 10 {
		return byte('0' + i)
	}
	return chooserLetters[i-10]
}

// chooserBox draws the chooser for a cols x rows body: one line per
// destination, the active tab lit the way the bar lights it, and the stepping
// hint at the foot when it fits. A body too short for one line per tab
// narrows the rows into columns — two, then more, the box widening past its
// usual 34 but never past the terminal — and drops the hint before any
// destination, since the open chooser's footer carries those keys anyway.
// Below the smallest such layout the box keeps two columns and clips its
// first rows; the keys work regardless of the rows. It returns nil when the
// terminal is too small to hold one.
func (m *tuiModel) chooserBox(cols, rows int) ([]tuiRow, int) {
	if min(34, cols-4) < 18 || rows < 4 {
		return nil, 0
	}
	order := tuiViewOrder()
	type entry struct {
		row tuiRow
		ink tuiInk // the padding ink: a lit row keeps its band across a column gap
	}
	entries := make([]entry, 0, len(order))
	for i, id := range order {
		title := tuiTabTitle(id)
		// With a thread open, tab 0 holds that thread — the title says what
		// the key actually returns to, where the palette's "show list"
		// command would close it.
		if id == tuiThreadsViewID && m.screen == tuiScreenThread {
			title = "Thread"
		}
		keyInk, titleInk := tuiInk{fg: tuiColText, bold: true}, tuiInk{fg: tuiColDim}
		if id == m.view {
			keyInk = tuiInk{fg: tuiColInk, bg: tuiColSelect, bold: true}
			titleInk = keyInk
		}
		entries = append(entries, entry{
			row: tuiText(string(chooserKeyFor(i))+"  ", keyInk).join(tuiText(title, titleInk)),
			ink: titleInk,
		})
	}
	hint := tuiFaint("h / l step  ·  esc closes")
	room := rows - 2 // box top and bottom edges

	// colW measures an n-across layout: the widest row in each column.
	colW := func(n int) []int {
		depth := (len(entries) + n - 1) / n
		ws := make([]int, n)
		for j := range ws {
			lo, hi := j*depth, min((j+1)*depth, len(entries))
			if lo >= len(entries) {
				break
			}
			for _, e := range entries[lo:hi] {
				ws[j] = max(ws[j], e.row.width())
			}
		}
		return ws
	}
	// An n-across line is the columns' widths with a three-cell gap
	// between them.
	lineW := func(ws []int) int {
		w := -3 // the gap after the final column is never drawn
		for _, cw := range ws {
			w += cw + 3
		}
		return w
	}

	// The fewest columns that name every destination within the room: one
	// per line while the body is tall enough, a column added each time the
	// rows run short. When no layout fits at all, the two-column box that
	// follows clips to the room — the keys keep working either way.
	columns, hinted := 2, true
	for n := 1; n <= len(entries); n++ {
		depth := (len(entries) + n - 1) / n
		withHint := depth + 1
		if n == 1 {
			withHint = depth + 2 // the blank line that spaces the hint from the list
		}
		if withHint > room && (n == 1 || depth > room) {
			continue
		}
		if lineW(colW(n))+4 > cols-4 {
			break // more columns are only wider, so nothing else fits
		}
		columns, hinted = n, withHint <= room
		break
	}
	depth := (len(entries) + columns - 1) / columns
	ws := colW(columns)
	var lines []tuiRow
	for i := 0; i < depth; i++ {
		var line tuiRow
		for j := 0; j < columns; j++ {
			k := j*depth + i
			if k >= len(entries) {
				break
			}
			e := entries[k]
			if j < columns-1 {
				line = line.join(e.row.padTo(ws[j]+3, e.ink))
			} else {
				line = line.join(e.row)
			}
		}
		lines = append(lines, line)
	}
	if hinted {
		if columns == 1 {
			lines = append(lines, nil) // a breath between the list and the hint
		}
		lines = append(lines, hint)
	}
	// The hint yields before any destination does: the width-break path above
	// can leave a hinted layout taller than the room, and the keys it names
	// are already in the footer under the box.
	if len(lines) > room && hinted {
		lines = lines[:len(lines)-1]
		if columns == 1 {
			lines = lines[:len(lines)-1]
		}
	}
	if len(lines) > room {
		lines = lines[len(lines)-room:]
	}
	width := min(max(34, lineW(ws)+4), cols-4)
	return tuiBox(width, len(lines)+2, tuiText("Go to", tuiInk{fg: tuiColAccent, bold: true}), nil, lines), width
}
