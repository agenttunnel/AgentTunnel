package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// A tool card is one tool call and its result, folded into one block by ID
// (tuiAppendBlock). It draws a status line naming the command or path, with the
// exit code and duration on the right, then the edit's diff, then the output.
// Content past tuiCardCollapseAt lines shows its first tuiCardHeadLines until
// ctrl+o expands it.

const (
	tuiCardCollapseAt = 20
	tuiCardHeadLines  = 5
)

// tuiCardLine is one content line of a card and its ink.
type tuiCardLine struct {
	text string
	ink  tuiInk
}

// running reports whether the block is a call that has no result yet.
func (b *tuiBlock) running() bool {
	return b.tool != nil && b.tool.Status == contracts.ToolRunning
}

// cardRows lays a card's rows out at width: the status line, then the content,
// collapsed to its head unless expanded.
func (b *tuiBlock) cardRows(width int, frame rune) []tuiRow {
	_, total := tuiCardBody(b, 0)
	long := total > tuiCardCollapseAt
	limit := -1
	if long && !b.expanded {
		limit = tuiCardHeadLines
	}
	lines, _ := tuiCardBody(b, limit)
	out := make([]tuiRow, 0, len(lines)+2)
	out = append(out, tuiCardHeader(b.tool, frame, width))
	for _, l := range lines {
		for _, part := range tuiWrap(l.text, width) {
			out = append(out, tuiText(part, l.ink))
		}
	}
	if long {
		footer := "ctrl+o collapse"
		if hidden := total - len(lines); hidden > 0 {
			footer = fmt.Sprintf("… %d more lines (ctrl+o expand)", hidden)
		}
		out = append(out, tuiText(footer, tuiInk{fg: tuiColFaint}))
	}
	return out
}

// collapsible reports whether the block is a card whose content runs past the
// collapsed height.
func (b *tuiBlock) collapsible() bool {
	_, total := tuiCardBody(b, 0)
	return total > tuiCardCollapseAt
}

// tuiCardBody is a card's content lines: the diff, then the output. The output
// leaves out the call's summary line when the header already names that
// command. Lines are collected up to limit when limit is not negative; the
// total always counts every line, without building them.
func tuiCardBody(b *tuiBlock, limit int) ([]tuiCardLine, int) {
	if b.tool == nil {
		return nil, 0
	}
	var lines []tuiCardLine
	total := 0
	add := func(line string, ink tuiInk) {
		total++
		if limit < 0 || len(lines) < limit {
			lines = append(lines, tuiCardLine{text: line, ink: ink})
		}
	}
	tuiEachLine(b.tool.Diff, func(line string) { add(line, tuiDiffInk(line)) })
	text := b.text
	if command, _, _ := strings.Cut(b.tool.Command, "\n"); command != "" {
		if first, rest, _ := strings.Cut(text, "\n"); first == "$ "+command {
			text = rest
		}
	}
	ink := tuiKindInk(b.kind)
	tuiEachLine(text, func(line string) { add(line, ink) })
	return lines, total
}

// tuiEachLine calls each with the printable lines of text, split and cleaned
// the way tuiPlainLines splits them, without building a slice.
func tuiEachLine(text string, each func(line string)) {
	text = strings.Trim(text, "\n")
	for text != "" {
		line, rest, more := strings.Cut(text, "\n")
		each(tuiSanitize(strings.ReplaceAll(line, "\t", "    ")))
		if !more {
			return
		}
		text = rest
	}
}

// tuiDiffInk colors a unified-diff line: additions ok, removals err, hunk
// headers accent, context dim.
func tuiDiffInk(line string) tuiInk {
	switch {
	case strings.HasPrefix(line, "@@"):
		return tuiInk{fg: tuiColAccent2}
	case strings.HasPrefix(line, "+"):
		return tuiInk{fg: tuiColOK}
	case strings.HasPrefix(line, "-"):
		return tuiInk{fg: tuiColErr}
	}
	return tuiInk{fg: tuiColDim}
}

// tuiCardHeader is a card's status line: the status glyph, what ran, and the
// exit code and duration at the right edge. The meta is dropped when the width
// cannot hold it beside the label.
func tuiCardHeader(t *contracts.ToolCall, frame rune, width int) tuiRow {
	var glyph tuiRow
	switch t.Status {
	case contracts.ToolRunning:
		glyph = tuiText(string(frame), tuiInk{fg: tuiColWarn, bold: true})
	case contracts.ToolFailed:
		glyph = tuiText("✗", tuiInk{fg: tuiColErr, bold: true})
	default:
		glyph = tuiText("✓", tuiInk{fg: tuiColOK, bold: true})
	}
	head := glyph.join(tuiText(" "+tuiCardLabel(t), tuiInk{fg: tuiColText, bold: true}))
	meta := tuiCardMeta(t)
	if meta == "" {
		return head.fit(width)
	}
	right := tuiText(meta, tuiInk{fg: tuiColFaint})
	if width-right.width()-2 < 8 {
		return head.fit(width)
	}
	return head.fit(width-right.width()-2).padTo(width-right.width(), tuiInk{}).join(right)
}

// tuiCardLabel names what a call ran: its command as a shell prompt, else its
// path or tool name.
func tuiCardLabel(t *contracts.ToolCall) string {
	if command, _, _ := strings.Cut(t.Command, "\n"); command != "" {
		return "$ " + tuiSanitize(command)
	}
	for _, s := range []string{t.Path, t.Name} {
		if first, _, _ := strings.Cut(s, "\n"); first != "" {
			return tuiSanitize(first)
		}
	}
	return "tool"
}

// tuiCardMeta words a result's exit code and duration: "exit 0 · 1.2s".
func tuiCardMeta(t *contracts.ToolCall) string {
	var parts []string
	if t.ExitCode != nil {
		parts = append(parts, fmt.Sprintf("exit %d", *t.ExitCode))
	}
	if t.DurationMs > 0 {
		parts = append(parts, tuiDurationText(time.Duration(t.DurationMs)*time.Millisecond))
	}
	return strings.Join(parts, " · ")
}

// tuiDurationText words a duration for a card: 450ms, 1.2s, then the stopwatch
// form of tuiElapsed.
func tuiDurationText(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return tuiElapsed(d)
}

// tuiToolFrame is the spinner frame a running card shows at now.
func tuiToolFrame(now time.Time) rune {
	return tuiSpinner[uint64(now.UnixMilli()/100)%uint64(len(tuiSpinner))]
}

// toggleToolCard expands or collapses the most recent card whose content runs
// past the collapsed height. Its rows change height, so the scroll offset is
// settled before the change and clamped after it. A card below the reader's
// window grows the offset by its height change, as appendEntry does for
// output that lands there, so the visible rows hold still.
func (m *tuiModel) toggleToolCard() {
	for i := len(m.log) - 1; i >= 0; i-- {
		b := &m.log[i]
		if !b.collapsible() {
			continue
		}
		m.settleGrowth()
		width := m.logWidth()
		below := m.rowsAfter(i) < m.scroll
		before := m.blockHeight(i, width)
		b.expanded = !b.expanded
		b.wrapped = nil
		if below {
			m.scroll += m.blockHeight(i, width) - before
		}
		m.clampScroll()
		return
	}
	m.flash = "no long tool output to expand"
}
