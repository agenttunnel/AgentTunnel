package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// The Checkpoints tab: the focused thread's per-turn snapshots. Enter reads
// one turn's changes under the list; R rewinds the conversation to the cursor's
// turn (behind a confirming press), and F does the same restoring that turn's
// files — the pre-rewind files stay at the safety ref the daemon names.

const tuiViewCheckpoints = "checkpoints"

// tuiCheckpointsState is the Checkpoints tab's state.
type tuiCheckpointsState struct {
	tuiBase
	threadID string
	rows     []checkpointRow
	// diff is the changes of the checkpoint whose diffKey matches, read on
	// Enter; the fold drops it when the focus moved meanwhile.
	diff    string
	diffKey string
}

// tuiCheckpointsOf returns the Checkpoints tab's state.
func tuiCheckpointsOf(m *tuiModel) *tuiCheckpointsState {
	return tuiStateOf[tuiCheckpointsState](m, tuiViewCheckpoints)
}

// focus points the view at the focused thread; a different thread reloads.
func (st *tuiCheckpointsState) focus(m *tuiModel) {
	id := ""
	if row, ok := m.focusRow(); ok {
		id = row.thread.ID
	}
	if id == st.threadID {
		return
	}
	st.threadID = id
	st.rows, st.diff, st.diffKey = nil, "", ""
	st.cursor = 0
	st.mu.Lock()
	st.gate.force = true
	st.mu.Unlock()
}

// fetchJob reads the focused thread's checkpoints in the background. The fold
// drops the result if the focus moved to another thread meanwhile.
func (st *tuiCheckpointsState) fetchJob() tuiJob {
	base := &st.tuiBase
	id := st.threadID
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		if id == "" {
			return func(*tuiModel) {}
		}
		rows, err := fetchCheckpoints(ctx, c, id)
		if err != nil {
			return tuiViewErrJob(base, err)
		}
		return func(m *tuiModel) {
			s := tuiCheckpointsOf(m)
			if s.threadID != id {
				return
			}
			s.rows = rows
			s.cursor = tuiMoveCursor(s.cursor, 0, len(rows))
			if s.diffKey != "" {
				kept := false
				for _, cp := range rows {
					if cp.ID == s.diffKey {
						kept = true
					}
				}
				if !kept {
					s.diff, s.diffKey = "", ""
				}
			}
		}
	}
}

// selected is the checkpoint under the cursor.
func (st *tuiCheckpointsState) selected() (checkpointRow, bool) {
	if st.cursor < 0 || st.cursor >= len(st.rows) {
		return checkpointRow{}, false
	}
	return st.rows[st.cursor], true
}

// key handles the Checkpoints keys. Enter reads the turn's changes; R and F
// rewind behind a confirming press.
func (st *tuiCheckpointsState) key(m *tuiModel, k tuiKey) bool {
	st.touch(k)
	if step := tuiNav(k, 8); step != 0 {
		st.cursor = tuiMoveCursor(st.cursor, step, len(st.rows))
		return true
	}
	switch {
	case k.Kind == keyEnter:
		st.readDiff()
	case k.Kind == keyRune && k.Rune == 'R':
		st.rewind(k, false)
	case k.Kind == keyRune && k.Rune == 'F':
		st.rewind(k, true)
	case k.Kind == keyRune && k.Rune == 'r':
		tuiReloadJob(m, &st.tuiBase, st.fetchJob())
	default:
		return false
	}
	return true
}

// readDiff fetches the selected checkpoint's changes.
func (st *tuiCheckpointsState) readDiff() {
	cp, ok := st.selected()
	if !ok {
		st.say("no checkpoint to read")
		return
	}
	id, cpID := st.threadID, cp.ID
	st.run("reading turn "+fmt.Sprint(cp.Turn), func(ctx context.Context, c cliCaller) (string, error) {
		var diff gitdiff.Diff
		if err := c.Call(ctx, "thread.checkpoint.diff", map[string]string{
			"threadId": id, "checkpointId": cpID,
		}, &diff); err != nil {
			return "", err
		}
		st.diff, st.diffKey = diff.Raw, cpID
		if diff.Empty || strings.TrimSpace(diff.Raw) == "" {
			return fmt.Sprintf("turn %d changed nothing", cp.Turn), nil
		}
		return fmt.Sprintf("turn %d changes below", cp.Turn), nil
	})
}

// rewind rewinds the thread to the selected checkpoint's turn, behind a
// confirming press of the same key.
func (st *tuiCheckpointsState) rewind(k tuiKey, restoreFiles bool) {
	cp, ok := st.selected()
	if !ok {
		st.say("no checkpoint to rewind to")
		return
	}
	key := "rewind"
	prompt := fmt.Sprintf("press R again to rewind to turn %d (conversation only)", cp.Turn)
	if restoreFiles {
		key = "rewind-files"
		prompt = fmt.Sprintf("press F again to rewind to turn %d and restore its files", cp.Turn)
	}
	if !st.confirm(key, prompt, k) {
		return
	}
	id := st.threadID
	st.run("rewinding", func(ctx context.Context, c cliCaller) (string, error) {
		var res rewindResult
		if err := c.Call(ctx, "thread.rewind", map[string]any{
			"threadId": id, "toMessageId": cp.AnchorMessageID, "restoreFiles": restoreFiles,
		}, &res); err != nil {
			return "", err
		}
		return rewindNoticeLine(res), nil
	})
}

// render lists the checkpoints with the selected one's changes under it.
func (st *tuiCheckpointsState) render(cols, rows int) []tuiRow {
	var lines []tuiRow
	sel := -1
	add := func(r tuiRow) { lines = append(lines, r) }

	if st.threadID == "" {
		add(tuiFaint("  no thread focused; open one or pick a row in the thread list"))
	} else if len(st.rows) == 0 {
		add(tuiFaint("  no checkpoints yet; they are taken around each turn"))
	}
	for i, cp := range st.rows {
		if i == st.cursor {
			sel = len(lines)
		}
		add(tuiCheckpointRow(cp))
		if cp.ID == st.diffKey && st.diff != "" {
			lines = append(lines, wrapRows(st.diff, max(cols-6, 20), tuiInk{fg: tuiColDim})...)
		}
	}
	status := st.status()
	if st.ed.on {
		status = st.ed.row()
	}
	return tuiViewFrame(cols, rows, "Checkpoints", lines, sel, status)
}

// tuiCheckpointRow is one turn's snapshot: turn, id, status, change counts.
func tuiCheckpointRow(cp checkpointRow) tuiRow {
	status := tuiText("ready", tuiInk{fg: tuiColOK})
	if !cp.Ready {
		if cp.Error != "" {
			status = tuiText("failed", tuiInk{fg: tuiColErr})
		} else {
			status = tuiText("pending", tuiInk{fg: tuiColWarn})
		}
	}
	return tuiText(fmt.Sprintf("  turn %d", cp.Turn), tuiInk{fg: tuiColText}).
		join(tuiText("  "+cp.ID, tuiInk{fg: tuiColDim}), tuiText("  ", tuiInk{}), status,
			tuiText(fmt.Sprintf("  %d files +%d −%d  %s", cp.Files, cp.Additions, cp.Deletions, relativeAgo(cp.CapturedAt, time.Now())), tuiInk{fg: tuiColFaint}))
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewCheckpoints,
		Title: "Checkpoints",
		Order: 37,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			st := tuiCheckpointsOf(m)
			st.bind(ctx, c)
			st.focus(m)
			tuiLoadJob(m, &st.tuiBase, 10*time.Second, st.fetchJob())
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiCheckpointsOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiCheckpointsOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"↑/↓", "move"}, {"enter", "read changes"},
			{"R", "rewind"}, {"F", "rewind + files"}, {"r", "reload"}, {"esc", "threads"},
		},
	})
}
