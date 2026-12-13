package cli

import (
	"context"
	"strings"
	"time"
)

// The Context tab: the focused thread's shared context — each key a card or
// a plain list of entries — over the environment's inherited context, dimmed.
// Entries edit in $EDITOR, deletes stash the entry for an undo, and the
// inherited guide, log, improvements and rules edit the same way.

const tuiViewContext = "context"

// tuiContextKeyWire mirrors transport.notebookKeyView.
type tuiContextKeyWire struct {
	Key     string                `json:"key"`
	Card    bool                  `json:"card"`
	Entries []tuiContextEntryWire `json:"entries"`
}

type tuiContextEntryWire struct {
	Index  int       `json:"index"`
	Author string    `json:"author"`
	At     time.Time `json:"at"`
	Value  string    `json:"value"`
}

// tuiInheritedWire mirrors the context.inherited.get reply.
type tuiInheritedWire struct {
	Dir          string               `json:"dir"`
	Guide        string               `json:"guide"`
	Log          string               `json:"log"`
	Improvements string               `json:"improvements"`
	Rules        []tuiContextRuleWire `json:"rules"`
}

type tuiContextRuleWire struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

// tuiContextEntryRef names the entry a row shows, for the keys that act on
// one.
type tuiContextEntryRef struct {
	key    string
	card   bool
	author string
	index  int
	value  string
}

// tuiContextStash is a deleted entry, kept for the undo.
type tuiContextStash struct {
	key, author, value string
	index              int
	card               bool
}

type tuiContextState struct {
	tuiBase
	threadID  string
	title     string
	keys      []tuiContextKeyWire
	inherited tuiInheritedWire
	rows      []tuiRow
	entryAt   []tuiContextEntryRef // parallel to rows; zero where no entry
	stash     *tuiContextStash
}

func tuiContextOf(m *tuiModel) *tuiContextState {
	return tuiStateOf[tuiContextState](m, tuiViewContext)
}

// fetchJob reads the thread's shared context and the environment's inherited
// one in the background and lays the rows out there too. A missing inherited
// context keeps the keys and says so, dimmed.
func (st *tuiContextState) fetchJob() tuiJob {
	id := st.threadID
	base := &st.tuiBase
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		if id == "" {
			return func(m *tuiModel) {
				st := tuiContextOf(m)
				if st.threadID != "" {
					return
				}
				st.keys, st.inherited, st.rows, st.entryAt = nil, tuiInheritedWire{}, nil, nil
			}
		}
		var res struct {
			Keys []tuiContextKeyWire `json:"keys"`
		}
		if err := c.Call(ctx, "thread.context.get", map[string]string{"threadId": id}, &res); err != nil {
			return tuiViewErrJob(base, err)
		}
		var inh tuiInheritedWire
		inhErr := ""
		if err := c.Call(ctx, "context.inherited.get", nil, &inh); err != nil {
			inh, inhErr = tuiInheritedWire{}, err.Error()
		}
		rows, entryAt := tuiContextRows(res.Keys, inh, inhErr)
		return func(m *tuiModel) {
			st := tuiContextOf(m)
			if st.threadID != id {
				return
			}
			st.keys, st.inherited, st.rows, st.entryAt = res.Keys, inh, rows, entryAt
			st.cursor = tuiMoveCursor(st.cursor, 0, len(st.rows))
		}
	}
}

// tuiContextRows lays the context as one row slice: each key with its card
// marker and entries, then the inherited block dimmed.
func tuiContextRows(keys []tuiContextKeyWire, inh tuiInheritedWire, inhErr string) ([]tuiRow, []tuiContextEntryRef) {
	var rows []tuiRow
	var entryAt []tuiContextEntryRef
	push := func(r tuiRow, entry tuiContextEntryRef) {
		rows = append(rows, r)
		entryAt = append(entryAt, entry)
	}

	if len(keys) == 0 {
		push(tuiFaint("no shared context on this thread yet"), tuiContextEntryRef{})
	}
	for _, k := range keys {
		marker, ink := "● ", tuiInk{fg: tuiColDim}
		if k.Card {
			marker, ink = "◆ ", tuiInk{fg: tuiColAccent, bold: true}
		}
		label := k.Key
		if k.Card {
			label += "  (shared card)"
		}
		push(tuiText(marker, ink).join(tuiText(label, ink)), tuiContextEntryRef{})
		for _, e := range k.Entries {
			push(tuiText("  "+e.Author+"  ", tuiInk{fg: tuiColAccent2}).
				join(tuiText(firstLine(e.Value), tuiInk{fg: tuiColText})),
				tuiContextEntryRef{key: k.Key, card: k.Card, author: e.Author, index: e.Index, value: e.Value})
		}
		push(nil, tuiContextEntryRef{})
	}

	push(tuiHeading("Inherited context"), tuiContextEntryRef{})
	switch {
	case inhErr != "":
		push(tuiFaint("  the inherited context is unavailable here"), tuiContextEntryRef{})
	default:
		for _, block := range []struct {
			name, body string
		}{{"guide", inh.Guide}, {"log", inh.Log}, {"improvements", inh.Improvements}} {
			if strings.TrimSpace(block.body) == "" {
				push(tuiText("  "+block.name+"  ", tuiInk{fg: tuiColDim}).
					join(tuiText("(empty — g/l/i edits it)", tuiInk{fg: tuiColFaint})), tuiContextEntryRef{})
				continue
			}
			push(tuiText("  "+block.name+"  ", tuiInk{fg: tuiColDim}).
				join(tuiText(firstLine(block.body), tuiInk{fg: tuiColFaint})), tuiContextEntryRef{})
		}
		for _, rule := range inh.Rules {
			push(tuiText("  rule  ", tuiInk{fg: tuiColDim}).
				join(tuiText(rule.Name+"  ", tuiInk{fg: tuiColFaint}), tuiText(firstLine(rule.Body), tuiInk{fg: tuiColFaint})),
				tuiContextEntryRef{})
		}
	}
	return rows, entryAt
}

func (st *tuiContextState) render(cols, rows int) []tuiRow {
	status := st.status()
	if st.threadID == "" {
		return tuiViewFrame(cols, rows, "Context", []tuiRow{tuiFaint("select a thread in the list to read its context")}, -1, status)
	}
	title := "Context"
	if st.title != "" {
		title += " · " + st.title
	}
	return tuiViewFrame(cols, rows, title, st.rows, st.cursor, status)
}

// entryUnder is the entry the cursor holds, if any.
func (st *tuiContextState) entryUnder() (tuiContextEntryRef, bool) {
	if st.cursor < 0 || st.cursor >= len(st.entryAt) {
		return tuiContextEntryRef{}, false
	}
	ref := st.entryAt[st.cursor]
	return ref, ref.key != ""
}

func (st *tuiContextState) key(m *tuiModel, k tuiKey) bool {
	st.touch(k)
	if step := tuiNav(k, 10); step != 0 {
		st.cursor = tuiMoveCursor(st.cursor, step, len(st.rows))
		return true
	}
	threadID := st.threadID
	switch {
	case k.Kind == keyEnter:
		ref, ok := st.entryUnder()
		if !ok {
			st.say("put the cursor on an entry to edit it")
			return true
		}
		m.openEditor("the "+ref.key+" entry", ref.value, func(m *tuiModel, saved string) {
			if strings.TrimSpace(saved) == "" {
				m.notify("an empty entry would be a delete: use d")
				return
			}
			st.run("editing "+ref.key, func(ctx context.Context, c cliCaller) (string, error) {
				params := map[string]any{"threadId": threadID, "key": ref.key, "index": ref.index, "value": saved}
				return "entry saved", c.Call(ctx, "thread.context.entry.save", params, nil)
			})
		})
	case k.Kind == keyRune && k.Rune == 'd':
		ref, ok := st.entryUnder()
		if !ok {
			st.say("put the cursor on an entry to delete it")
			return true
		}
		if !st.confirm("delete", "press d again to delete the "+ref.key+" entry", k) {
			return true
		}
		st.stash = &tuiContextStash{key: ref.key, author: ref.author, value: ref.value, index: ref.index, card: ref.card}
		st.run("deleting an entry", func(ctx context.Context, c cliCaller) (string, error) {
			params := map[string]any{"threadId": threadID, "key": ref.key, "index": ref.index}
			return "entry deleted (u puts it back)", c.Call(ctx, "thread.context.entry.delete", params, nil)
		})
	case k.Kind == keyRune && k.Rune == 'u':
		stash := st.stash
		if stash == nil {
			st.say("nothing deleted to put back")
			return true
		}
		st.stash = nil
		st.run("restoring an entry", func(ctx context.Context, c cliCaller) (string, error) {
			params := map[string]any{
				"threadId": threadID, "key": stash.key, "index": stash.index,
				"value": stash.value, "author": stash.author, "card": stash.card,
			}
			return "entry restored", c.Call(ctx, "thread.context.entry.insert", params, nil)
		})
	case k.Kind == keyRune && k.Rune == 'a':
		if st.threadID == "" {
			return true
		}
		ref, _ := st.entryUnder()
		key, entries := ref.key, 0
		for _, k := range st.keys {
			if k.Key == key {
				entries = len(k.Entries)
			}
		}
		if key == "" {
			st.say("move the cursor under a key to append there")
			return true
		}
		m.openEditor("a new "+key+" entry", "", func(m *tuiModel, saved string) {
			if strings.TrimSpace(saved) == "" {
				return
			}
			st.run("appending to "+key, func(ctx context.Context, c cliCaller) (string, error) {
				params := map[string]any{"threadId": threadID, "key": key, "index": entries, "value": saved}
				return "entry added", c.Call(ctx, "thread.context.entry.insert", params, nil)
			})
		})
	case k.Kind == keyRune && k.Rune == 'g':
		st.editInherited(m, "guide", st.inherited.Guide)
	case k.Kind == keyRune && k.Rune == 'l':
		st.editInherited(m, "log", st.inherited.Log)
	case k.Kind == keyRune && k.Rune == 'i':
		st.editInherited(m, "improvements", st.inherited.Improvements)
	case k.Kind == keyRune && k.Rune == 'n':
		if st.threadID == "" {
			return true
		}
		m.openPrompt("rule name", "", func(m *tuiModel, name string) {
			if strings.TrimSpace(name) == "" {
				m.notify("the rule name is required")
				return
			}
			body := ""
			for _, rule := range st.inherited.Rules {
				if rule.Name == name {
					body = rule.Body
				}
			}
			m.openEditor("rule "+name, body, func(m *tuiModel, saved string) {
				st.run("saving the rule", func(ctx context.Context, c cliCaller) (string, error) {
					return "rule saved", c.Call(ctx, "context.inherited.rule.save", map[string]string{"name": name, "body": saved}, nil)
				})
			})
		})
	case k.Kind == keyRune && k.Rune == 'x':
		if len(st.inherited.Rules) == 0 {
			st.say("no rules to delete")
			return true
		}
		items := make([]tuiPickItem, 0, len(st.inherited.Rules))
		for _, rule := range st.inherited.Rules {
			items = append(items, tuiPickItem{rule.Name, rule.Name})
		}
		m.openPicker("delete rule", items, func(m *tuiModel, name string) {
			st.run("deleting the rule", func(ctx context.Context, c cliCaller) (string, error) {
				return "rule deleted", c.Call(ctx, "context.inherited.rule.delete", map[string]string{"name": name}, nil)
			})
		})
	case k.Kind == keyRune && k.Rune == 'r':
		tuiReloadJob(m, &st.tuiBase, st.fetchJob())
	default:
		return false
	}
	return true
}

// editInherited opens one of the inherited context's documents in $EDITOR
// and saves what comes back.
func (st *tuiContextState) editInherited(m *tuiModel, name, body string) {
	m.openEditor("the "+name, body, func(m *tuiModel, saved string) {
		st.run("saving the "+name, func(ctx context.Context, c cliCaller) (string, error) {
			return name + " saved", c.Call(ctx, "context.inherited.save", map[string]string{name: saved}, nil)
		})
	})
}

// bind points the view at the focused thread. Moving the list cursor to
// another thread reloads the context for it.
func (st *tuiContextState) focus(m *tuiModel) {
	id, title := "", ""
	if row, ok := m.focusRow(); ok {
		id, title = row.thread.ID, row.thread.Title
	}
	if id != st.threadID {
		st.threadID, st.title = id, title
		st.keys, st.inherited, st.rows, st.entryAt = nil, tuiInheritedWire{}, nil, nil
		st.stash, st.cursor = nil, 0
		st.mu.Lock()
		st.gate.force = true
		st.mu.Unlock()
	}
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewContext,
		Title: "Context",
		Order: 32,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			st := tuiContextOf(m)
			st.bind(ctx, c)
			st.focus(m)
			tuiLoadJob(m, &st.tuiBase, 5*time.Second, st.fetchJob())
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiContextOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiContextOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"↑/↓", "move"}, {"enter", "edit entry"}, {"a", "add entry"}, {"d/u", "delete/undo"}, {"g/l/i", "inherited"}, {"n/x", "rule"}, {"r", "reload"},
		},
	})
}
