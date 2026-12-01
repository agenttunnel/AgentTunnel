package cli

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// tuiToolLine is a tool log line: the call (running), the result (done or
// failed) and any text it carries, all under one tool ID.
func tuiToolLine(at time.Time, kind contracts.LogKind, id string, status contracts.ToolStatus, text string, tool contracts.ToolCall) contracts.LogEntry {
	tool.ID, tool.Status = id, status
	return contracts.LogEntry{AgentID: "lead", Kind: kind, Text: text, At: at, Tool: &tool}
}

func tuiToolCardText(m *tuiModel, cols, height int) string {
	return strings.Join(tuiPlainRows(m.logPane(cols, height)), "\n")
}

// A call and its result are one card: the result's status and exit replace the
// running glyph, and the output lands under the command.
func TestTUIToolCallFoldsIntoOneCard(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	exit := 0
	m.appendLog(
		tuiToolLine(tuiTestClock(), contracts.LogTool, "c1", contracts.ToolRunning, "$ go test ./...", contracts.ToolCall{Name: "shell", Command: "go test ./..."}),
		tuiToolLine(tuiTestClock(), contracts.LogRaw, "c1", contracts.ToolDone, "ok  agenttunnel/internal/cli", contracts.ToolCall{ExitCode: &exit, DurationMs: 1200}),
	)
	if len(m.log) != 1 {
		t.Fatalf("call and result made %d blocks, want one card", len(m.log))
	}
	tool := m.log[0].tool
	if tool == nil || tool.Status != contracts.ToolDone || tool.ExitCode == nil || *tool.ExitCode != 0 || tool.Command != "go test ./..." {
		t.Fatalf("folded card carries %+v, want the result's final status with the call's command", tool)
	}
	frame := tuiToolCardText(m, 80, 10)
	for _, want := range []string{"✓ $ go test ./...", "exit 0 · 1.2s", "ok  agenttunnel/internal/cli"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("card is missing %q:\n%s", want, frame)
		}
	}
	if strings.Count(frame, "go test") != 1 {
		t.Fatalf("the command is shown twice:\n%s", frame)
	}
}

// A card already painted, and memoized, must repaint when its result folds in:
// the fold resets the memo, so the old status line does not survive.
func TestTUIToolFoldResetsPaintedRows(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogTool, "c1", contracts.ToolDone, "$ make", contracts.ToolCall{Command: "make"}))
	if got := tuiToolCardText(m, 60, 6); !strings.Contains(got, "✓ $ make") || m.log[0].wrapped == nil {
		t.Fatalf("finished card not painted and memoized:\n%s", got)
	}
	failed := 2
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogError, "c1", contracts.ToolFailed, "boom", contracts.ToolCall{ExitCode: &failed}))
	got := tuiToolCardText(m, 60, 6)
	if !strings.Contains(got, "✗ $ make") || !strings.Contains(got, "exit 2") || strings.Contains(got, "✓") {
		t.Fatalf("fold did not repaint the card:\n%s", got)
	}
}

// A result whose call is not in the transcript (trimmed away, or past the
// first page) is a card of its own, and nothing panics.
func TestTUIToolResultAloneDoesNotPanic(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogRaw, "gone", contracts.ToolDone, "output", contracts.ToolCall{}))
	if len(m.log) != 1 || m.log[0].tool == nil {
		t.Fatalf("result alone made %d blocks, want one card", len(m.log))
	}
	if got := tuiToolCardText(m, 60, 6); !strings.Contains(got, "✓ tool") || !strings.Contains(got, "output") {
		t.Fatalf("result-alone card:\n%s", got)
	}
}

// A call whose block was trimmed away folds nothing: its result appends.
func TestTUIToolFoldMissingTargetAppends(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogTool, "c1", contracts.ToolRunning, "$ ls", contracts.ToolCall{Command: "ls"}))
	m.log = nil
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogRaw, "c1", contracts.ToolDone, "listing", contracts.ToolCall{}))
	if len(m.log) != 1 || !strings.Contains(m.log[0].text, "listing") {
		t.Fatalf("result after a trimmed call: %d blocks, text %q", len(m.log), m.log[0].text)
	}
}

// The backlog replays tool lines through the same fold, and a page that ends on
// a call folds into the newer page that holds its result.
func TestTUIToolFoldThroughBacklogAndPrependOlder(t *testing.T) {
	at := func(sec int) time.Time { return time.Date(2024, 1, 1, 10, 0, sec, 0, time.Local) }
	exit := 0
	m := newTuiModel(tuiTestClock())
	m.openThread(threadListRow{ID: "th_1"}, "demo", nil)
	m.appendBacklog([]contracts.LogEntry{
		tuiToolLine(at(10), contracts.LogTool, "c1", contracts.ToolRunning, "$ go vet", contracts.ToolCall{Command: "go vet"}),
		tuiToolLine(at(11), contracts.LogRaw, "c1", contracts.ToolDone, "", contracts.ToolCall{ExitCode: &exit}),
	}, nil)
	if len(m.log) != 1 || m.log[0].tool.Status != contracts.ToolDone {
		t.Fatalf("backlog made %d blocks, want one done card", len(m.log))
	}

	// The reader's older page ends on a call whose result the tail already holds.
	m = newTuiModel(tuiTestClock())
	m.openThread(threadListRow{ID: "th_2"}, "demo", nil)
	m.appendBacklog([]contracts.LogEntry{
		tuiToolLine(at(20), contracts.LogRaw, "c2", contracts.ToolDone, "fine", contracts.ToolCall{ExitCode: &exit}),
	}, nil)
	m.prependOlder([]contracts.LogEntry{
		tuiToolLine(at(5), contracts.LogTool, "c2", contracts.ToolRunning, "$ build", contracts.ToolCall{Command: "build"}),
	})
	if len(m.log) != 1 {
		t.Fatalf("older call next to its result made %d blocks, want one card", len(m.log))
	}
	if got := tuiToolCardText(m, 60, 6); !strings.Contains(got, "✓ $ build") || !strings.Contains(got, "fine") {
		t.Fatalf("older page did not fold into its result:\n%s", got)
	}
}

// A zero start time draws no stamp; a real one sits at the right edge on panes
// of tuiStampMinWidth columns or more, and is dropped below that gate.
func TestTUISpeakerStampFollowsTimeAndWidth(t *testing.T) {
	stamp := regexp.MustCompile(`\d\d:\d\d`)
	at := time.Date(2024, 1, 1, 14, 2, 0, 0, time.Local)
	m := newTuiModel(tuiTestClock())
	m.appendLog(contracts.LogEntry{AgentID: "lead", Kind: contracts.LogText, Text: "hi"})
	if row := m.speakerRow(&m.log[0], 80).plain(); stamp.MatchString(row) {
		t.Fatalf("zero time drew a stamp: %q", row)
	}
	m.log[0].at = at
	row := m.speakerRow(&m.log[0], 80).plain()
	if !strings.HasSuffix(strings.TrimRight(row, " "), "14:02") || len(row) != 80 {
		t.Fatalf("stamp not right-aligned at 80 columns: %q", row)
	}
	if atGate := m.speakerRow(&m.log[0], tuiStampMinWidth).plain(); !strings.HasSuffix(atGate, "14:02") {
		t.Fatalf("stamp dropped at the %d-column gate: %q", tuiStampMinWidth, atGate)
	}
	if narrow := m.speakerRow(&m.log[0], tuiStampMinWidth-1).plain(); stamp.MatchString(narrow) {
		t.Fatalf("pane below the gate drew a stamp: %q", narrow)
	}
}

// A name that fits the pane alone keeps all of its columns: the stamp is
// dropped when name, gap and time no longer fit side by side.
func TestTUISpeakerStampNeverPushesALongName(t *testing.T) {
	stamp := regexp.MustCompile(`\d\d:\d\d`)
	m := newTuiModel(tuiTestClock())
	name := strings.Repeat("n", 56) // 56 + gap 2 + "14:02" 5 > 60
	m.appendLog(contracts.LogEntry{AgentID: contracts.AgentID(name), Kind: contracts.LogText, Text: "hi"})
	m.log[0].at = time.Date(2024, 1, 1, 14, 2, 0, 0, time.Local)
	if row := m.speakerRow(&m.log[0], tuiStampMinWidth).plain(); stamp.MatchString(row) || !strings.HasPrefix(row, name) {
		t.Fatalf("long name was pushed or truncated by the stamp: %q", row)
	}
}

// Output past the collapse height shows its head and a footer until ctrl+o
// expands it; the rows change height, and the scroll offset is clamped to them.
func TestTUIToolCardCollapseExpandChangesHeight(t *testing.T) {
	var out []string
	for i := range 30 {
		out = append(out, "line "+string(rune('a'+i%26)))
	}
	m := newTuiModel(tuiTestClock())
	m.logW, m.logH = 60, 8
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogRaw, "c1", contracts.ToolDone, strings.Join(out, "\n"), contracts.ToolCall{}))
	collapsed := m.blockHeight(0, 60)
	if got := tuiToolCardText(m, 60, 40); !strings.Contains(got, "… 25 more lines (ctrl+o expand)") {
		t.Fatalf("collapsed card has no footer:\n%s", got)
	}

	m.scroll = 1000
	m.toggleToolCard()
	if !m.log[0].expanded {
		t.Fatalf("ctrl+o did not expand the long card")
	}
	if expanded := m.blockHeight(0, 60); expanded <= collapsed {
		t.Fatalf("expanded height %d, collapsed %d: want taller", expanded, collapsed)
	}

	m.toggleToolCard()
	if m.log[0].expanded || m.blockHeight(0, 60) != collapsed {
		t.Fatalf("second ctrl+o did not collapse back to %d rows", collapsed)
	}
	if want := max(m.logRows()-m.logH, 0); m.scroll != want {
		t.Fatalf("scroll %d after collapse, want clamped to %d", m.scroll, want)
	}
}

// A short card has nothing to collapse, so ctrl+o says so instead of toggling.
func TestTUIToolCardShortOutputDoesNotCollapse(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogRaw, "c1", contracts.ToolDone, "one\ntwo", contracts.ToolCall{}))
	m.toggleToolCard()
	if m.log[0].expanded || m.flash == "" {
		t.Fatalf("short card changed state: expanded=%v flash=%q", m.log[0].expanded, m.flash)
	}
	if got := tuiToolCardText(m, 60, 10); strings.Contains(got, "more lines") {
		t.Fatalf("short card shows a collapse footer:\n%s", got)
	}
}

// A running card draws the spinner frame of the moment it is painted, and the
// frame moves without the card being re-folded.
func TestTUIToolCardRunningSpinnerMoves(t *testing.T) {
	m := newTuiModel(time.UnixMilli(0))
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogTool, "c1", contracts.ToolRunning, "$ sleep", contracts.ToolCall{Command: "sleep"}))
	first := tuiToolCardText(m, 60, 4)
	m.now = time.UnixMilli(100)
	second := tuiToolCardText(m, 60, 4)
	if first == second || !strings.Contains(first, string(tuiSpinner[0])) || !strings.Contains(second, string(tuiSpinner[1])) {
		t.Fatalf("spinner did not advance:\n%s\n---\n%s", first, second)
	}
}

// Diff lines take their ink: additions ok, removals err, hunk headers accent.
func TestTUIToolCardDiffLinesColored(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	diff := "@@ -1 +1 @@\n-old line\n+new line"
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogTool, "e1", contracts.ToolDone, "→ edit main.go", contracts.ToolCall{Path: "main.go", Diff: diff}))
	rows := m.logPane(60, 10)
	inks := map[string]tuiInk{}
	for _, row := range rows {
		for _, span := range row {
			if strings.HasPrefix(span.text, "+new") || strings.HasPrefix(span.text, "-old") || strings.HasPrefix(span.text, "@@") {
				inks[span.text[:2]] = span.ink
			}
		}
	}
	if inks["+n"].fg != tuiColOK || inks["-o"].fg != tuiColErr || inks["@@"].fg != tuiColAccent2 {
		t.Fatalf("diff inks = %+v", inks)
	}
}

// Plain mode emits no escape codes, card rows included.
func TestTUIToolCardPlainModeNoEscapes(t *testing.T) {
	m := newTuiModel(tuiTestClock())
	exit := 1
	m.appendLog(
		tuiToolLine(tuiTestClock(), contracts.LogTool, "c1", contracts.ToolRunning, "$ false", contracts.ToolCall{Command: "false"}),
		tuiToolLine(tuiTestClock(), contracts.LogError, "c1", contracts.ToolFailed, "bad", contracts.ToolCall{ExitCode: &exit, Diff: "+x\n-y"}),
	)
	for _, row := range m.logPane(60, 12) {
		if strings.Contains(row.render(tuiTheme{}), "\x1b") {
			t.Fatalf("plain card row carries an escape code: %q", row.render(tuiTheme{}))
		}
	}
}

// A result folding into a card above the reader's view grows rows the offset
// does not count, so the reader's place holds; a card below the view grows the
// offset, as any output below the view does.
func TestTUIToolFoldKeepsReaderPlace(t *testing.T) {
	long := strings.TrimSuffix(strings.Repeat("row\n", 40), "\n")
	for _, tc := range []struct {
		name  string
		above bool
	}{{"card above the view", true}, {"card below the view", false}} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTuiModel(tuiTestClock())
			m.logW, m.logH = 60, 10
			m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogTool, "c1", contracts.ToolRunning, "$ run", contracts.ToolCall{Command: "run"}))
			if tc.above {
				m.appendLog(tuiEntry(tuiTestClock(), "worker", long))
			}
			m.scroll = 15
			before := m.scroll
			exit := 0
			m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogRaw, "c1", contracts.ToolDone, long, contracts.ToolCall{ExitCode: &exit}))
			m.settleGrowth()
			grown := m.blockHeight(0, 60) - 2
			if tc.above && m.scroll != before {
				t.Fatalf("card above the view moved the offset %d -> %d", before, m.scroll)
			}
			if !tc.above && m.scroll != before+grown {
				t.Fatalf("card below the view moved the offset %d -> %d, want +%d", before, m.scroll, grown)
			}
		})
	}
}

// Expanding a card that sits below the reader's window must leave the rows the
// reader sees where they were: the card's growth lands between the window and
// the tail, so the offset grows by it.
func TestTUIToolCardToggleBelowViewHoldsRows(t *testing.T) {
	var prose, out []string
	for i := range 40 {
		prose = append(prose, fmt.Sprintf("prose %02d", i))
	}
	for i := range 30 {
		out = append(out, fmt.Sprintf("out %02d", i))
	}
	m := newTuiModel(tuiTestClock())
	m.logW, m.logH = 60, 8
	m.appendLog(tuiEntry(tuiTestClock(), "worker", strings.Join(prose, "\n")))
	m.appendLog(tuiToolLine(tuiTestClock(), contracts.LogRaw, "c1", contracts.ToolDone, strings.Join(out, "\n"), contracts.ToolCall{}))
	m.scroll = 5
	before := tuiToolCardText(m, 60, 8)
	m.toggleToolCard()
	if !m.log[1].expanded {
		t.Fatalf("ctrl+o did not expand the card below the view")
	}
	if after := tuiToolCardText(m, 60, 8); after != before {
		t.Fatalf("expanding a card below the view moved the visible rows:\n%s\n---\n%s", before, after)
	}
}

// A page of older output that folds into a card below the reader's window
// grows that card, and the offset grows with it so the visible rows hold still.
func TestTUIToolFoldSeamBelowViewHoldsRows(t *testing.T) {
	now := tuiTestClock()
	var prose []string
	for i := range 40 {
		prose = append(prose, fmt.Sprintf("prose %02d", i))
	}
	exit := 0
	m := newTuiModel(now)
	m.logW, m.logH = 60, 10
	m.appendLog(tuiEntry(now, "worker", strings.Join(prose, "\n")))
	m.appendLog(tuiToolLine(now, contracts.LogRaw, "c2", contracts.ToolDone, "fine", contracts.ToolCall{ExitCode: &exit}))
	m.scroll = 5
	before := tuiToolCardText(m, 60, 10)
	height := m.blockHeight(1, 60)
	m.prependOlder([]contracts.LogEntry{
		tuiToolLine(now, contracts.LogTool, "c2", contracts.ToolRunning, "$ build\nstep 1\nstep 2\nstep 3", contracts.ToolCall{Command: "build"}),
	})
	if len(m.log) != 2 {
		t.Fatalf("older call next to its result made %d blocks, want the card and the prose", len(m.log))
	}
	if m.blockHeight(1, 60) == height {
		t.Fatalf("the fold did not change the card's height; the probe proves nothing")
	}
	if after := tuiToolCardText(m, 60, 10); after != before {
		t.Fatalf("folding below the view moved the visible rows:\n%s\n---\n%s", before, after)
	}
}
