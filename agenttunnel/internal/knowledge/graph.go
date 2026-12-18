// Package knowledge is the environment's knowledge graph: what threads learn
// about every project — raw notes, the requirements drawn from them, findings,
// decisions — kept as nodes joined by named links. It outlives any one thread,
// so a later turn in any project can build on what an earlier one found.
//
// The graph is append-only and lives in one JSONL file. Nodes and links are
// never edited in place, which keeps the file a plain log that replays to the
// same graph.
package knowledge

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Kinds a node can take. The set is closed so agents file the same thing the
// same way and the client can group by it.
const (
	KindNotes       = "notes"
	KindRequirement = "requirement"
	KindFinding     = "finding"
	KindDecision    = "decision"
	KindContext     = "context"
	// KindDesign, KindPlan and KindDeliverable are what a turn produced, filed
	// by the orchestrator when the turn ends: a design or plan thread's
	// document, and any other thread's closing report.
	KindDesign      = "design"
	KindPlan        = "plan"
	KindDeliverable = "deliverable"
)

// Kinds lists every node kind, in the order the client shows them.
var Kinds = []string{KindNotes, KindRequirement, KindFinding, KindDecision, KindDesign, KindPlan, KindDeliverable, KindContext}

// RelRelatesTo is the link name used when the caller does not give one.
const RelRelatesTo = "relates_to"

// Bounds on one node. Raw meeting notes are the largest thing filed, so the
// body limit is sized for an hour of minutes.
const (
	MaxTitle = 200
	MaxBody  = 64 << 10
	MaxRel   = 40
	// MaxSummary bounds the card text a node carries in every snapshot.
	MaxSummary = 280
)

// ErrInvalid marks a node or link the graph refuses.
var ErrInvalid = errors.New("invalid knowledge")

// Node is one fact in the graph, attributed to the thread and agent that filed it.
type Node struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	// Summary is the node's card text: a few lines drawn from the body, kept
	// with the node so the whole graph can be drawn as cards without bodies.
	Summary   string    `json:"summary,omitempty"`
	Body      string    `json:"body,omitempty"`
	ProjectID string    `json:"projectId,omitempty"`
	ThreadID  string    `json:"threadId,omitempty"`
	Author    string    `json:"author,omitempty"`
	At        time.Time `json:"at"`
}

// WithoutBody is the node without its body, cheap to send for a whole graph.
func (n Node) WithoutBody() Node {
	n.Body = ""
	return n
}

// Edge is a directed, named link: From <Rel> To, as in
// "requirement derived_from notes".
type Edge struct {
	From string    `json:"from"`
	To   string    `json:"to"`
	Rel  string    `json:"rel"`
	At   time.Time `json:"at"`
}

// record is one line of the graph file: exactly one of Node or Edge.
type record struct {
	Node *Node `json:"node,omitempty"`
	Edge *Edge `json:"edge,omitempty"`
}

// Graph is safe for concurrent use. Memory is authoritative for the process; a
// write that fails to reach disk is reported through onError, not returned.
type Graph struct {
	mu       sync.RWMutex
	nodes    map[string]Node
	order    []string
	edges    []Edge
	file     string
	torn     bool
	onError  func(error)
	onChange func()
	clock    func() time.Time
}

// Open replays the graph file at path; a missing file is an empty graph.
// Unreadable lines are skipped. A file that cannot be read at all leaves the
// graph memory-only, with the reason sent to onError.
func Open(path string, onError func(error)) *Graph {
	g := &Graph{nodes: map[string]Node{}, file: path, onError: onError, clock: time.Now}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return g
	}
	if err != nil {
		g.file = ""
		g.report(err)
		return g
	}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec record
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		switch {
		case rec.Node != nil && rec.Node.ID != "":
			g.place(*rec.Node)
		case rec.Edge != nil:
			g.edges = append(g.edges, *rec.Edge)
		}
	}
	// A torn last line must not merge with the next record.
	g.torn = len(data) > 0 && data[len(data)-1] != '\n'
	return g
}

// OnChange registers a hook run after every successful write, outside the lock.
func (g *Graph) OnChange(fn func()) {
	g.mu.Lock()
	g.onChange = fn
	g.mu.Unlock()
}

// Add files a new node and returns it with its id and time set. Links name
// existing nodes the new one points to; an unknown target refuses the whole add.
func (g *Graph) Add(n Node, links ...Edge) (Node, error) {
	n.Kind = strings.ToLower(strings.TrimSpace(n.Kind))
	n.Title = clean(n.Title)
	n.Body = strings.ToValidUTF8(strings.TrimSpace(n.Body), "�")
	if !validKind(n.Kind) {
		return Node{}, fmt.Errorf("%w: kind must be one of %s", ErrInvalid, strings.Join(Kinds, ", "))
	}
	if n.Title == "" {
		return Node{}, fmt.Errorf("%w: a title is required", ErrInvalid)
	}
	if len(n.Title) > MaxTitle {
		return Node{}, fmt.Errorf("%w: title is over %d bytes", ErrInvalid, MaxTitle)
	}
	if len(n.Body) > MaxBody {
		return Node{}, fmt.Errorf("%w: body is over %d bytes", ErrInvalid, MaxBody)
	}
	n.Summary = Summarize(n.Summary)
	if n.Summary == "" {
		n.Summary = Summarize(n.Body)
	}
	n.ID = newID()

	g.mu.Lock()
	n.At = g.clock()
	edges := make([]Edge, 0, len(links))
	for _, l := range links {
		e, err := g.edge(n.ID, l.To, l.Rel, true)
		if err != nil {
			g.mu.Unlock()
			return Node{}, err
		}
		edges = append(edges, e)
	}
	g.place(n)
	g.persist(record{Node: &n})
	for _, e := range edges {
		g.edges = append(g.edges, e)
		g.persist(record{Edge: &e})
	}
	hook := g.onChange
	g.mu.Unlock()
	if hook != nil {
		hook()
	}
	return n, nil
}

// Link joins two existing nodes. A link that already exists is not repeated.
func (g *Graph) Link(from, to, rel string) (Edge, error) {
	g.mu.Lock()
	if _, ok := g.nodes[from]; !ok {
		g.mu.Unlock()
		return Edge{}, fmt.Errorf("%w: no node %q", ErrInvalid, from)
	}
	e, err := g.edge(from, to, rel, false)
	if err != nil {
		g.mu.Unlock()
		return Edge{}, err
	}
	for _, have := range g.edges {
		if have.From == e.From && have.To == e.To && have.Rel == e.Rel {
			g.mu.Unlock()
			return have, nil
		}
	}
	g.edges = append(g.edges, e)
	g.persist(record{Edge: &e})
	hook := g.onChange
	g.mu.Unlock()
	if hook != nil {
		hook()
	}
	return e, nil
}

// edge validates one link out of from. Caller holds g.mu. fresh means from is
// the node being added, which is not in the map yet.
func (g *Graph) edge(from, to, rel string, fresh bool) (Edge, error) {
	to = strings.TrimSpace(to)
	rel = normalizeRel(rel)
	if _, ok := g.nodes[to]; !ok {
		return Edge{}, fmt.Errorf("%w: no node %q", ErrInvalid, to)
	}
	if to == from && !fresh {
		return Edge{}, fmt.Errorf("%w: a node cannot link to itself", ErrInvalid)
	}
	if len(rel) > MaxRel {
		return Edge{}, fmt.Errorf("%w: link name is over %d bytes", ErrInvalid, MaxRel)
	}
	return Edge{From: from, To: to, Rel: rel, At: g.clock()}, nil
}

// Get returns a node with every link that touches it.
func (g *Graph) Get(id string) (Node, []Edge, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	n, ok := g.nodes[id]
	if !ok {
		return Node{}, nil, false
	}
	var edges []Edge
	for _, e := range g.edges {
		if e.From == id || e.To == id {
			edges = append(edges, e)
		}
	}
	return n, edges, true
}

// Snapshot returns every node as a summary, oldest first, and every link. With
// a project id it keeps that project's nodes, the nodes filed with no project,
// and only the links between kept nodes.
func (g *Graph) Snapshot(projectID string) ([]Node, []Edge) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	nodes := make([]Node, 0, len(g.order))
	keep := map[string]bool{}
	for _, id := range g.order {
		n := g.nodes[id]
		if projectID != "" && n.ProjectID != "" && n.ProjectID != projectID {
			continue
		}
		keep[id] = true
		nodes = append(nodes, n.WithoutBody())
	}
	edges := make([]Edge, 0, len(g.edges))
	for _, e := range g.edges {
		if keep[e.From] && keep[e.To] {
			edges = append(edges, e)
		}
	}
	return nodes, edges
}

// Search returns up to limit nodes that hold at least half of query's words,
// best match first. A word counts for more the fewer nodes hold it, and more in
// a title than in a body; equal matches come newest first. Matching is
// case-insensitive.
func (g *Graph) Search(query string, limit int) []Node {
	words := strings.Fields(strings.ToLower(query))
	slices.Sort(words)
	words = slices.Compact(words)
	g.mu.RLock()
	defer g.mu.RUnlock()
	type match struct {
		id             string
		titles, bodies []bool
		score          float64
	}
	holders := make([]int, len(words))
	var matches []match
	for _, id := range slices.Backward(g.order) {
		n := g.nodes[id]
		title, body := strings.ToLower(n.Title), strings.ToLower(n.Body)
		m := match{id: id, titles: make([]bool, len(words)), bodies: make([]bool, len(words))}
		held := 0
		for i, w := range words {
			m.titles[i] = holdsWord(title, w)
			m.bodies[i] = holdsWord(body, w)
			if m.titles[i] || m.bodies[i] {
				held++
				holders[i]++
			}
		}
		if 2*held >= len(words) {
			matches = append(matches, m)
		}
	}
	for i := range matches {
		m := &matches[i]
		for w := range words {
			rarity := math.Log(1 + float64(len(g.order))/float64(max(holders[w], 1)))
			if m.titles[w] {
				m.score += 2 * rarity
			}
			if m.bodies[w] {
				m.score += rarity
			}
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return cmp.Compare(b.score, a.score) })
	out := make([]Node, 0, min(limit, len(matches)))
	for _, m := range matches[:min(limit, len(matches))] {
		out = append(out, g.nodes[m.id])
	}
	return out
}

// holdsWord reports whether text holds word. A long word may sit inside another,
// as "history" does in an identifier; one under four letters must start a word,
// or "of" would match "handoff".
func holdsWord(text, word string) bool {
	if utf8.RuneCountInString(word) >= 4 {
		return strings.Contains(text, word)
	}
	for at := 0; ; {
		i := strings.Index(text[at:], word)
		if i < 0 {
			return false
		}
		at += i
		before, _ := utf8.DecodeLastRuneInString(text[:at])
		if at == 0 || !unicode.IsLetter(before) && !unicode.IsDigit(before) {
			return true
		}
		at += len(word)
	}
}

// Neighbors returns the links touching each of ids, sorted by time.
func (g *Graph) Neighbors(ids ...string) []Edge {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	var out []Edge
	for _, e := range g.edges {
		if want[e.From] || want[e.To] {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// place adds a replayed or new node to memory. Caller holds g.mu (or owns g).
func (g *Graph) place(n Node) {
	if n.Summary == "" {
		n.Summary = Summarize(n.Body)
	}
	if _, ok := g.nodes[n.ID]; !ok {
		g.order = append(g.order, n.ID)
	}
	g.nodes[n.ID] = n
}

// persist appends one record as one write call. Caller holds g.mu.
func (g *Graph) persist(rec record) {
	if g.file == "" {
		return
	}
	line, err := json.Marshal(rec)
	if err == nil {
		err = g.appendLine(line)
	}
	if err != nil {
		g.torn = true
		g.report(err)
	}
}

func (g *Graph) appendLine(line []byte) error {
	if err := os.MkdirAll(filepath.Dir(g.file), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(g.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	out := append(line, '\n')
	if g.torn {
		out = append([]byte{'\n'}, out...)
	}
	if _, err := f.Write(out); err != nil {
		return err
	}
	g.torn = false
	return nil
}

func (g *Graph) report(err error) {
	if err != nil && g.onError != nil {
		g.onError(err)
	}
}

func validKind(kind string) bool {
	for _, k := range Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// normalizeRel turns a link name into a lower snake_case slug.
func normalizeRel(rel string) string {
	rel = strings.ToLower(strings.TrimSpace(rel))
	rel = strings.Join(strings.FieldsFunc(rel, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_'
	}), "_")
	if rel == "" {
		return RelRelatesTo
	}
	return rel
}

// Summarize draws a card's text from a markdown body: its prose with headings,
// fences, tables and markup dropped, joined into one paragraph and clipped to
// MaxSummary at a word boundary.
func Summarize(body string) string {
	var words []string
	size := 0
	fenced := false
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "|") || strings.HasPrefix(t, "<") ||
			strings.Trim(t, "-*_= ") == "" {
			continue
		}
		t = strings.TrimLeft(t, "-*+> ")
		t = strings.NewReplacer("**", "", "__", "", "`", "").Replace(t)
		for _, w := range strings.Fields(strings.ToValidUTF8(t, "�")) {
			if size+len(w)+1 > MaxSummary {
				return strings.Join(words, " ") + "…"
			}
			words = append(words, w)
			size += len(w) + 1
		}
	}
	return strings.Join(words, " ")
}

// clean makes a one-line, valid UTF-8 title.
func clean(s string) string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(s, "�")), " ")
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "kn_" + hex.EncodeToString(b[:])
}
