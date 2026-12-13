package cli

// Context names group the keys in the help overlay, in the order they show.
const (
	tuiCtxGlobal  = "Global"
	tuiCtxList    = "Thread list"
	tuiCtxThread  = "Thread"
	tuiCtxTabs    = "Tabs"
	tuiCtxPalette = "Command palette"
)

// tuiKeyBinding is one row of the help overlay: the key label, what it does,
// and the screen it applies to.
type tuiKeyBinding struct {
	Context string
	Key     string
	Desc    string
}

// tuiKeyTable is every shortcut the TUI answers to. Keep it in step with the
// handlers: tui.go (screen, tab, palette and help routing), tui_fuzzy.go (the
// thread list filter), tui_input.go (composer, history and ctrl+r search), and
// tui_keys.go and tui_bubble.go (key decoding). A key listed here must do what
// it says on its screen.
var tuiKeyTable = []tuiKeyBinding{
	{tuiCtxGlobal, "ctrl+k or :", "command palette"},
	{tuiCtxGlobal, "?", "this help"},
	{tuiCtxGlobal, "ctrl+c", "quit"},
	{tuiCtxList, "↑/↓ or j/k / pgup/pgdn", "move / page"},
	{tuiCtxList, "tab / shift+tab / ←/→ / h / l", "next / previous view"},
	{tuiCtxList, "0-9", "jump to the first ten tabs"},
	{tuiCtxList, "enter", "open thread"},
	{tuiCtxList, "n", "new thread"},
	{tuiCtxList, "s", "new solo thread"},
	{tuiCtxList, "/", "filter threads"},
	{tuiCtxList, "ctrl+b", "show or hide preview (90+ columns; sidebar on a thread)"},
	{tuiCtxList, "r", "refresh"},
	{tuiCtxList, "q", "quit"},
	{tuiCtxThread, "enter", "send"},
	{tuiCtxThread, "alt+enter", "newline (ctrl+j too)"},
	{tuiCtxThread, "ctrl+g", "edit prompt in $EDITOR"},
	{tuiCtxThread, "ctrl+b", "show or hide sidebar"},
	{tuiCtxThread, "ctrl+o", "expand or collapse tool output"},
	{tuiCtxThread, "↑", "previous prompt from history"},
	{tuiCtxThread, "ctrl+r", "search prompt history (ctrl+r again: older)"},
	{tuiCtxThread, "ctrl+u / ctrl+w", "clear line / delete word"},
	{tuiCtxThread, "pgup/pgdn", "scroll transcript"},
	{tuiCtxThread, "end", "jump to newest (empty prompt)"},
	{tuiCtxThread, "tab / shift+tab", "next / previous tab"},
	{tuiCtxThread, "←/→ (empty prompt)", "next / previous tab"},
	{tuiCtxThread, "ctrl+t", "tab chooser: jump without closing the thread"},
	{tuiCtxTabs, "tab / shift+tab / h / l", "next / previous tab (files keeps h/l for its tree)"},
	{tuiCtxTabs, "0-9", "jump to the first ten tabs"},
	{tuiCtxTabs, "ctrl+t", "tab chooser: every tab with its key"},
	{tuiCtxTabs, "esc", "back to threads"},
	{tuiCtxPalette, "enter", "run the highlighted command"},
	{tuiCtxPalette, "↑/↓", "move"},
	{tuiCtxPalette, "esc", "close"},
}

// tuiHelp is the open keyboard-shortcut overlay. scroll is the first table
// line shown; the overlay clips to the terminal and scrolls to reach the rest.
type tuiHelp struct {
	scroll int
}

// tuiHelpOpens reports whether k opens the help overlay: '?' wherever it
// cannot be text. In the composer of an open thread and in a filter being
// typed, '?' is a character, so it does not open help.
func tuiHelpOpens(m *tuiModel, k tuiKey) bool {
	if k.Kind != keyRune || k.Rune != '?' || m.filtering() {
		return false
	}
	return !(m.view == tuiThreadsViewID && m.screen == tuiScreenThread && m.pane == nil)
}

// tuiHelpKey scrolls the overlay or closes it. Esc, '?' and 'q' close; every
// other key is ignored while it is open, so nothing leaks to the screen under it.
// The scroll is clamped here, so one key always moves the view, even after a
// long run of presses past the end.
func tuiHelpKey(m *tuiModel, k tuiKey, rows int) {
	h := m.help
	if h == nil {
		return
	}
	switch {
	case k.Kind == keyEsc, k.Kind == keyRune && (k.Rune == '?' || k.Rune == 'q'):
		m.help = nil
		return
	case k.Kind == keyUp, k.Kind == keyWheelUp, k.Kind == keyRune && k.Rune == 'k':
		h.scroll--
	case k.Kind == keyDown, k.Kind == keyWheelDown, k.Kind == keyRune && k.Rune == 'j':
		h.scroll++
	case k.Kind == keyPgUp:
		h.scroll -= tuiPage(rows)
	case k.Kind == keyPgDn:
		h.scroll += tuiPage(rows)
	}
	h.scroll = min(max(h.scroll, 0), max(tuiHelpLineCount()-(rows-2), 0))
}

// helpBox draws the overlay for a cols x rows body. It returns nil when the
// terminal is too small to hold one. It only reads the scroll: the window is
// clamped to the lines shown, and tuiHelpKey keeps the stored scroll in range.
func (m *tuiModel) helpBox(cols, rows int) ([]tuiRow, int) {
	width := min(64, cols-4)
	if width < 20 || rows < 4 || m.help == nil {
		return nil, 0
	}
	contentW := width - 4
	lines := m.helpLines(contentW)
	visible := min(len(lines), rows-2) // box top and bottom
	start := min(max(m.help.scroll, 0), len(lines)-visible)

	title := tuiText("Keys", tuiInk{fg: tuiColAccent, bold: true})
	var tail tuiRow
	if visible < len(lines) {
		tail = tuiText("↑/↓ scroll", tuiInk{fg: tuiColFaint})
	}
	inner := lines[start : start+visible]
	return tuiBox(width, visible+2, title, tail, inner), width
}

// tuiHelpLineCount is how many lines helpLines lays the table out to: one per
// binding, a heading per context, and a blank between contexts. It does not
// depend on the width, since every line is fitted rather than wrapped.
func tuiHelpLineCount() int {
	groups := 0
	prev := ""
	for _, b := range tuiKeyTable {
		if b.Context != prev {
			groups++
			prev = b.Context
		}
	}
	return len(tuiKeyTable) + 2*groups - 1
}

// helpLines lays the key table out as two columns, a heading per context. The
// key column is as wide as the longest key, capped so the description keeps room.
func (m *tuiModel) helpLines(contentW int) []tuiRow {
	keyW := 0
	for _, b := range tuiKeyTable {
		keyW = max(keyW, tuiText(b.Key, tuiInk{}).width())
	}
	keyW = min(keyW, contentW/2)

	var out []tuiRow
	ctx := ""
	for _, b := range tuiKeyTable {
		if b.Context != ctx {
			if ctx != "" {
				out = append(out, nil)
			}
			ctx = b.Context
			out = append(out, tuiText(ctx, tuiInk{fg: tuiColAccent, bold: true}))
		}
		key := tuiText(b.Key, tuiInk{fg: tuiColText, bold: true}).fit(keyW).padTo(keyW, tuiInk{})
		out = append(out, key.join(tuiText("  ", tuiInk{}), tuiText(b.Desc, tuiInk{fg: tuiColDim})).fit(contentW))
	}
	return out
}
