package contextstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Entry is one value in the shared notebook, attributed to its author.
type Entry struct {
	Author string    `json:"author"`
	Value  string    `json:"value"`
	At     time.Time `json:"at"`
}

// Notebook is bounded shared memory for a workflow run: the orchestrator and its
// subagents read and write named keys so each agent can see what the others did.
//
// A notebook opened from a NotebookStore also mirrors each write to its file.
// The memory write and the file write happen under the same lock, so file order
// always matches memory order.
type Notebook struct {
	mu      sync.RWMutex
	entries map[string][]Entry
	order   []string
	clock   func() time.Time

	// file is the thread's JSONL mirror; empty means memory only.
	file    string
	onError func(error)
	// torn is set after a failed write; the next write starts a new line so a
	// partial record cannot merge with it.
	torn bool
	// removed is set once the thread is deleted: later writes must not
	// recreate its file.
	removed bool
}

// NewNotebook returns an empty, memory-only notebook.
func NewNotebook() *Notebook {
	return &Notebook{entries: map[string][]Entry{}, clock: time.Now}
}

// Set replaces a key's entries with a single value (typically the orchestrator).
func (n *Notebook) Set(key, value, author string) {
	key, value, author = clean(key), clean(value), clean(author)
	n.mu.Lock()
	defer n.mu.Unlock()
	e := Entry{Author: author, Value: value, At: n.clock()}
	n.place(key, e, true)
	n.persist(opSet, key, e)
}

// SetAt is Set for a value that describes the notebook as it was at a given
// time: the curated summary is stored under the time of the last entry it read.
func (n *Notebook) SetAt(key, value, author string, at time.Time) {
	key, value, author = clean(key), clean(value), clean(author)
	n.mu.Lock()
	defer n.mu.Unlock()
	e := Entry{Author: author, Value: value, At: at}
	n.place(key, e, true)
	n.persist(opSet, key, e)
}

// Append adds a value to a key without replacing existing entries (subagents).
func (n *Notebook) Append(key, value, author string) {
	key, value, author = clean(key), clean(value), clean(author)
	n.mu.Lock()
	defer n.mu.Unlock()
	e := Entry{Author: author, Value: value, At: n.clock()}
	n.place(key, e, false)
	n.persist(opAppend, key, e)
}

// UserAuthor attributes entries a person edits in the notebook.
const UserAuthor = "user"

// ErrNoEntry reports a key with no entry at that index.
var ErrNoEntry = errors.New("notebook entry not found")

// Edit replaces one entry's value and restamps it as written by author now,
// except the curated summary, whose time says which entries it covers. The
// thread file is rewritten from memory, so the superseded value is not kept.
func (n *Notebook) Edit(key string, index int, value, author string) error {
	value, author = clean(value), clean(author)
	n.mu.Lock()
	defer n.mu.Unlock()
	entries := n.entries[key]
	if index < 0 || index >= len(entries) {
		return ErrNoEntry
	}
	prev := entries[index]
	at := n.clock()
	if key == ContextKey {
		at = prev.At
	}
	entries[index] = Entry{Author: author, Value: value, At: at}
	if err := n.rewrite(); err != nil {
		entries[index] = prev
		return err
	}
	return nil
}

// Remove drops one entry. A key left with no entries leaves Keys as well.
func (n *Notebook) Remove(key string, index int) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	entries := n.entries[key]
	if index < 0 || index >= len(entries) {
		return ErrNoEntry
	}
	order := n.order
	n.entries[key] = append(append([]Entry(nil), entries[:index]...), entries[index+1:]...)
	if len(n.entries[key]) == 0 {
		delete(n.entries, key)
		n.order = slices.DeleteFunc(slices.Clone(n.order), func(k string) bool { return k == key })
	}
	if err := n.rewrite(); err != nil {
		n.entries[key] = entries
		n.order = order
		return err
	}
	return nil
}

// rewrite mirrors an edit to the thread file by rewriting it from memory. The
// caller holds n.mu and reverts its memory change when rewrite fails.
func (n *Notebook) rewrite() error {
	if n.file == "" || n.removed {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(n.file), 0o755); err != nil {
		return err
	}
	if err := n.compact(); err != nil {
		return err
	}
	n.torn = false
	return nil
}

// clean replaces invalid UTF-8 before the write. json.Marshal would substitute
// U+FFFD only on disk, so memory and a reload would disagree.
func clean(s string) string {
	return strings.ToValidUTF8(s, "�")
}

// Discard stops disk writes for a deleted thread's notebook. A turn still
// holding the notebook can keep writing in memory, but cannot recreate the file.
func (n *Notebook) Discard() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.removed = true
}

// place applies one write to memory. Caller holds n.mu.
func (n *Notebook) place(key string, e Entry, replace bool) {
	if _, ok := n.entries[key]; !ok {
		n.order = append(n.order, key)
	}
	if replace {
		n.entries[key] = []Entry{e}
		return
	}
	n.entries[key] = append(n.entries[key], e)
}

// persist mirrors one write to the thread file. Caller holds n.mu. A failed
// write is reported, never returned: the turn that wrote the note keeps going,
// and memory stays authoritative for this process.
func (n *Notebook) persist(op, key string, e Entry) {
	if n.file == "" || n.removed {
		return
	}
	line, err := json.Marshal(record{Op: op, Key: key, Author: e.Author, Value: e.Value, At: e.At})
	if err == nil {
		err = n.appendLine(line)
	}
	if err != nil {
		n.torn = true
		n.report(err)
	}
}

// appendLine writes one record as one write call. After a failure it leads with
// a newline, which ends any partial record the failure left behind; the blank
// line is skipped on load.
func (n *Notebook) appendLine(line []byte) error {
	if err := os.MkdirAll(filepath.Dir(n.file), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(n.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	out := append(line, '\n')
	if n.torn {
		out = append([]byte{'\n'}, out...)
	}
	if _, err := f.Write(out); err != nil {
		return err
	}
	n.torn = false
	return nil
}

// report surfaces a persistence failure through the owner's hook, if any.
func (n *Notebook) report(err error) {
	if err != nil && n.onError != nil {
		n.onError(err)
	}
}

// Get returns the entries for a key.
func (n *Notebook) Get(key string) []Entry {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return append([]Entry(nil), n.entries[key]...)
}

// Keys returns keys in first-write order.
func (n *Notebook) Keys() []string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return append([]string(nil), n.order...)
}

// Snapshot returns a deep copy of all entries, for persistence.
func (n *Notebook) Snapshot() map[string][]Entry {
	n.mu.RLock()
	defer n.mu.RUnlock()
	out := make(map[string][]Entry, len(n.entries))
	for k, v := range n.entries {
		out[k] = append([]Entry(nil), v...)
	}
	return out
}

// Render bounds. A prompt carries the whole notebook, once per agent, so an
// unbounded one costs every agent in the thread. One entry is clipped to its
// head and tail, and when the entries together exceed the budget the oldest
// drop; the curated context key never does.
const (
	renderEntryBytes  = 8192
	renderBudgetBytes = 32768
	// ContextKey is the key the context manager curates into.
	ContextKey = "context"
)

// ClipMiddle keeps a quarter of max from the head of s and the rest from the
// tail, with a marker between. An agent's verdict is usually its last line, so
// the tail matters as much as the opening.
func ClipMiddle(s string, max int) string {
	if len(s) <= max {
		return s
	}
	head, tailAt := max/4, len(s)-(max-max/4)
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	for tailAt < len(s) && !utf8.RuneStart(s[tailAt]) {
		tailAt++
	}
	return fmt.Sprintf("%s\n[… %d bytes clipped …]\n%s", s[:head], tailAt-head, s[tailAt:])
}

// Render produces a markdown block for prompt injection. With no keys, every key
// is rendered in insertion order. The block is bounded by renderBudgetBytes.
func (n *Notebook) Render(keys ...string) string {
	return n.RenderWith(RenderOptions{Keys: keys})
}

// RenderOptions says what a rendering holds. The zero value is every key.
type RenderOptions struct {
	Keys []string
	// Always names keys the budget never drops. They share it evenly, so many
	// of them are clipped shorter rather than left out.
	Always []string
	// Fold reports the keys whose entries the curated summary replaces: those
	// no newer than the summary are left out, unless they are in Always.
	Fold func(key string) bool
}

// RenderWith is Render under options.
func (n *Notebook) RenderWith(opts RenderOptions) string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	selected := opts.Keys
	if len(selected) == 0 {
		selected = n.order
	}
	type line struct {
		key  string
		at   time.Time
		text string
		keep bool
	}
	var curated time.Time
	if entries := n.entries[ContextKey]; len(entries) > 0 && opts.Fold != nil {
		curated = entries[len(entries)-1].At
	}
	folded := 0
	perKey := make(map[string][]*line, len(selected))
	var newest []*line
	for _, k := range selected {
		always := slices.Contains(opts.Always, k)
		limit := renderEntryBytes
		if always {
			limit = min(limit, renderBudgetBytes/len(opts.Always))
		}
		for _, e := range n.entries[k] {
			if !always && !curated.IsZero() && k != ContextKey && opts.Fold(k) && !e.At.After(curated) {
				folded++
				continue
			}
			l := &line{key: k, at: e.At, keep: always || k == ContextKey, text: fmt.Sprintf("- [%s] %s\n", e.Author, ClipMiddle(e.Value, limit))}
			perKey[k] = append(perKey[k], l)
			newest = append(newest, l)
		}
	}
	// The newest entries win the budget, whichever key they sit under.
	sort.SliceStable(newest, func(i, j int) bool { return newest[i].at.After(newest[j].at) })
	total, omitted := 0, 0
	for _, l := range newest {
		if l.keep {
			total += len(l.text)
		}
	}
	for _, l := range newest {
		if l.keep {
			continue
		}
		if total+len(l.text) > renderBudgetBytes {
			omitted++
			continue
		}
		total += len(l.text)
		l.keep = true
	}
	var b strings.Builder
	b.WriteString("## Shared context\n")
	if omitted > 0 {
		fmt.Fprintf(&b, "(%d older entries omitted to keep this section short)\n", omitted)
	}
	if folded > 0 {
		fmt.Fprintf(&b, "(%d entries are covered by the %s summary below)\n", folded, ContextKey)
	}
	for _, k := range selected {
		wrote := false
		for _, l := range perKey[k] {
			if !l.keep {
				continue
			}
			if !wrote {
				fmt.Fprintf(&b, "\n### %s\n", k)
				wrote = true
			}
			b.WriteString(l.text)
		}
	}
	return b.String()
}
