package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// The Graph tab: the focused thread's agents as the spawn tree they form —
// each node a name and status line with its runtime and task underneath,
// waits between dependencies, and the peer mailbox arcs listed below. The
// roster refreshes on the poll cadence; the mailbox snapshot is read only
// when a graph-relevant event bumped the thread's seq (a 30s fallback while
// the tab is open), so output-only streaming never hammers thread.get.

const tuiViewGraph = "graph"

// tuiGraphSnapshotTTL is the mailbox snapshot's fallback read while the tab
// is open.
const tuiGraphSnapshotTTL = 30 * time.Second

// tuiGraphAgent is one agents.list agent as the tree needs it.
type tuiGraphAgent struct {
	ID        string                `json:"id"`
	Parent    string                `json:"parentAgentId"`
	Role      string                `json:"role"`
	Status    contracts.AgentStatus `json:"status"`
	Harness   string                `json:"harness"`
	Model     string                `json:"model"`
	Task      string                `json:"task"`
	DependsOn []string              `json:"dependsOn"`
	StartedAt time.Time             `json:"startedAt"`
}

// tuiGraphRosterEntry mirrors one agents.list row.
type tuiGraphRosterEntry struct {
	Agent tuiGraphAgent `json:"agent"`
}

// tuiGraphSnapshotWire is the slice of thread.get the graph reads: the
// mailbox arcs.
type tuiGraphSnapshotWire struct {
	Mailbox []tuiMailboxRow `json:"mailbox"`
}

// tuiGraphArc is one peer-to-peer mailbox edge: how many messages, and the
// newest one's body.
type tuiGraphArc struct {
	from, to string
	count    int
	last     string
}

type tuiGraphState struct {
	tuiBase
	threadID string
	title    string
	roster   []tuiGraphRosterEntry
	// nodeAt is parallel to rows: the agent a row shows, for Enter.
	rows    []tuiRow
	nodeAt  []string
	mailbox []tuiMailboxRow
	arcs    []tuiGraphArc

	// snapGate is the mailbox snapshot's own bookkeeping so the roster's
	// cadence and the seq-driven read never block each other. All of it is
	// touched only on the session loop.
	snapGate struct {
		loaded   bool
		at       time.Time
		seq      uint64
		force    bool
		threadID string
	}
}

func tuiGraphOf(m *tuiModel) *tuiGraphState {
	return tuiStateOf[tuiGraphState](m, tuiViewGraph)
}

// snapshotDue reports whether the mailbox snapshot is worth a read: the focus
// changed, a graph-relevant event bumped the seq, a reload was asked for, or
// the fallback elapsed. Output events never move the seq.
func (st *tuiGraphState) snapshotDue(m *tuiModel) bool {
	g := &st.snapGate
	return g.force || g.threadID != st.threadID || !g.loaded ||
		m.threadEventSeq[st.threadID] != g.seq || time.Since(g.at) >= tuiGraphSnapshotTTL
}

// load refreshes the roster every poll tick and the mailbox snapshot only
// when due. Both queue background jobs; the load itself stays cache-only.
func (st *tuiGraphState) load(ctx context.Context, c cliCaller, m *tuiModel) {
	st.bind(ctx, c)
	st.focus(m)
	tuiLoadJob(m, &st.tuiBase, 2*time.Second, st.rosterJob())
	if st.snapshotDue(m) {
		st.reloadSnapshot(m)
	}
}

// reloadSnapshot queues the mailbox snapshot read now. The thread id is
// captured here, on the session loop — a job never reads the model back, so
// it cannot race a focus change. The fold stamps the seq it was read at; if
// the seq moves again mid-flight the next due check simply reads again.
func (st *tuiGraphState) reloadSnapshot(m *tuiModel) {
	threadID := st.threadID
	seq := m.threadEventSeq[threadID]
	m.startJob(func(ctx context.Context, c cliCaller) func(*tuiModel) {
		var snapshot tuiGraphSnapshotWire
		if err := c.Call(ctx, "thread.get", map[string]string{"threadId": threadID}, &snapshot); err != nil {
			return tuiViewErrJob(&st.tuiBase, err)
		}
		arcs := tuiGraphArcs(snapshot.Mailbox)
		return func(m *tuiModel) {
			g := tuiGraphOf(m)
			if g.threadID != threadID {
				return
			}
			g.mailbox, g.arcs = snapshot.Mailbox, arcs
			g.refreshRows()
			g.snapGate.loaded, g.snapGate.at, g.snapGate.seq = true, time.Now(), seq
			g.snapGate.force, g.snapGate.threadID = false, threadID
		}
	})
}

// rosterJob reads the thread's agents and lays the tree rows out.
func (st *tuiGraphState) rosterJob() tuiJob {
	threadID := st.threadID
	base := &st.tuiBase
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		if threadID == "" {
			return func(m *tuiModel) {
				st := tuiGraphOf(m)
				if st.threadID != "" {
					return
				}
				st.roster, st.rows, st.nodeAt, st.mailbox, st.arcs = nil, nil, nil, nil, nil
			}
		}
		var entries []tuiGraphRosterEntry
		if err := c.Call(ctx, "agents.list", map[string]string{"threadId": threadID}, &entries); err != nil {
			return tuiViewErrJob(base, err)
		}
		return func(m *tuiModel) {
			st := tuiGraphOf(m)
			if st.threadID != threadID {
				return
			}
			st.roster = entries
			st.refreshRows()
		}
	}
}

// refreshRows relays the tree and arcs rows from the roster and the mailbox.
// It runs on the session loop, where both are safe to read.
func (st *tuiGraphState) refreshRows() {
	rows, nodeAt := tuiGraphTreeRows(st.roster)
	mailRows, mailNodeAt := tuiGraphMailboxRows(st.arcs)
	st.rows, st.nodeAt = append(rows, mailRows...), append(nodeAt, mailNodeAt...)
	st.cursor = tuiMoveCursor(st.cursor, 0, len(st.rows))
}

// tuiGraphTreeRows lays the spawn tree: each node a two-line box — the name
// in the status tint, then its runtime and truncated task — with the waits
// between dependencies underneath.
func tuiGraphTreeRows(entries []tuiGraphRosterEntry) ([]tuiRow, []string) {
	byID := make(map[string]*tuiGraphAgent, len(entries))
	children := map[string][]*tuiGraphAgent{}
	var roots []*tuiGraphAgent
	for i := range entries {
		agent := &entries[i].Agent
		byID[agent.ID] = agent
	}
	for i := range entries {
		agent := &entries[i].Agent
		if agent.Parent != "" {
			if _, known := byID[agent.Parent]; known {
				children[agent.Parent] = append(children[agent.Parent], agent)
				continue
			}
		}
		roots = append(roots, agent)
	}
	var rows []tuiRow
	var nodeAt []string
	push := func(r tuiRow, id string) {
		rows = append(rows, r)
		nodeAt = append(nodeAt, id)
	}
	var walk func(agent *tuiGraphAgent, indent, prefix string)
	walk = func(agent *tuiGraphAgent, indent, prefix string) {
		push(tuiText(indent+prefix+"● "+agent.ID+"  ", tuiInk{fg: tuiColText, bold: true}).
			join(tuiText(string(agent.Status), tuiStatusInk(string(agent.Status)))), agent.ID)
		meta := indent + "  " + agent.Role
		if agent.Harness != "" {
			meta += " · " + agent.Harness
			if agent.Model != "" {
				meta += "/" + agent.Model
			}
		}
		push(tuiText(meta, tuiInk{fg: tuiColDim}), "")
		if task := strings.TrimSpace(agent.Task); task != "" {
			push(tuiText(indent+"    "+truncateText(task, 72), tuiInk{fg: tuiColFaint}), "")
		}
		if len(agent.DependsOn) > 0 {
			push(tuiText(indent+"    ⇢ waits on "+strings.Join(agent.DependsOn, ", "), tuiInk{fg: tuiColWarn}), "")
		}
		kids := children[agent.ID]
		for i, kid := range kids {
			branch, next := "└ ", indent+"    "
			if i < len(kids)-1 {
				branch, next = "├ ", indent+"│   "
			}
			walk(kid, next, branch)
		}
	}
	for _, agent := range roots {
		walk(agent, "", "")
	}
	if len(rows) > 0 {
		push(nil, "")
	}
	return rows, nodeAt
}

// tuiGraphMailboxRows lists the peer mailbox arcs: who sent whom how many,
// with the newest body clipped.
func tuiGraphMailboxRows(arcs []tuiGraphArc) ([]tuiRow, []string) {
	rows := []tuiRow{tuiHeading("Mailbox")}
	nodeAt := []string{""}
	if len(arcs) == 0 {
		rows = append(rows, tuiFaint("  no peer messages yet"))
		nodeAt = append(nodeAt, "")
		return rows, nodeAt
	}

	for _, arc := range arcs {
		rows = append(rows, tuiText("  "+arc.from+" → "+arc.to+"  ", tuiInk{fg: tuiColAccent2}).
			join(tuiText(fmt.Sprintf("(%d)  ", arc.count), tuiInk{fg: tuiColDim}),
				tuiText(truncateText(firstLine(arc.last), 48), tuiInk{fg: tuiColFaint})))
		nodeAt = append(nodeAt, "")
	}
	return rows, nodeAt
}

// tuiGraphArcs folds the mailbox rows into from→to edges with counts.
func tuiGraphArcs(mailbox []tuiMailboxRow) []tuiGraphArc {
	order := []string{}
	byPair := map[string]*tuiGraphArc{}
	for _, msg := range mailbox {
		key := msg.From + "\x00" + msg.To
		arc, ok := byPair[key]
		if !ok {
			arc = &tuiGraphArc{from: msg.From, to: msg.To}
			byPair[key] = arc
			order = append(order, key)
		}
		arc.count++
		arc.last = msg.Body
	}
	out := make([]tuiGraphArc, 0, len(order))
	for _, key := range order {
		out = append(out, *byPair[key])
	}
	return out
}

func (st *tuiGraphState) render(cols, rows int) []tuiRow {
	status := st.status()
	if st.threadID == "" {
		return tuiViewFrame(cols, rows, "Graph", []tuiRow{tuiFaint("select a thread in the list to read its agent graph")}, -1, status)
	}
	title := "Graph"
	if st.title != "" {
		title += " · " + st.title
	}
	return tuiViewFrame(cols, rows, title, st.rows, st.cursor, status)
}

func (st *tuiGraphState) key(m *tuiModel, k tuiKey) bool {
	st.touch(k)
	if step := tuiNav(k, 10); step != 0 {
		st.cursor = tuiMoveCursor(st.cursor, step, len(st.rows))
		return true
	}
	switch {
	case k.Kind == keyEnter:
		if st.cursor < 0 || st.cursor >= len(st.nodeAt) || st.nodeAt[st.cursor] == "" {
			return true
		}
		agent := st.nodeAt[st.cursor]
		var theirs []tuiMailboxRow
		for _, msg := range st.mailbox {
			if msg.From == agent || msg.To == agent {
				theirs = append(theirs, msg)
			}
		}
		m.openPane("agent "+agent, mailboxLines(theirs), true)
	case k.Kind == keyRune && k.Rune == 'r':
		st.snapGate.force = true
		tuiReloadJob(m, &st.tuiBase, st.rosterJob())
		st.reloadSnapshot(m)
	default:
		return false
	}
	return true
}

// bind points the view at the focused thread. Moving the list cursor to
// another thread reloads the graph for it.
func (st *tuiGraphState) focus(m *tuiModel) {
	id, title := "", ""
	if row, ok := m.focusRow(); ok {
		id, title = row.thread.ID, row.thread.Title
	}
	if id != st.threadID {
		st.threadID, st.title = id, title
		st.roster, st.rows, st.nodeAt = nil, nil, nil
		st.mailbox, st.arcs, st.cursor = nil, nil, 0
		st.snapGate.loaded, st.snapGate.force, st.snapGate.threadID = false, true, id
		st.mu.Lock()
		st.gate.force = true
		st.mu.Unlock()
	}
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewGraph,
		Title: "Graph",
		Order: 35,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			tuiGraphOf(m).load(ctx, c, m)
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiGraphOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiGraphOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"↑/↓", "move"}, {"enter", "agent mailbox"}, {"r", "reload"}, {"←/→", "tabs"}, {"esc", "threads"},
		},
	})
}
