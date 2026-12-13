package cli

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// The issues a review agent reports: a Go port of the desktop's
// lib/reviewFindings.ts. The agent writes them as one JSON array in a
// ```findings fence (the interview prompt's contract); the review view lifts
// them out of the transcript so each can be handed to a thread. Nothing else
// about a review is parsed: the prose around the fence reads as written.

// tuiFinding is one issue a review agent reported.
type tuiFinding struct {
	// Key is the issue's identity: same issue, same key — a later pass that
	// repeats a finding replaces it.
	Key      string
	Severity string
	File     string
	// Line is in the branch's version of the file; 0 when the finding is
	// about the whole file.
	Line   int
	Title  string
	Detail string
}

// tuiSeverityRank orders findings worst first.
var tuiSeverityRank = map[string]int{"high": 0, "medium": 1, "low": 2, "nit": 3}

var (
	tuiClosedFence = regexp.MustCompile("```findings[^\n]*\n([\\s\\S]*?)```")
	tuiOpenFence   = regexp.MustCompile("```findings[\\s\\S]*$")
)

// tuiRawFinding is one entry of a findings fence as the agent wrote it.
type tuiRawFinding struct {
	Severity string  `json:"severity"`
	File     string  `json:"file"`
	Line     float64 `json:"line"`
	Title    string  `json:"title"`
	Detail   string  `json:"detail"`
}

// tuiSeverityOf keeps the agent's word when it is one of the four the review
// view orders by, and otherwise reads the finding as low.
func tuiSeverityOf(v string) string {
	if _, ok := tuiSeverityRank[v]; ok {
		return v
	}
	return "low"
}

// tuiParseFindings is the findings in the given texts, oldest first and then
// worst first. A fence that is not valid JSON, or an entry with no title, is
// skipped.
func tuiParseFindings(texts []string) []tuiFinding {
	byKey := map[string]tuiFinding{}
	var order []string
	for _, text := range texts {
		for _, m := range tuiClosedFence.FindAllStringSubmatch(text, -1) {
			var list []tuiRawFinding
			if json.Unmarshal([]byte(m[1]), &list) != nil {
				continue
			}
			for _, raw := range list {
				title := strings.TrimSpace(raw.Title)
				if title == "" {
					continue
				}
				file := strings.TrimSpace(raw.File)
				line := 0
				if raw.Line > 0 && !math.IsInf(raw.Line, 0) {
					line = int(math.Floor(raw.Line))
				}
				key := fmt.Sprintf("%s:%d:%s", file, line, strings.ToLower(title))
				if _, seen := byKey[key]; !seen {
					order = append(order, key)
				}
				byKey[key] = tuiFinding{
					Key: key, Severity: tuiSeverityOf(raw.Severity), File: file,
					Line: line, Title: title, Detail: strings.TrimSpace(raw.Detail),
				}
			}
		}
	}
	out := make([]tuiFinding, 0, len(order))
	for _, key := range order {
		out = append(out, byKey[key])
	}
	sort.SliceStable(out, func(i, j int) bool {
		return tuiSeverityRank[out[i].Severity] < tuiSeverityRank[out[j].Severity]
	})
	return out
}

// tuiStripFindings is the text without its findings fences: they render as
// cards instead.
func tuiStripFindings(text string) string {
	stripped := tuiClosedFence.ReplaceAllString(text, "")
	stripped = tuiOpenFence.ReplaceAllString(stripped, "")
	stripped = tuiMultiNewline.ReplaceAllString(stripped, "\n\n")
	return strings.TrimSpace(stripped)
}

// tuiMultiNewline squeezes three or more blank-line runs into one paragraph
// break.
var tuiMultiNewline = regexp.MustCompile(`\n{3,}`)

// tuiReviewOf names the review a fix comes from.
type tuiFixReview struct {
	URL    string
	Branch string
	Base   string
	Title  string
}

// tuiFixTask is the brief a fix thread starts from, for one finding or a
// group handed to the same thread. Self-contained: the thread has not read
// the review, so it names the review it came from.
func tuiFixTask(findings []tuiFinding, review tuiFixReview) string {
	subject := review.URL
	if subject == "" {
		subject = "branch " + review.Branch
	}
	one := len(findings) == 1
	var lines []string
	if one {
		lines = append(lines, fmt.Sprintf("Resolve this issue found while reviewing %s (branch %s, compared with %s).",
			subject, review.Branch, review.Base))
	} else {
		lines = append(lines, fmt.Sprintf("Resolve these %d issues found while reviewing %s (branch %s, compared with %s).",
			len(findings), subject, review.Branch, review.Base))
	}
	if review.Title != "" {
		lines = append(lines, fmt.Sprintf("They come from the review thread %q.", review.Title))
	} else {
		lines = append(lines, "")
	}
	for i, f := range findings {
		where := "the change as a whole"
		if f.File != "" {
			where = f.File
			if f.Line != 0 {
				where = fmt.Sprintf("%s:%d", f.File, f.Line)
			}
		}
		num := ""
		if !one {
			num = fmt.Sprintf("%d. ", i+1)
		}
		lines = append(lines, "", fmt.Sprintf("%s[%s] %s", num, f.Severity, f.Title), "Where: "+where)
		if f.Detail != "" {
			lines = append(lines, "", f.Detail)
		}
	}
	if one {
		lines = append(lines, "", "Make the smallest change that fixes it, run the tests that cover it, and report what you changed.")
	} else {
		lines = append(lines, "", "Make the smallest change that fixes each one, run the tests that cover them, and report what you changed, issue by issue.")
	}
	return tuiJoinLines(lines)
}

// tuiJoinLines drops an empty line that follows another, so the brief has no
// double blank runs.
func tuiJoinLines(lines []string) string {
	var out []string
	for i, l := range lines {
		if l == "" && i > 0 && out[len(out)-1] == "" {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// tuiFixTitle is the title a fix thread is listed under.
func tuiFixTitle(findings []tuiFinding) string {
	var title string
	switch {
	case len(findings) == 1:
		title = "Fix: " + findings[0].Title
	default:
		title = fmt.Sprintf("Fix %d review findings", len(findings))
	}
	if r := []rune(title); len(r) > 80 {
		return string(r[:80])
	}
	return title
}
