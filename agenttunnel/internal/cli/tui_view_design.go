package cli

import (
	"context"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// The Design tab: the focused thread's design or plan, read from its shared
// context. Mermaid is the source of truth on every surface, so the TUI edits
// it as text and shows each ```mermaid fence as a card — an accent heading
// over the diagram source — with the prose between cards dimmed. Ctrl+G
// opens the whole text in $EDITOR; what is saved goes back through
// design.save or plan.save, so the daemon still owns the mid-turn refusal.

const tuiViewDesign = "design"

// tuiDesignWire is the slice of thread.get the design reads: the runtimes
// that make the thread a design or plan one, and the shared context the
// design or plan text lives under.
type tuiDesignWire struct {
	DesignRuntime *contracts.LeadRuntime  `json:"designRuntime"`
	PlanRuntimes  []contracts.LeadRuntime `json:"planRuntimes"`
	Shared        map[string]string       `json:"shared"`
}

type tuiDesignState struct {
	tuiBase
	threadID string
	title    string
	// mode is "design", "plan", or "" — which shared key the text is read
	// from and which save RPC an edit goes through.
	mode string
	text string
	rows []tuiRow
}

func tuiDesignOf(m *tuiModel) *tuiDesignState {
	return tuiStateOf[tuiDesignState](m, tuiViewDesign)
}

// fetchJob reads the thread's state in the background and lays the card rows
// out there too, so each paint only windows them. The fold drops the result
// if the focus moved to another thread meanwhile.
func (st *tuiDesignState) fetchJob() tuiJob {
	id := st.threadID
	base := &st.tuiBase
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		if id == "" {
			return func(m *tuiModel) {
				st := tuiDesignOf(m)
				if st.threadID != "" {
					return
				}
				st.mode, st.text, st.rows = "", "", nil
			}
		}
		var wire tuiDesignWire
		if err := c.Call(ctx, "thread.get", map[string]string{"threadId": id}, &wire); err != nil {
			return tuiViewErrJob(base, err)
		}
		mode, text := "", ""
		switch {
		case wire.DesignRuntime != nil:
			mode, text = "design", wire.Shared["design"]
		case len(wire.PlanRuntimes) > 0:
			mode, text = "plan", wire.Shared["plan"]
		}
		rows := tuiDesignRows(mode, text)
		return func(m *tuiModel) {
			st := tuiDesignOf(m)
			if st.threadID != id {
				return
			}
			st.mode, st.text, st.rows = mode, text, rows
			st.cursor = tuiMoveCursor(st.cursor, 0, len(st.rows))
		}
	}
}

// tuiDesignSection is one stretch of a design or plan: the prose between the
// fences, or one mermaid diagram.
type tuiDesignSection struct {
	heading string
	mermaid bool
	text    string
}

// tuiSplitDesign cuts a design or plan into prose and diagram sections. A
// fence that is still open — a streaming reply — closes as a card too, so
// the diagram reads as it arrives.
func tuiSplitDesign(text string) []tuiDesignSection {
	var sections []tuiDesignSection
	var prose, fence []string
	inFence := false
	flushProse := func() {
		if trimmed := strings.TrimSpace(strings.Join(prose, "\n")); trimmed != "" {
			sections = append(sections, tuiDesignSection{text: trimmed})
		}
		prose = nil
	}
	for _, raw := range strings.Split(text, "\n") {
		if !inFence && strings.HasPrefix(strings.TrimSpace(raw), "```mermaid") {
			flushProse()
			inFence, fence = true, nil
			continue
		}
		if inFence && strings.TrimSpace(raw) == "```" {
			inFence = false
			sections = append(sections, tuiDesignSection{
				heading: tuiFenceHeading(fence), mermaid: true, text: strings.Join(fence, "\n"),
			})
			continue
		}
		if inFence {
			fence = append(fence, raw)
			continue
		}
		prose = append(prose, raw)
	}
	if inFence {
		sections = append(sections, tuiDesignSection{
			heading: tuiFenceHeading(fence), mermaid: true, text: strings.Join(fence, "\n"),
		})
	}
	flushProse()
	return sections
}

// tuiFenceHeading is the card's title: the diagram's first line, which names
// its kind ("flowchart LR", "sequenceDiagram", …).
func tuiFenceHeading(lines []string) string {
	for _, l := range lines {
		if trimmed := strings.TrimSpace(l); trimmed != "" {
			return trimmed
		}
	}
	return "diagram"
}

// tuiDesignRows renders the design or plan as cards: each mermaid fence an
// accent heading over its source, the prose between dimmed.
func tuiDesignRows(mode, text string) []tuiRow {
	switch {
	case mode == "":
		return []tuiRow{tuiFaint("this thread has no design or plan: start one with /design or /plan")}
	case strings.TrimSpace(text) == "":
		return []tuiRow{tuiFaint("nothing agreed yet: run a turn, or press g to write it by hand")}
	}
	var rows []tuiRow
	for _, section := range tuiSplitDesign(text) {
		if section.mermaid {
			rows = append(rows, tuiText("◆ "+section.heading, tuiInk{fg: tuiColAccent, bold: true}))
			rows = append(rows, wrapRows(section.text, 200, tuiInk{fg: tuiColText})...)
			rows = append(rows, nil)
			continue
		}
		rows = append(rows, wrapRows(section.text, 200, tuiInk{fg: tuiColDim})...)
		rows = append(rows, nil)
	}
	return rows[:len(rows)-1]
}

func (st *tuiDesignState) render(cols, rows int) []tuiRow {
	status := st.status()
	title := "Design"
	if st.mode == "plan" {
		title = "Plan"
	}
	if st.threadID != "" && st.title != "" {
		title += " · " + st.title
	}
	lines := st.rows
	if st.mode == "" {
		lines = []tuiRow{tuiFaint("select a thread in the list, then start a design with /design")}
	}
	return tuiViewFrame(cols, rows, title, lines, st.cursor, status)
}

func (st *tuiDesignState) key(m *tuiModel, k tuiKey) bool {
	st.touch(k)
	if step := tuiNav(k, 10); step != 0 {
		st.cursor = tuiMoveCursor(st.cursor, step, len(st.rows))
		return true
	}
	switch {
	case k.Kind == keyEditor || (k.Kind == keyRune && k.Rune == 'g'):
		if st.threadID == "" || st.mode == "" {
			st.say("no design or plan to edit on this thread")
			return true
		}
		threadID, mode, text := st.threadID, st.mode, st.text
		m.openEditor("the "+mode, text, func(m *tuiModel, saved string) {
			m.startJob(tuiDesignSaveJob(threadID, mode, saved))
		})
	case k.Kind == keyRune && k.Rune == 'r':
		tuiReloadJob(m, &st.tuiBase, st.fetchJob())
	default:
		return false
	}
	return true
}

// tuiDesignSaveJob writes an edited design or plan back through the matching
// save RPC. The daemon's mid-turn refusal — "the designer is revising" —
// lands on the view's status row, and a save reloads the card view.
func tuiDesignSaveJob(threadID, mode, text string) tuiJob {
	method, field := "design.save", "design"
	if mode == "plan" {
		method, field = "plan.save", "plan"
	}
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		err := c.Call(ctx, method, map[string]string{"threadId": threadID, field: text}, nil)
		return func(m *tuiModel) {
			st := tuiDesignOf(m)
			if st.threadID != threadID {
				return
			}
			if err != nil {
				st.setErr(err)
				return
			}
			st.say("saved " + mode)
			st.mu.Lock()
			st.gate.force = true
			st.mu.Unlock()
		}
	}
}

// bind points the view at the focused thread. Moving the list cursor to
// another thread reloads the design for it.
func (st *tuiDesignState) focus(m *tuiModel) {
	id, title := "", ""
	if row, ok := m.focusRow(); ok {
		id, title = row.thread.ID, row.thread.Title
	}
	if id != st.threadID {
		st.threadID, st.title = id, title
		st.mode, st.text, st.rows, st.cursor = "", "", nil, 0
		st.mu.Lock()
		st.gate.force = true
		st.mu.Unlock()
	}
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewDesign,
		Title: "Design",
		Order: 25,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			st := tuiDesignOf(m)
			st.bind(ctx, c)
			st.focus(m)
			tuiLoadJob(m, &st.tuiBase, 5*time.Second, st.fetchJob())
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiDesignOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiDesignOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"↑/↓", "move"}, {"g", "edit in $EDITOR"}, {"r", "reload"}, {"←/→", "tabs"}, {"esc", "threads"},
		},
	})
}
