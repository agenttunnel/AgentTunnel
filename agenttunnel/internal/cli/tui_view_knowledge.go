package cli

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The Knowledge and Deliverables tabs, both environment-wide. Knowledge
// draws the knowledge graph grouped by kind; Enter expands a node's body and
// links under its row. Deliverables lists every thread's markdown output
// grouped by project; Enter reads one through markdown.read and shows it
// there, and o opens the thread that wrote it. n on the Knowledge tab starts a notes thread from minutes typed in
// $EDITOR.

const (
	tuiViewKnowledge    = "knowledge"
	tuiViewDeliverables = "deliverables"
)

// tuiDocWrap is the wrap width for long document text rendered as rows.
const tuiDocWrap = 200

// tuiKnowledgeOffError is the daemon's word for a knowledge graph that was
// never wired; it renders as a faint line, not an error.
const tuiKnowledgeOffError = "the knowledge graph is unavailable"

// tuiKnowledgeGraphWire mirrors transport.KnowledgeGraphView.
type tuiKnowledgeGraphWire struct {
	Kinds []string            `json:"kinds"`
	Nodes []knowledgeNodeWire `json:"nodes"`
	Edges []knowledgeEdgeWire `json:"edges"`
}

// tuiKnowledgeNodeWire mirrors knowledge.Node.
type knowledgeNodeWire struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	// Summary is the node's few-line card text; Body only travels with
	// knowledge.node.
	Summary   string `json:"summary"`
	Body      string `json:"body"`
	ProjectID string `json:"projectId"`
	ThreadID  string `json:"threadId"`
}

// tuiKnowledgeEdgeWire mirrors knowledge.Edge.
type knowledgeEdgeWire struct {
	From string `json:"from"`
	To   string `json:"to"`
	Rel  string `json:"rel"`
}

// tuiNodeDetail is one expanded node: its body and the links touching it.
type tuiNodeDetail struct {
	node  knowledgeNodeWire
	edges []knowledgeEdgeWire
}

type tuiKnowledgeState struct {
	tuiBase
	rows   []tuiRow
	nodeAt []string // parallel to rows: the node a row shows, for Enter
	detail map[string]*tuiNodeDetail
	// off is set when the daemon answers that it has no knowledge graph.
	off bool
}

// ensureDetail makes the expansion map on first use.
func (st *tuiKnowledgeState) ensureDetail() {
	if st.detail == nil {
		st.detail = map[string]*tuiNodeDetail{}
	}
}

func tuiKnowledgeOf(m *tuiModel) *tuiKnowledgeState {
	return tuiStateOf[tuiKnowledgeState](m, tuiViewKnowledge)
}

// fetchJob reads the whole graph in the background and lays the grouped rows
// out there too, with any expanded node folded back in.
func (st *tuiKnowledgeState) fetchJob() tuiJob {
	base := &st.tuiBase
	// A copy on the session loop: the job below reads the expansions while
	// Enter can add one, so it works from its own map. The entries themselves
	// are never mutated after creation.
	detail := make(map[string]*tuiNodeDetail, len(st.detail))
	for k, v := range st.detail {
		detail[k] = v
	}
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		var graph tuiKnowledgeGraphWire
		if err := c.Call(ctx, "knowledge.graph", nil, &graph); err != nil {
			if err.Error() == tuiKnowledgeOffError {
				return func(m *tuiModel) {
					st := tuiKnowledgeOf(m)
					st.off = true
					st.rows, st.nodeAt = []tuiRow{tuiFaint("the knowledge graph is not enabled on this daemon")}, []string{""}
				}
			}
			return tuiViewErrJob(base, err)
		}
		rows, nodeAt := tuiKnowledgeRows(graph, detail)
		return func(m *tuiModel) {
			st := tuiKnowledgeOf(m)
			st.off = false
			st.rows, st.nodeAt = rows, nodeAt
			st.cursor = tuiMoveCursor(st.cursor, 0, len(st.rows))
		}
	}
}

// tuiKnowledgeRows groups the nodes by kind, in the reply's kind order, and
// folds any expanded node's body and links under its row.
func tuiKnowledgeRows(graph tuiKnowledgeGraphWire, detail map[string]*tuiNodeDetail) ([]tuiRow, []string) {
	var rows []tuiRow
	var nodeAt []string
	push := func(r tuiRow, id string) {
		rows = append(rows, r)
		nodeAt = append(nodeAt, id)
	}
	if len(graph.Nodes) == 0 {
		push(tuiFaint("nothing filed yet"), "")
		return rows, nodeAt
	}
	byKind := map[string][]knowledgeNodeWire{}
	for _, n := range graph.Nodes {
		byKind[n.Kind] = append(byKind[n.Kind], n)
	}
	for _, kind := range graph.Kinds {
		nodes := byKind[kind]
		if len(nodes) == 0 {
			continue
		}
		delete(byKind, kind)
		push(tuiHeading(kind), "")
		for _, n := range nodes {
			where := ""
			if n.ProjectID != "" {
				where += "project " + n.ProjectID
			}
			if n.ThreadID != "" {
				if where != "" {
					where += ", "
				}
				where += "thread " + shortThreadID(n.ThreadID)
			}
			row := tuiText("  "+n.ID+"  ", tuiInk{fg: tuiColAccent2}).join(
				tuiText(n.Title, tuiInk{fg: tuiColText}))
			if where != "" {
				row = row.join(tuiText("  ("+where+")", tuiInk{fg: tuiColFaint}))
			}
			push(row, n.ID)
			if d, expanded := detail[n.ID]; expanded {
				// One pass for both rows and nodeAt: wrapped text can take
				// more rows than the body has lines, so padding by the line
				// count would shift everything below the expansion.
				bodyRows := wrapRows(d.node.Body, tuiDocWrap, tuiInk{fg: tuiColDim})
				rows = append(rows, bodyRows...)
				for range bodyRows {
					nodeAt = append(nodeAt, "")
				}
				for _, e := range d.edges {
					push(tuiText("    → "+e.Rel+" "+e.To, tuiInk{fg: tuiColFaint}), "")
				}
			}
		}
		push(nil, "")
	}
	return rows, nodeAt
}

func (st *tuiKnowledgeState) render(cols, rows int) []tuiRow {
	return tuiViewFrame(cols, rows, "Knowledge", st.rows, st.cursor, st.status())
}

// notes starts a notes thread: the title is optional, the minutes are typed
// in $EDITOR, and the thread it opens lands on screen.
func (st *tuiKnowledgeState) notes(m *tuiModel) {
	m.openPrompt("notes title (optional)", "", func(m *tuiModel, title string) {
		m.openEditor("the meeting minutes", "", func(m *tuiModel, saved string) {
			text := strings.TrimSpace(saved)
			if text == "" {
				m.notify("the notes are empty; nothing started")
				return
			}
			m.startJob(func(ctx context.Context, c cliCaller) func(*tuiModel) {
				var res struct {
					ThreadID string `json:"threadId"`
					NodeID   string `json:"nodeId"`
				}
				params := map[string]string{"projectId": "", "title": title, "text": text}
				if err := c.Call(ctx, "notes.start", params, &res); err != nil {
					return tuiNote("", "notes.start: "+err.Error())
				}
				return func(m *tuiModel) {
					if res.ThreadID != "" {
						m.openID = res.ThreadID
					}
					m.refresh = true
					m.notify("notes thread " + shortThreadID(res.ThreadID) + " started")
				}
			})
		})
	})
}

func (st *tuiKnowledgeState) key(m *tuiModel, k tuiKey) bool {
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
		id := st.nodeAt[st.cursor]
		if _, expanded := st.detail[id]; expanded {
			delete(st.detail, id)
			tuiReloadJob(m, &st.tuiBase, st.fetchJob())
			return true
		}
		m.startJob(func(ctx context.Context, c cliCaller) func(*tuiModel) {
			var view struct {
				Node  knowledgeNodeWire   `json:"node"`
				Edges []knowledgeEdgeWire `json:"edges"`
			}
			next := tuiNodeDetail{}
			if err := c.Call(ctx, "knowledge.node", map[string]string{"id": id}, &view); err != nil {
				return tuiViewErrJob(&st.tuiBase, err)
			}
			next.node, next.edges = view.Node, view.Edges
			return func(m *tuiModel) {
				st := tuiKnowledgeOf(m)
				if st.nodeUnder(m) != id {
					return
				}
				st.ensureDetail()
				st.detail[id] = &next
				tuiReloadJob(m, &st.tuiBase, st.fetchJob())
			}
		})
	case k.Kind == keyRune && k.Rune == 'n':
		if st.off {
			st.say("the knowledge graph is not enabled on this daemon")
			return true
		}
		st.notes(m)
	case k.Kind == keyRune && k.Rune == 'r':
		tuiReloadJob(m, &st.tuiBase, st.fetchJob())
	default:
		return false
	}
	return true
}

// nodeUnder is the node the cursor holds right now, for the fold's
// still-current check.
func (st *tuiKnowledgeState) nodeUnder(m *tuiModel) string {
	if st.cursor < 0 || st.cursor >= len(st.nodeAt) {
		return ""
	}
	return st.nodeAt[st.cursor]
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewKnowledge,
		Title: "Knowledge",
		Order: 105,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			st := tuiKnowledgeOf(m)
			st.bind(ctx, c)
			tuiLoadJob(m, &st.tuiBase, 30*time.Second, st.fetchJob())
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiKnowledgeOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiKnowledgeOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"↑/↓", "move"}, {"enter", "expand node"}, {"n", "notes thread"}, {"r", "reload"}, {"←/→", "tabs"}, {"esc", "threads"},
		},
	})
}

// tuiDeliverableRef names the deliverable a row shows.
type tuiDeliverableRef struct {
	threadID, path, name string
}

// tuiDeliverablesWire mirrors the deliverable.list reply.
type tuiDeliverablesWire struct {
	Deliverables []tuiDeliverableWire `json:"deliverables"`
}

type tuiDeliverableWire struct {
	ProjectID  string    `json:"projectId"`
	ThreadID   string    `json:"threadId"`
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

type tuiDeliverablesState struct {
	tuiBase
	rows    []tuiRow
	itemAt  []tuiDeliverableRef // parallel to rows
	reading string              // the document shown instead of the list
	// readingThread is the thread that wrote the document being read, for o.
	readingThread string
	docRows       []tuiRow
}

// openThread asks the loop to open the thread that wrote a deliverable.
func (st *tuiDeliverablesState) openThread(m *tuiModel, threadID string) {
	if threadID == "" {
		return
	}
	m.openID = threadID
}

func tuiDeliverablesOf(m *tuiModel) *tuiDeliverablesState {
	return tuiStateOf[tuiDeliverablesState](m, tuiViewDeliverables)
}

func (st *tuiDeliverablesState) fetchJob() tuiJob {
	base := &st.tuiBase
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		var list tuiDeliverablesWire
		if err := c.Call(ctx, "deliverable.list", nil, &list); err != nil {
			return tuiViewErrJob(base, err)
		}
		rows, itemAt := tuiDeliverablesRows(list.Deliverables)
		return func(m *tuiModel) {
			st := tuiDeliverablesOf(m)
			st.rows, st.itemAt = rows, itemAt
			st.cursor = tuiMoveCursor(st.cursor, 0, len(st.rows))
		}
	}
}

// tuiDeliverablesRows groups the deliverables by project.
func tuiDeliverablesRows(items []tuiDeliverableWire) ([]tuiRow, []tuiDeliverableRef) {
	var rows []tuiRow
	var itemAt []tuiDeliverableRef
	push := func(r tuiRow, ref tuiDeliverableRef) {
		rows = append(rows, r)
		itemAt = append(itemAt, ref)
	}
	if len(items) == 0 {
		push(tuiFaint("no deliverables yet: agents file them as they finish turns"), tuiDeliverableRef{})
		return rows, itemAt
	}
	project := ""
	now := time.Now()
	for _, item := range items {
		if item.ProjectID != project {
			project = item.ProjectID
			label := project
			if label == "" {
				label = "no project"
			}
			push(tuiHeading(label), tuiDeliverableRef{})
		}
		row := tuiText("  "+item.Name+"  ", tuiInk{fg: tuiColText}).
			join(tuiText(sizeLabel(item.Size), tuiInk{fg: tuiColFaint}), tuiText("  ", tuiInk{}),
				tuiText(shortThreadID(item.ThreadID), tuiInk{fg: tuiColAccent2}), tuiText("  ", tuiInk{}),
				tuiText(relativeAgo(item.ModifiedAt, now), tuiInk{fg: tuiColFaint}))
		push(row, tuiDeliverableRef{threadID: item.ThreadID, path: item.Path, name: item.Name})
	}
	return rows, itemAt
}

// sizeLabel words a file size for the list.
func sizeLabel(size int64) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1fkB", float64(size)/(1<<10))
	default:
		return fmt.Sprintf("%dB", size)
	}
}

func (st *tuiDeliverablesState) render(cols, rows int) []tuiRow {
	if st.reading != "" {
		title := "Deliverable · " + st.reading
		return tuiViewFrame(cols, rows, title, st.docRows, st.cursor, st.status())
	}
	return tuiViewFrame(cols, rows, "Deliverables", st.rows, st.cursor, st.status())
}

func (st *tuiDeliverablesState) key(m *tuiModel, k tuiKey) bool {
	st.touch(k)
	if st.reading != "" {
		switch {
		case k.Kind == keyEsc:
			st.reading, st.readingThread, st.docRows, st.cursor = "", "", nil, 0
			return true
		case k.Kind == keyRune && k.Rune == 'o':
			st.openThread(m, st.readingThread)
			return true
		case tuiNav(k, 10) != 0:
			st.cursor = tuiMoveCursor(st.cursor, tuiNav(k, 10), len(st.docRows))
			return true
		}
		return true
	}
	if step := tuiNav(k, 10); step != 0 {
		st.cursor = tuiMoveCursor(st.cursor, step, len(st.rows))
		return true
	}
	switch {
	case k.Kind == keyEnter:
		if st.cursor < 0 || st.cursor >= len(st.itemAt) || st.itemAt[st.cursor].threadID == "" {
			return true
		}
		item := st.itemAt[st.cursor]
		m.startJob(func(ctx context.Context, c cliCaller) func(*tuiModel) {
			var doc struct {
				Path string `json:"path"`
				Size int64  `json:"size"`
				Text string `json:"text"`
			}
			if err := c.Call(ctx, "markdown.read", map[string]string{"threadId": item.threadID, "path": item.path}, &doc); err != nil {
				return tuiViewErrJob(&st.tuiBase, err)
			}
			docRows := wrapRows(doc.Text, tuiDocWrap, tuiInk{fg: tuiColText})
			return func(m *tuiModel) {
				st := tuiDeliverablesOf(m)
				if st.cursor >= len(st.itemAt) || st.itemAt[st.cursor] != item {
					return
				}
				st.docRows, st.cursor, st.reading, st.readingThread = docRows, 0, item.name, item.threadID
			}
		})
	case k.Kind == keyRune && k.Rune == 'o':
		if st.cursor >= 0 && st.cursor < len(st.itemAt) {
			st.openThread(m, st.itemAt[st.cursor].threadID)
		}
	case k.Kind == keyRune && k.Rune == 'r':
		tuiReloadJob(m, &st.tuiBase, st.fetchJob())
	default:
		return false
	}
	return true
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewDeliverables,
		Title: "Deliverables",
		Order: 110,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			st := tuiDeliverablesOf(m)
			st.bind(ctx, c)
			tuiLoadJob(m, &st.tuiBase, 30*time.Second, st.fetchJob())
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiDeliverablesOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiDeliverablesOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"↑/↓", "move"}, {"enter", "read"}, {"o", "open thread"}, {"esc", "back"}, {"r", "reload"}, {"←/→", "tabs"},
		},
	})
}
