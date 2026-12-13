package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// The Review tab: the focused thread's working-tree diff against HEAD, its open
// review comments, and the actions a reviewer takes. On a PR interview thread
// it is the review desk: the branch header, the findings lifted from the solo
// agent's replies, the fixes already handed to threads, and keys to open a
// request, hand findings to a fix thread, comment and submit. An open request
// beats review.watch on the desktop's interval, and a review.changed push
// (folded by the session) forces the next read.

const tuiViewReview = "review"

// tuiReviewBeat is how often the view beats review.watch while its thread is
// on screen — the desktop's REVIEW_BEAT_MS.
const tuiReviewBeat = 20 * time.Second

// tuiReviewBranchTTL is the branch header's fallback re-read while the tab
// is open; a review.changed push or r re-reads it at once. The desktop is
// event-driven here, so the fallback is only a safety net, deliberately far
// slower than the view's comment cadence.
const tuiReviewBranchTTL = 5 * time.Minute

// tuiInterviewOpener is the first turn an opened review starts with: the
// desktop's INTERVIEW_OPENER.
const tuiInterviewOpener = "Take in this PR, then walk me through it."

// tuiDiffWire mirrors gitdiff.Diff.
type tuiDiffWire struct {
	Files []tuiDiffFileWire `json:"files"`
	Empty bool              `json:"empty"`
}

type tuiDiffFileWire struct {
	Path      string        `json:"path"`
	Additions int           `json:"additions"`
	Deletions int           `json:"deletions"`
	Lines     []tuiDiffLine `json:"lines"`
}

type tuiDiffLine struct {
	Old  int    `json:"old"`
	New  int    `json:"new"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// tuiReviewBranchWire mirrors the review.branch reply.
type tuiReviewBranchWire struct {
	Branch  string      `json:"branch"`
	Base    string      `json:"base"`
	URL     string      `json:"url"`
	Clipped bool        `json:"clipped"`
	Diff    tuiDiffWire `json:"diff"`
}

// tuiReviewThreadWire mirrors domain.ReviewThread, the fields the view shows.
type tuiReviewThreadWire struct {
	ID     string `json:"id"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Side   string `json:"side"`
	Body   string `json:"body"`
	Status string `json:"status"`
}

// tuiReviewFixWire mirrors contracts.ReviewFixLinked: a fix this review
// handed its findings to.
type tuiReviewFixWire struct {
	ThreadID string                 `json:"threadId"`
	Kind     string                 `json:"kind"`
	Findings []tuiReviewFindingWire `json:"findings"`
}

type tuiReviewFindingWire struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

// tuiThreadReviewWire is the slice of thread.get the review reads.
type tuiThreadReviewWire struct {
	Exists        bool                  `json:"exists"`
	Interview     bool                  `json:"interview"`
	PipelineFrom  string                `json:"pipelineFrom"`
	Messages      []tuiMessageRow       `json:"messages"`
	ReviewThreads []tuiReviewThreadWire `json:"reviewThreads"`
	ReviewFixes   []tuiReviewFixWire    `json:"reviewFixes"`
}

// tuiAnchor is the diff line a comment would attach to.
type tuiAnchor struct {
	file string
	line int
	side string
}

type tuiReviewState struct {
	tuiBase
	threadID string
	title    string
	rows     []tuiRow
	anchors  []*tuiAnchor // parallel to rows; nil where a row cannot take a comment
	open     int          // open comments on the thread
	pending  *tuiAnchor   // the anchor the open editor comments on

	// The PR interview part of the desk. interview is set when the focused
	// thread reviews a pull request; the rest apply only then.
	interview    bool
	pipelineFrom string
	branch       tuiReviewBranchWire
	findings     []tuiFinding
	fixes        []tuiReviewFixWire
	// findingKeys is parallel to rows: the finding a row shows, or "".
	findingKeys []string
	// marked are the findings selected with space for one group fix.
	marked map[string]bool
	// watchAt is when review.watch last beat.
	watchAt time.Time
	// The branch read is heavy — the reply carries the whole base diff,
	// clipped at 2MB — so it never rides the view's fast TTL. It re-reads
	// when a review.changed push or a manual reload forced it (branchForced),
	// when the focus changed, or on the long fallback. All guarded by mu,
	// because noteEvent forces it from the event path.
	branchAt       time.Time
	branchForced   bool
	branchThreadID string
}

func tuiReviewOf(m *tuiModel) *tuiReviewState {
	return tuiStateOf[tuiReviewState](m, tuiViewReview)
}

// fetchJob reads the thread, the diff and the review comments in the
// background, and lays the rows out there too so each paint only windows
// them. On a review it beats review.watch first and reads the findings; the
// branch header is gated (see branchForced) because its reply is the heavy
// one. The rows are built without the space-marks; the fold re-applies them
// on the session loop, so the job never reads the model back. The fold drops
// the result if the focus moved to another thread meanwhile.
func (st *tuiReviewState) fetchJob() tuiJob {
	id := st.threadID
	base := &st.tuiBase
	watch := st
	branch := st.branch
	// The branch gate is read here, on the loop; the job below never reads
	// the model's state.
	st.mu.Lock()
	branchDue := st.branchForced || st.branchThreadID != id || st.branchAt.IsZero() ||
		time.Since(st.branchAt) >= tuiReviewBranchTTL
	st.mu.Unlock()
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		if id == "" {
			return func(m *tuiModel) {
				st := tuiReviewOf(m)
				if st.threadID != "" {
					return // the user focused a thread meanwhile
				}
				st.rows, st.anchors, st.open = nil, nil, 0
			}
		}
		var thread tuiThreadReviewWire
		if err := c.Call(ctx, "thread.get", map[string]string{"threadId": id}, &thread); err != nil {
			return tuiViewErrJob(base, err)
		}
		findings := []tuiFinding{}
		readBranch := false
		if thread.Interview {
			// The watch keeps the daemon watching this checkout; its beat is
			// the desktop's. A failed beat is retried after the interval.
			watch.mu.Lock()
			due := time.Since(watch.watchAt) >= tuiReviewBeat
			watch.mu.Unlock()
			if due {
				if err := c.Call(ctx, "review.watch", map[string]string{"threadId": id}, nil); err != nil {
					return tuiViewErrJob(base, err)
				}
				watch.mu.Lock()
				watch.watchAt = time.Now()
				watch.mu.Unlock()
			}
			if branchDue {
				if err := c.Call(ctx, "review.branch", map[string]string{"threadId": id}, &branch); err != nil {
					return tuiViewErrJob(base, err)
				}
				readBranch = true
			}
			findings = tuiParseFindings(tuiSoloTexts(thread.Messages))
		}
		var diff tuiDiffWire
		if err := c.Call(ctx, "review.diff", map[string]string{"threadId": id}, &diff); err != nil {
			return tuiViewErrJob(base, err)
		}
		// The marks are re-applied in the fold, on the loop; the job passes nil
		// so it never reads the marked map.
		rows, anchors, findingKeys := tuiReviewRows(diff, thread, branch, findings, nil)
		open := 0
		for _, t := range thread.ReviewThreads {
			if t.Status == "open" {
				open++
			}
		}
		return func(m *tuiModel) {
			st := tuiReviewOf(m)
			if st.threadID != id {
				return // the user focused another thread meanwhile
			}
			st.interview, st.pipelineFrom = thread.Interview, thread.PipelineFrom
			st.findings, st.fixes = findings, thread.ReviewFixes
			st.rows, st.anchors, st.findingKeys, st.open = rows, anchors, findingKeys, open
			if readBranch {
				st.branch = branch
				st.mu.Lock()
				st.branchAt, st.branchForced = time.Now(), false
				st.branchThreadID = id
				st.mu.Unlock()
			}
			// The space-marks survive the rebuild: re-mark the marked rows
			// here, on the loop.
			for i, key := range findingKeys {
				if key != "" && st.marked[key] {
					st.rows[i] = tuiFindingRow(st.findingByKey(key), true)
				}
			}
			st.cursor = tuiMoveCursor(st.cursor, 0, len(st.rows))
		}
	}
}

// tuiSoloTexts is the interview agent's replies, where the findings fences
// live.
func tuiSoloTexts(messages []tuiMessageRow) []string {
	var out []string
	for _, msg := range messages {
		if msg.Author == "solo" {
			out = append(out, msg.Text)
		}
	}
	return out
}

// tuiReviewRows builds the review desk as one row slice: the branch header,
// findings and fixes on a PR interview, then the comments and the diff. Each
// diff line records its anchor so c knows which file, line and side it
// targets, and each finding row its key so f and space know which they hold.
func tuiReviewRows(diff tuiDiffWire, thread tuiThreadReviewWire, branch tuiReviewBranchWire, findings []tuiFinding, marked map[string]bool) ([]tuiRow, []*tuiAnchor, []string) {
	var rows []tuiRow
	var anchors []*tuiAnchor
	var findingKeys []string
	push := func(r tuiRow, a *tuiAnchor, key string) {
		rows = append(rows, r)
		anchors = append(anchors, a)
		findingKeys = append(findingKeys, key)
	}

	if thread.Interview {
		push(tuiReviewHeaderRow(branch), nil, "")
		push(nil, nil, "")
		push(tuiHeading("Findings"), nil, "")
		if len(findings) == 0 {
			push(tuiFaint("  none yet: the reviewer files them as it reads"), nil, "")
		}
		for _, f := range findings {
			push(tuiFindingRow(f, marked[f.Key]), nil, f.Key)
			if id, ok := fixedByFindingRow(thread.ReviewFixes, f.Key); ok {
				push(tuiText("  ↳ fixed in "+id, tuiInk{fg: tuiColFaint}), nil, "")
			}
		}
		push(nil, nil, "")
		if len(thread.ReviewFixes) > 0 {
			push(tuiHeading("Fixes"), nil, "")
			for _, fix := range thread.ReviewFixes {
				label := ""
				for _, f := range fix.Findings {
					if label == "" {
						label = firstLine(f.Title)
						if strings.TrimSpace(label) == "" {
							label = "(custom fix)"
						}
						continue
					}
					label = label + " (+more)"
					break
				}
				push(tuiText("  "+shortThreadID(fix.ThreadID)+"  ", tuiInk{fg: tuiColAccent2}).
					join(tuiText(fix.Kind+"  ", tuiInk{fg: tuiColDim}), tuiText(label, tuiInk{fg: tuiColText})), nil, "")
			}
			push(nil, nil, "")
		}
	}

	push(tuiHeading("Comments"), nil, "")
	if len(thread.ReviewThreads) == 0 {
		push(tuiFaint("  none yet: put the cursor on a diff line and press c"), nil, "")
	}
	for _, t := range thread.ReviewThreads {
		ink := tuiInk{fg: tuiColWarn}
		if t.Status != "open" {
			ink = tuiInk{fg: tuiColFaint}
		}
		where := fmt.Sprintf("%s:%d", t.File, t.Line)
		push(tuiText("  ● "+t.Status+"  ", ink).join(tuiText(where+"  ", tuiInk{fg: tuiColAccent2}),
			tuiText(firstLine(t.Body), tuiInk{fg: tuiColText})), nil, "")
	}
	push(nil, nil, "")

	if diff.Empty || len(diff.Files) == 0 {
		push(tuiFaint("no changes against HEAD"), nil, "")
		return rows, anchors, findingKeys
	}
	for _, f := range diff.Files {
		push(tuiText(f.Path, tuiInk{fg: tuiColText, bold: true}).
			join(tuiText(fmt.Sprintf("  +%d -%d", f.Additions, f.Deletions), tuiInk{fg: tuiColDim})), nil, "")
		for _, l := range f.Lines {
			row, anchor := tuiDiffRow(f.Path, l)
			push(row, anchor, "")
		}
		push(nil, nil, "")
	}
	return rows, anchors, findingKeys
}

// fixedByFindingRow reports the fix that took one finding, if any.
func fixedByFindingRow(fixes []tuiReviewFixWire, key string) (string, bool) {
	for _, fix := range fixes {
		for _, f := range fix.Findings {
			if f.Key == key {
				return shortThreadID(fix.ThreadID), true
			}
		}
	}
	return "", false
}

// tuiReviewHeaderRow is the branch line: what the thread reviews, against
// what, with the link it was opened on.
func tuiReviewHeaderRow(branch tuiReviewBranchWire) tuiRow {
	row := tuiText("branch ", tuiInk{fg: tuiColDim}).
		join(tuiText(branch.Branch, tuiInk{fg: tuiColAccent2, bold: true}))
	if branch.Base != "" {
		row = row.join(tuiText(" vs "+branch.Base, tuiInk{fg: tuiColDim}))
	}
	if branch.URL != "" {
		row = row.join(tuiText("  "+branch.URL, tuiInk{fg: tuiColFaint}))
	}
	if branch.Clipped {
		row = row.join(tuiText("  (long diff clipped)", tuiInk{fg: tuiColFaint}))
	}
	return row
}

// tuiSeverityInk tints a finding's severity bracket.
func tuiSeverityInk(severity string) tuiRGB {
	switch severity {
	case "high":
		return tuiColErr
	case "medium":
		return tuiColWarn
	case "nit":
		return tuiColDim
	}
	return tuiColText
}

// tuiDiffRow styles one diff line: additions green, deletions red, hunks in the
// accent, and the old and new line numbers in the gutter.
func tuiDiffRow(path string, l tuiDiffLine) (tuiRow, *tuiAnchor) {
	gutter := fmt.Sprintf("%5s %5s ", tuiLineNo(l.Old), tuiLineNo(l.New))
	switch l.Kind {
	case "hunk", "meta":
		return tuiText(gutter+l.Text, tuiInk{fg: tuiColAccent2}), nil
	case "add":
		return tuiText(gutter, tuiInk{fg: tuiColFaint}).
				join(tuiText("+"+l.Text, tuiInk{fg: tuiColOK})),
			&tuiAnchor{file: path, line: l.New, side: "new"}
	case "delete":
		return tuiText(gutter, tuiInk{fg: tuiColFaint}).
				join(tuiText("-"+l.Text, tuiInk{fg: tuiColErr})),
			&tuiAnchor{file: path, line: l.Old, side: "old"}
	}
	return tuiText(gutter, tuiInk{fg: tuiColFaint}).
			join(tuiText(" "+l.Text, tuiInk{fg: tuiColText})),
		&tuiAnchor{file: path, line: l.New, side: "new"}
}

func tuiLineNo(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", n)
}

// firstLine is the first line of a comment body, for the one-line list.
func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i]
		}
	}
	return s
}

func (st *tuiReviewState) render(cols, rows int) []tuiRow {
	status := st.status()
	if st.ed.on {
		status = st.ed.row()
	}
	if st.threadID == "" {
		return tuiViewFrame(cols, rows, "Review", []tuiRow{tuiFaint("select a thread in the list to review its changes")}, -1, status)
	}
	return tuiViewFrame(cols, rows, "Review · "+st.title, st.rows, st.cursor, status)
}

// comment opens the editor on the diff line under the cursor.
func (st *tuiReviewState) comment() {
	if st.cursor < 0 || st.cursor >= len(st.anchors) || st.anchors[st.cursor] == nil {
		st.say("put the cursor on a diff line to comment on it")
		return
	}
	a := *st.anchors[st.cursor]
	st.pending = &a
	st.ed.open(fmt.Sprintf("comment %s:%d", a.file, a.line), "")
}

// finding picks the findings the fix key acts on: the ones selected with
// space, else the one under the cursor.
func (st *tuiReviewState) fixGroup() []tuiFinding {
	if len(st.marked) > 0 {
		var group []tuiFinding
		for _, f := range st.findings {
			if st.marked[f.Key] {
				group = append(group, f)
			}
		}
		return group
	}
	if st.cursor >= 0 && st.cursor < len(st.findingKeys) && st.findingKeys[st.cursor] != "" {
		key := st.findingKeys[st.cursor]
		for _, f := range st.findings {
			if f.Key == key {
				return []tuiFinding{f}
			}
		}
	}
	return nil
}

// fix hands the selected findings to one piece of work: the task editor opens
// pre-filled with the brief, then the kind is asked and review.fix runs.
func (st *tuiReviewState) fix(m *tuiModel) {
	if !st.interview {
		st.say("open a pull request with o first")
		return
	}
	group := st.fixGroup()
	if len(group) == 0 {
		st.say("put the cursor on a finding, or select some with space")
		return
	}
	threadID, from := st.threadID, st.pipelineFrom
	brief := tuiFixTask(group, tuiFixReview{
		URL: st.branch.URL, Branch: st.branch.Branch, Base: st.branch.Base, Title: st.title,
	})
	m.openEditor("the fix task", brief, func(m *tuiModel, saved string) {
		task := strings.TrimSpace(saved)
		if task == "" {
			m.notify("the fix task is empty")
			return
		}
		items := []tuiPickItem{
			{"subthread — works in this review's checkout, reports back here", "subthread"},
			{"thread — its own worktree, cut from the reviewed branch", "thread"},
		}
		if from != "" {
			items = append(items, tuiPickItem{"build — back to the pipeline stage that made this branch", "build"})
		}
		m.openPicker("fix kind", items, func(m *tuiModel, kind string) {
			title := tuiFixTitle(group)
			findings := make([]tuiReviewFindingWire, len(group))
			for i, f := range group {
				findings[i] = tuiReviewFindingWire{Key: f.Key, Title: f.Title}
			}
			st.marked = map[string]bool{}
			m.startJob(tuiReviewFixJob(threadID, task, title, kind, findings))
		})
	})
}

// openRequest starts the review flow: the links, then the reviewer count, then the
// opener — whose default is the desktop's INTERVIEW_OPENER. The text is the
// batch prompt for the sibling reviews the daemon starts, and the named
// thread's own first turn is sent after the open returns, because
// reviewPrecheck refuses an open on a thread that already has a message.
func (st *tuiReviewState) openRequest(m *tuiModel) {
	if st.threadID == "" {
		st.say("select a thread first")
		return
	}
	threadID := st.threadID
	m.openPrompt("pull or merge request links (one or more, comma- or space-separated; one bad link fails the batch)", "", func(m *tuiModel, raw string) {
		links := tuiSplitLinks(raw)
		if len(links) == 0 {
			m.notify("at least one link is required")
			return
		}
		items := make([]tuiPickItem, contracts.MaxReviewAgents)
		for i := range items {
			label := fmt.Sprintf("%d reviewer", i+1)
			if i > 0 {
				label += "s"
			}
			items[i] = tuiPickItem{label, strconv.Itoa(i + 1)}
		}
		m.openPicker("reviewers reading in parallel", items, func(m *tuiModel, n string) {
			agents, _ := strconv.Atoi(n)
			m.openPrompt("opener (empty skips the first turn)", tuiInterviewOpener, func(m *tuiModel, opener string) {
				m.startJob(tuiReviewOpenJob(threadID, links, agents, opener))
			})
		})
	})
}

// tuiSplitLinks reads the links of an open prompt: comma- or
// whitespace-separated.
func tuiSplitLinks(raw string) []string {
	var out []string
	for _, link := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		if link = strings.TrimSpace(link); link != "" {
			out = append(out, link)
		}
	}
	return out
}

func (st *tuiReviewState) key(m *tuiModel, k tuiKey) bool {
	st.touch(k)
	if st.ed.on {
		if st.ed.key(k) {
			body := st.ed.value()
			anchor := st.pending
			st.ed.text, st.pending = nil, nil
			if body != "" && anchor != nil {
				threadID := st.threadID
				st.run("commenting", func(ctx context.Context, c cliCaller) (string, error) {
					err := c.Call(ctx, "review.comment", map[string]any{
						"threadId": threadID, "file": anchor.file, "line": anchor.line,
						"endLine": anchor.line, "side": anchor.side, "body": body,
					}, nil)
					return "comment added on " + anchor.file, err
				})
			}
		}
		return true
	}
	if step := tuiNav(k, 10); step != 0 {
		st.cursor = tuiMoveCursor(st.cursor, step, len(st.rows))
		return true
	}
	switch {
	case k.Kind == keyRune && k.Rune == 'o':
		st.openRequest(m)
	case k.Kind == keyRune && k.Rune == 'f':
		st.fix(m)
	case k.Kind == keyRune && k.Rune == ' ':
		if st.cursor >= 0 && st.cursor < len(st.findingKeys) && st.findingKeys[st.cursor] != "" {
			key := st.findingKeys[st.cursor]
			if st.marked == nil {
				st.marked = map[string]bool{}
			}
			if st.marked[key] {
				delete(st.marked, key)
			} else {
				st.marked[key] = true
			}
			for i, rowKey := range st.findingKeys {
				if rowKey == key {
					st.rows[i] = tuiFindingRow(st.findingByKey(key), st.marked[key])
					break
				}
			}
		}
	case k.Kind == keyRune && k.Rune == 'c':
		st.comment()
	case k.Kind == keyRune && k.Rune == 's':
		if st.threadID == "" {
			return true
		}
		if !st.confirm("submit", fmt.Sprintf("press s again to send %d open comments to the team", st.open), k) {
			return true
		}
		threadID := st.threadID
		st.run("submitting review", func(ctx context.Context, c cliCaller) (string, error) {
			err := c.Call(ctx, "review.submit", map[string]string{"threadId": threadID}, nil)
			return "review submitted", err
		})
	case k.Kind == keyRune && k.Rune == 'r':
		st.mu.Lock()
		st.branchForced = true
		st.mu.Unlock()
		tuiReloadJob(m, &st.tuiBase, st.fetchJob())
	default:
		return false
	}
	return true
}

// findingByKey is the finding a key names.
func (st *tuiReviewState) findingByKey(key string) tuiFinding {
	for _, f := range st.findings {
		if f.Key == key {
			return f
		}
	}
	return tuiFinding{}
} // tuiFindingRow is one finding's row, shared by the mark toggle so a redraw
// matches the layout job.
func tuiFindingRow(f tuiFinding, marked bool) tuiRow {
	mark := "  "
	if marked {
		mark = "▣ "
	}
	where := "the change as a whole"
	if f.File != "" {
		where = f.File
		if f.Line != 0 {
			where = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
	}
	return tuiText(mark, tuiInk{fg: tuiColAccent}).
		join(tuiText("["+f.Severity+"] ", tuiInk{fg: tuiSeverityInk(f.Severity)}),
			tuiText(f.Title+"  ", tuiInk{fg: tuiColText}),
			tuiText(where, tuiInk{fg: tuiColDim}))
}

// bind points the view at the focused thread. Moving the list cursor to another
// thread reloads the review for it.
func (st *tuiReviewState) focus(m *tuiModel) {
	id, title := "", ""
	if row, ok := m.focusRow(); ok {
		id, title = row.thread.ID, row.thread.Title
	}
	if id != st.threadID {
		st.threadID, st.title = id, title
		st.rows, st.anchors, st.open, st.cursor = nil, nil, 0, 0
		st.interview, st.pipelineFrom, st.branch = false, "", tuiReviewBranchWire{}
		st.findings, st.fixes, st.findingKeys = nil, nil, nil
		st.marked, st.watchAt = map[string]bool{}, time.Time{}
		st.mu.Lock()
		st.gate.force = true
		st.branchAt, st.branchForced, st.branchThreadID = time.Time{}, false, id
		st.mu.Unlock()
	}
}

// tuiReviewFixJob hands a group of findings to one piece of work and
// records which went where.
func tuiReviewFixJob(threadID, task, title, kind string, findings []tuiReviewFindingWire) tuiJob {
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		var res struct {
			ThreadID string `json:"threadId"`
		}
		params := map[string]any{
			"threadId": threadID, "task": task, "title": title, "kind": kind, "findings": findings,
		}
		if err := c.Call(ctx, "review.fix", params, &res); err != nil {
			return tuiNote(threadID, "review.fix: "+err.Error())
		}
		return func(m *tuiModel) {
			m.refresh = true
			m.notify("fix " + shortThreadID(res.ThreadID) + " started")
		}
	}
}

// tuiReviewOpenJob turns the thread into a PR interview and opens the
// request. The order is load-bearing: solo before the interview (the decider
// requires it), the interview before the open (reviewPrecheck requires the
// mode), and the named thread's own first turn after the open (an open
// refuses a thread with a message). The daemon starts the sibling threads of
// a batch itself, with the opener as their prompt.
func tuiReviewOpenJob(threadID string, links []string, agents int, opener string) tuiJob {
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		var st tuiThreadState
		if err := c.Call(ctx, "thread.get", map[string]string{"threadId": threadID}, &st); err != nil {
			return tuiNote(threadID, "thread.get: "+err.Error())
		}
		if st.SoloRuntime == nil {
			rt, err := tuiDefaultSoloRuntime(ctx, c)
			if err != nil {
				return tuiNote(threadID, err.Error())
			}
			params := map[string]any{"threadId": threadID, "harness": rt.Harness, "model": rt.Model, "variant": rt.Variant}
			if err := c.Call(ctx, "thread.setSolo", params, nil); err != nil {
				return tuiNote(threadID, "thread.setSolo: "+err.Error())
			}
		}
		interview := map[string]any{"threadId": threadID, "enabled": true}
		if agents > 1 {
			interview["agents"] = agents
		}
		if err := c.Call(ctx, "thread.setInterview", interview, nil); err != nil {
			return tuiNote(threadID, "thread.setInterview: "+err.Error())
		}
		opened := 1
		if len(links) == 1 {
			if err := c.Call(ctx, "review.open", map[string]any{"threadId": threadID, "url": links[0]}, nil); err != nil {
				return tuiNote(threadID, "review.open: "+err.Error())
			}
		} else {
			var res struct {
				ThreadIDs []string `json:"threadIds"`
			}
			params := map[string]any{"threadId": threadID, "urls": links, "prompt": opener}
			if err := c.Call(ctx, "review.openMany", params, &res); err != nil {
				return tuiNote(threadID, "review.openMany: "+err.Error())
			}
			opened = max(len(res.ThreadIDs), 1)
		}
		if opener != "" {
			if err := c.Call(ctx, "thread.turn.start", runTurnStartParams{ThreadID: threadID, Text: opener, Detach: true}, nil); err != nil {
				return tuiNote(threadID, "thread.turn.start: "+err.Error())
			}
		}
		return func(m *tuiModel) {
			m.refresh = true
			if opened == 1 {
				m.notify("review opened on " + shortThreadID(threadID))
				return
			}
			m.notify(fmt.Sprintf("opened %d reviews", opened))
		}
	}
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewReview,
		Title: "Review",
		Order: 30,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			st := tuiReviewOf(m)
			st.bind(ctx, c)
			st.focus(m)
			tuiLoadJob(m, &st.tuiBase, 5*time.Second, st.fetchJob())
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiReviewOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiReviewOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"↑/↓", "move"}, {"o", "open PR"}, {"f", "fix finding"}, {" ", "mark"}, {"c", "comment"}, {"s", "submit"}, {"r", "reload"}, {"←/→", "tabs"}, {"esc", "threads"},
		},
	})
}
