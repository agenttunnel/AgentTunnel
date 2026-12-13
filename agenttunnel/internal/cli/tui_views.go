package cli

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// tuiThreadsViewID names the built-in thread list (and the thread view it
// opens). Registered views may not use it.
const tuiThreadsViewID = ""

// tuiView is an extra top-level tab registered from its own file, so settings,
// usage, diffs and the like plug in without touching the session loop. A view
// keeps its state in m.viewState under its ID.
type tuiView struct {
	// ID is the stable key the tab bar and the palette switch to.
	ID    string
	Title string
	// Order places the tab in the bar: lower comes first, after the thread
	// list, so the tab order is deliberate instead of file-init luck.
	Order int
	// Load refreshes the view's data over the daemon. The session calls it on
	// open and on every poll tick while the view is active. It runs on the
	// session loop, so it must stay cache-only: anything slow (a forge or
	// network call) queues a background job instead.
	Load func(ctx context.Context, c cliCaller, m *tuiModel)
	// Render paints the body: any number of rows, which render fits to the
	// body height.
	Render func(m *tuiModel, cols, rows int) []tuiRow
	// Key handles keys the global layer does not own. It reports whether it
	// consumed the key; Esc, Tab, ctrl+k and q fall through to the global layer
	// when it does not.
	Key func(m *tuiModel, k tuiKey) bool
	// Hints are the footer's key hints while the view is active.
	Hints []tuiHint
	// Actions are palette commands this view contributes.
	Actions []tuiAction
}

// tuiAction is one command-palette entry. Run changes the model; work that
// needs the daemon goes through the model's flags (refresh, quit), which the
// session loop acts on.
type tuiAction struct {
	Title string
	// ID is the stable identity Recent remembers the action by. Empty means the
	// Title, which is unique for commands; thread rows set it, because two
	// threads can share a title.
	ID string
	// Hint is the key that does the same thing directly, shown dim.
	Hint string
	// Section groups the entry in an unfiltered list under a small heading.
	// Empty means "Actions".
	Section string
	// Show gates the entry on the current screen; nil means always.
	Show func(m *tuiModel) bool
	Run  func(m *tuiModel)
}

var tuiViewRegistry []tuiView

// registerTuiView adds a view to the tab bar. An empty or duplicate ID is a
// programming error and panics, the same rule Register follows.
func registerTuiView(v tuiView) {
	if v.ID == tuiThreadsViewID {
		panic("cli: tui view needs a non-empty ID other than the threads list")
	}
	if v.Render == nil {
		panic("cli: tui view " + v.ID + " has no Render")
	}
	for _, existing := range tuiViewRegistry {
		if existing.ID == v.ID {
			panic("cli: duplicate tui view " + v.ID)
		}
	}
	tuiViewRegistry = append(tuiViewRegistry, v)
}

// tuiViewByID finds a registered view.
func tuiViewByID(id string) (tuiView, bool) {
	for _, v := range tuiViewRegistry {
		if v.ID == id {
			return v, true
		}
	}
	return tuiView{}, false
}

// tuiViewOrder is the tab order: the thread list first, then registered views
// by their Order field, so the bar reads deliberately (Threads, Master, Files,
// Review, PR, Usage, Settings, Remote, …) instead of by file-init luck.
func tuiViewOrder() []string {
	views := make([]tuiView, len(tuiViewRegistry))
	copy(views, tuiViewRegistry)
	sort.SliceStable(views, func(i, j int) bool { return views[i].Order < views[j].Order })
	order := []string{tuiThreadsViewID}
	for _, v := range views {
		order = append(order, v.ID)
	}
	return order
}

// takeOpenID is the loop's deferred-open handoff: a background job asked to
// open a thread by id, usually a freshly created draft. A tab that became
// active while the job ran never hides the opener — the request switches
// back to the thread surface first.
func (m *tuiModel) takeOpenID() string {
	id := m.openID
	m.openID = ""
	if id != "" && m.view != tuiThreadsViewID {
		m.switchView(tuiThreadsViewID)
	}
	return id
}

// tabTitle is the label a tab shows for view id.
func tuiTabTitle(id string) string {
	if id == tuiThreadsViewID {
		return "Threads"
	}
	if v, ok := tuiViewByID(id); ok {
		return v.Title
	}
	return id
}

// tabBarLabels labels each tab in bar order: the active tab carries the digit
// that jumps back to it, the resting ones are title-only so the bar keeps its
// width — the chooser (ctrl+t) and the palette name every digit. The digits
// are bar positions (0 the thread list, vim's line start), so inserting a
// view shifts every later digit.
func tabBarLabels(order []string, active string) map[string]string {
	labels := make(map[string]string, len(order))
	for i, id := range order {
		labels[id] = tuiTabTitle(id)
		if id == active && i <= 9 {
			labels[id] = fmt.Sprintf("%d %s", i, labels[id])
		}
	}
	return labels
}

// switchView makes id the active tab. An open thread stays open underneath:
// its files, diff and request are tabs of the conversation, and Esc from any
// of them comes back to it with the transcript and the draft as they were.
func (m *tuiModel) switchView(id string) {
	if _, ok := tuiViewByID(id); !ok && id != tuiThreadsViewID {
		return
	}
	m.view = id
}

// cycleView moves to the next (delta 1) or previous (delta -1) tab.
func (m *tuiModel) cycleView(delta int) {
	order := tuiViewOrder()
	idx := 0
	for i, id := range order {
		if id == m.view {
			idx = i
		}
	}
	next := (idx + delta + len(order)) % len(order)
	m.switchView(order[next])
}

// viewJump switches to the tab a digit names and reports whether k was one:
// 0 the thread list (vim's line start), 1-9 the registered tabs in bar order.
// Tabs past the ninth have no digit; h/l and the palette reach them.
func (m *tuiModel) viewJump(k tuiKey) bool {
	if k.Kind != keyRune || k.Rune < '0' || k.Rune > '9' {
		return false
	}
	order := tuiViewOrder()
	if i := int(k.Rune - '0'); i < len(order) {
		m.switchView(order[i])
		return true
	}
	return false
}

// tuiPalette is the open command palette: a typed filter over the actions and
// the highlighted match. The fields after cursor cache work that only changes
// when the query, the thread list or the screen does, so a paint is a lookup.
type tuiPalette struct {
	query  []rune
	cursor int

	threadRows  []psRow
	threadActs  []tuiAction
	threadsOK   bool
	matchRows   []psRow
	matchQuery  string
	matchView   string
	matchScreen tuiScreen
	matches     []tuiAction
	matchesOK   bool
}

// identity is the key Recent stores the action under.
func (a tuiAction) identity() string {
	if a.ID != "" {
		return a.ID
	}
	return a.Title
}

// sameRows reports whether a and b are the same thread list. setList replaces
// the slice on every refresh, so a shared first element means nothing changed.
func sameRows(a, b []psRow) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

// openPalette shows the command palette over the current screen.
func (m *tuiModel) openPalette() {
	m.palette = &tuiPalette{}
}

// allActions is every palette command that applies to the current screen: the
// built-ins, each view's own actions, a "show" entry per registered view, the
// thread commands, and one "Open thread" entry per listed thread. Each section
// is contiguous, so its heading shows once in the unfiltered list.
func (m *tuiModel) allActions() []tuiAction {
	// Key 0 returns to the Threads tab and keeps an open thread under it; the
	// palette command closes the thread, so its hint names the key only where
	// the two agree. The chooser labels row 0 "Thread" in that state.
	threadsHint := "0"
	if m.screen == tuiScreenThread {
		threadsHint = ""
	}
	actions := []tuiAction{
		{Title: "Threads: show list", Section: "Threads", Hint: threadsHint, Run: func(m *tuiModel) {
			m.switchView(tuiThreadsViewID)
			if m.screen == tuiScreenThread {
				m.closeThread()
			}
		}},
		{Title: "Threads: refresh", Section: "Threads", Hint: "r", Run: func(m *tuiModel) { m.refresh = true }},
		{Title: "Help: keyboard shortcuts", Hint: "?", Run: func(m *tuiModel) { m.help = &tuiHelp{} }},
		{Title: "Quit", Hint: "q", Run: func(m *tuiModel) { m.quit = true }},
	}
	for i, id := range tuiViewOrder()[1:] {
		v, ok := tuiViewByID(id)
		if !ok {
			continue
		}
		// The hint names the digit that jumps to the view directly, so the
		// palette teaches the keys the tab bar only carries for the active
		// tab. Tabs past the ninth have no digit; the chooser (ctrl+t) does.
		hint := ""
		if i+1 <= 9 {
			hint = fmt.Sprintf("%d", i+1)
		}
		actions = append(actions, tuiAction{
			Title:   "Show " + v.Title,
			Section: "Views",
			Hint:    hint,
			Run:     func(m *tuiModel) { m.switchView(id) },
		})
	}
	// A view's own commands sit under a heading named for the view, so each
	// heading is one block in the unfiltered list.
	for _, id := range tuiViewOrder()[1:] {
		v, ok := tuiViewByID(id)
		if !ok {
			continue
		}
		for _, a := range v.Actions {
			if a.Section == "" {
				a.Section = v.Title
			}
			actions = append(actions, a)
		}
	}
	for _, a := range tuiPaletteActions() {
		a.Section = "Thread commands"
		actions = append(actions, a)
	}
	var shown []tuiAction
	for _, a := range actions {
		if a.Show == nil || a.Show(m) {
			shown = append(shown, a)
		}
	}
	return append(shown, m.threadActions()...)
}

// threadActions is one "Open thread" entry per listed thread. The entries are
// built once per thread list, not per keystroke or paint.
func (m *tuiModel) threadActions() []tuiAction {
	p := m.palette
	if p != nil && p.threadsOK && sameRows(p.threadRows, m.rows) {
		return p.threadActs
	}
	acts := make([]tuiAction, 0, len(m.rows))
	for _, t := range m.rows {
		id := t.thread.ID
		acts = append(acts, tuiAction{
			ID:      "thread:" + id,
			Title:   "Open thread: " + tuiRowName(t),
			Section: "Open thread",
			Hint:    shortThreadID(id),
			Run:     func(m *tuiModel) { m.openID = id },
		})
	}
	if p != nil {
		p.threadRows, p.threadActs, p.threadsOK = m.rows, acts, true
	}
	return acts
}

// paletteMatches is the actions the typed query fuzzy-matches, best match
// first. An empty query lists the recent actions first, then every action in
// palette order. The result is cached until the query, the thread list or the
// screen changes.
func (m *tuiModel) paletteMatches() []tuiAction {
	p := m.palette
	if p == nil {
		return nil
	}
	query := string(p.query)
	if p.matchesOK && p.matchQuery == query && p.matchView == m.view && p.matchScreen == m.screen && sameRows(p.matchRows, m.rows) {
		return p.matches
	}
	actions := m.allActions()
	var out []tuiAction
	if len(p.query) == 0 {
		out = withRecentActions(m.recent, actions)
	} else {
		titles := make([]string, len(actions))
		for i, a := range actions {
			titles[i] = a.Title + " " + a.Hint
		}
		order := tuiFuzzyOrder(query, titles)
		out = make([]tuiAction, len(order))
		for i, index := range order {
			out[i] = actions[index]
		}
	}
	p.matches, p.matchesOK = out, true
	p.matchQuery, p.matchView, p.matchScreen, p.matchRows = query, m.view, m.screen, m.rows
	return out
}

// tuiPaletteKey edits the palette: type to filter, arrows to move, Enter runs
// the highlighted action and closes the palette, Esc closes it without running.
func tuiPaletteKey(m *tuiModel, k tuiKey) {
	p := m.palette
	matches := m.paletteMatches()
	switch k.Kind {
	case keyEsc:
		m.palette = nil
	case keyEnter:
		if len(matches) == 0 {
			return
		}
		run := matches[min(p.cursor, len(matches)-1)]
		m.palette = nil
		m.rememberAction(run.identity())
		run.Run(m)
	case keyUp:
		p.cursor = max(p.cursor-1, 0)
	case keyDown:
		p.cursor = min(p.cursor+1, max(len(matches)-1, 0))
	case keyBackspace:
		if len(p.query) > 0 {
			p.query = p.query[:len(p.query)-1]
		}
		p.cursor = 0
	case keyRune:
		p.query = append(p.query, k.Rune)
		p.cursor = 0
	}
}

// tuiRecentCap is how many run commands the palette remembers for its Recent
// group.
const tuiRecentCap = 5

// tuiRecentSection heads the recently run commands at the top of an empty
// palette query.
const tuiRecentSection = "Recent"

// tuiRowName is the label a thread list row goes by: its title, else its short id.
func tuiRowName(r psRow) string {
	if r.thread.Title != "" {
		return r.thread.Title
	}
	return shortThreadID(r.thread.ID)
}

// rememberAction records a run palette command by identity, newest first,
// once, capped at tuiRecentCap.
func (m *tuiModel) rememberAction(id string) {
	recent := []string{id}
	for _, t := range m.recent {
		if t != id && len(recent) < tuiRecentCap {
			recent = append(recent, t)
		}
	}
	m.recent = recent
}

// withRecentActions moves the actions named by recent to the front, marked
// with the Recent section, and drops them from their own place. Identities
// resolve against the actions on screen now, so a remembered command that does
// not apply here is skipped, and two threads with the same title stay apart.
func withRecentActions(recent []string, actions []tuiAction) []tuiAction {
	var front, rest []tuiAction
	taken := map[string]bool{}
	for _, id := range recent {
		for _, a := range actions {
			if a.identity() == id && !taken[id] {
				a.Section = tuiRecentSection
				front = append(front, a)
				taken[id] = true
			}
		}
	}
	for _, a := range actions {
		if !taken[a.identity()] {
			rest = append(rest, a)
		}
	}
	return append(front, rest...)
}

// paletteSection is the heading an action sits under in an unfiltered list.
func paletteSection(a tuiAction) string {
	if a.Section == "" {
		return "Actions"
	}
	return a.Section
}

// paletteBox draws the palette panel for a cols x rows body. It returns nil
// when the terminal is too narrow to hold one. With an empty query the list is
// grouped: a heading wherever the section changes. A typed query drops the
// headings so the matches stay compact.
func (m *tuiModel) paletteBox(cols, rows int) ([]tuiRow, int) {
	width := min(60, cols-4)
	if width < 20 || rows < 4 {
		return nil, 0
	}
	contentW := width - 4
	matches := m.paletteMatches()
	maxItems := rows - 3 // box top and bottom, plus the query line
	p := m.palette
	p.cursor = min(p.cursor, max(len(matches)-1, 0))
	grouped := len(p.query) == 0

	// The layout is cheap: a heading, or an index into matches. Styled rows are
	// built only for the window that is shown.
	type paletteLine struct {
		heading string
		match   int // index into matches; -1 for a heading
	}
	var lines []paletteLine
	selected := 0
	section := ""
	for i, a := range matches {
		if grouped && paletteSection(a) != section {
			section = paletteSection(a)
			lines = append(lines, paletteLine{heading: section, match: -1})
		}
		if i == p.cursor {
			selected = len(lines)
		}
		lines = append(lines, paletteLine{match: i})
	}
	// The window follows the cursor line, so a heading never pushes it off.
	start := 0
	if selected >= maxItems {
		start = selected - maxItems + 1
	}
	window := lines[min(start, len(lines)):min(start+maxItems, len(lines))]

	query := tuiText("> ", tuiInk{fg: tuiColAccent, bold: true}).join(tuiText(string(p.query), tuiInk{fg: tuiColText}))
	inner := []tuiRow{query}
	for _, l := range window {
		if l.match < 0 {
			inner = append(inner, tuiText(l.heading, tuiInk{fg: tuiColFaint, bold: true}))
			continue
		}
		inner = append(inner, paletteEntryRow(matches[l.match], l.match == p.cursor, contentW))
	}
	if len(matches) == 0 {
		inner = append(inner, tuiText("no matching commands", tuiInk{fg: tuiColFaint}))
	}
	title := tuiText("Commands", tuiInk{fg: tuiColAccent, bold: true})
	return tuiBox(width, len(inner)+2, title, nil, inner), width
}

// paletteEntryRow is one command line: its title, the dim key hint at the right
// edge, and the cursor marker and wash when it is the highlighted row.
func paletteEntryRow(a tuiAction, current bool, contentW int) tuiRow {
	marker, ink := "  ", tuiInk{fg: tuiColDim}
	if current {
		marker, ink = "› ", tuiInk{fg: tuiColText, bold: true}
	}
	left := tuiText(marker, tuiInk{fg: tuiColAccent, bold: true}).join(tuiText(a.Title, ink))
	hint := tuiText(a.Hint, tuiInk{fg: tuiColFaint})
	gap := max(contentW-left.width()-hint.width(), 1)
	row := left.join(tuiText(strings.Repeat(" ", gap), ink), hint).fit(contentW).padTo(contentW, ink)
	if current {
		row = row.selected()
	}
	return row
}

// tuiPaintModal lays a box over body, centered, replacing only the columns it
// covers so the screen shows on either side of it.
func tuiPaintModal(body []tuiRow, cols int, box []tuiRow, width int) []tuiRow {
	if len(box) == 0 || len(box) > len(body) {
		return body
	}
	top := (len(body) - len(box)) / 2
	left := (cols - width) / 2
	for i, line := range box {
		row := body[top+i].padTo(cols, tuiInk{})
		before := row.cut(0, left).padTo(left, tuiInk{})
		after := row.cut(left+width, cols+width)
		body[top+i] = before.join(line, after)
	}
	return body
}
