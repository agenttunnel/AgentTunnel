package cli

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// tuiHLSpans is every span of row whose text is exactly text, in order.
func tuiHLSpans(row tuiRow, text string) []tuiSpan {
	var out []tuiSpan
	for _, s := range row {
		if s.text == text {
			out = append(out, s)
		}
	}
	return out
}

// tuiHLKindCheck is one expected token: its exact text and class.
type tuiHLKindCheck struct {
	text string
	kind tuiTokKind
}

func TestTUIHighlightTokenClassesPerLanguage(t *testing.T) {
	base := tuiInk{fg: tuiColText, bg: tuiColBar}
	cases := []struct {
		tag, line string
		want      []tuiHLKindCheck
	}{
		{"go", `func add(n int) int { return 42 } // sum`, []tuiHLKindCheck{
			{"func", tuiTokKeyword}, {"return", tuiTokKeyword}, {"42", tuiTokNumber}, {"// sum", tuiTokComment},
		}},
		{"go", "s := `raw` + \"two\\\"q\"", []tuiHLKindCheck{
			{"`raw`", tuiTokString}, {"\"two\\\"q\"", tuiTokString},
		}},
		{"ts", `const x: number = 0xff /* note */ + "hi"`, []tuiHLKindCheck{
			{"const", tuiTokKeyword}, {"0xff", tuiTokNumber},
			{"/* note */", tuiTokComment}, {`"hi"`, tuiTokString},
		}},
		{"javascript", "if (a) { return 'x' } // done", []tuiHLKindCheck{
			{"if", tuiTokKeyword}, {"return", tuiTokKeyword}, {"'x'", tuiTokString}, {"// done", tuiTokComment},
		}},
		{"py", `def f(x): return None  # note "quoted"`, []tuiHLKindCheck{
			{"def", tuiTokKeyword}, {"return", tuiTokKeyword}, {"None", tuiTokKeyword},
			{`# note "quoted"`, tuiTokComment},
		}},
		{"python", `n = 1_000.5 + 2`, []tuiHLKindCheck{
			{"1_000.5", tuiTokNumber}, {"2", tuiTokNumber},
		}},
		{"sh", `if [ -f "$HOME/x" ]; then echo 'ok'; fi # check`, []tuiHLKindCheck{
			{"if", tuiTokKeyword}, {"then", tuiTokKeyword}, {`"$HOME/x"`, tuiTokString},
			{"'ok'", tuiTokString}, {"fi", tuiTokKeyword}, {"# check", tuiTokComment},
		}},
		{"bash", "export N=3", []tuiHLKindCheck{
			{"export", tuiTokKeyword}, {"3", tuiTokNumber},
		}},
		{"json", `{"ok": true, "n": -1.5, "z": null}`, []tuiHLKindCheck{
			{`"ok"`, tuiTokString}, {"true", tuiTokKeyword}, {"1.5", tuiTokNumber},
			{`"z"`, tuiTokString}, {"null", tuiTokKeyword},
		}},
		{"diff", "+added line", []tuiHLKindCheck{{"+added line", tuiTokAdd}}},
		{"diff", "-removed line", []tuiHLKindCheck{{"-removed line", tuiTokDel}}},
		{"diff", "@@ -1,2 +1,3 @@", []tuiHLKindCheck{{"@@ -1,2 +1,3 @@", tuiTokHunk}}},
		{"diff", "--- a/x.go", []tuiHLKindCheck{{"--- a/x.go", tuiTokMeta}}},
		{"diff", "+++ b/x.go", []tuiHLKindCheck{{"+++ b/x.go", tuiTokMeta}}},
		{"diff", " context", []tuiHLKindCheck{{" context", tuiTokPlain}}},
	}
	for _, tc := range cases {
		lx := tuiLexerFor(tc.tag)
		if lx == nil {
			t.Fatalf("no lexer for %q", tc.tag)
		}
		row := tuiHighlightRow(tc.line, base, lx)
		if row.plain() != tc.line {
			t.Fatalf("%s: highlighting altered text: %q != %q", tc.tag, row.plain(), tc.line)
		}
		for _, want := range tc.want {
			spans := tuiHLSpans(row, want.text)
			if len(spans) != 1 {
				t.Fatalf("%s %q: want one span %q, got %d in %#v", tc.tag, tc.line, want.text, len(spans), row)
			}
			if got, wantInk := spans[0].ink, tuiTokInk(want.kind, base); got != wantInk {
				t.Fatalf("%s token %q: ink %#v, want %#v", tc.tag, want.text, got, wantInk)
			}
		}
	}
}

func TestTUIHighlightKeepsCodeBackground(t *testing.T) {
	base := tuiInk{fg: tuiColText, bg: tuiColBar}
	for _, s := range tuiHighlightRow(`return "x" // y`, base, tuiLexerFor("go")) {
		if s.ink.bg != tuiColBar {
			t.Fatalf("span %q lost the code background: %#v", s.text, s.ink)
		}
	}
}

func TestTUIHighlightUnknownLanguageIsPlainCode(t *testing.T) {
	if lx := tuiLexerFor("cobol"); lx != nil {
		t.Fatalf("unknown tag got a lexer")
	}
	if lx := tuiLexerFor(""); lx != nil {
		t.Fatalf("empty tag got a lexer")
	}
	// The fence with an unknown tag renders exactly the code rows of a fence
	// with no tag, after its label row.
	labelled := tuiMarkdownRows("```cobol\nfunc x 1\n```", 30, tuiInk{})
	bare := tuiMarkdownRows("```\nfunc x 1\n```", 30, tuiInk{})
	if len(labelled) < 1 || !reflect.DeepEqual(labelled[1:], bare) {
		t.Fatalf("unknown language changed code rows:\n%q\n%q", tuiPlainRows(labelled), tuiPlainRows(bare))
	}
}

func TestTUIHighlightFenceTagResolution(t *testing.T) {
	cases := map[string]bool{
		"Go":            true,
		"golang":        true,
		"go title=x.go": true,
		"TSX":           true,
		"python":        true,
		"zsh":           true,
		"json":          true,
		"patch":         true,
		"rust":          false,
		"":              false,
	}
	for tag, known := range cases {
		if got := tuiLexerFor(tag) != nil; got != known {
			t.Fatalf("tuiLexerFor(%q) known=%v, want %v", tag, got, known)
		}
	}
}

// tuiHLEscape matches one complete SGR sequence. Any \x1b left after removing
// them is a broken escape.
var tuiHLEscape = regexp.MustCompile("\x1b\\[[0-9;:]*m")

func TestTUIHighlightLongLineWrapsWithoutBrokenEscapes(t *testing.T) {
	const width = 18
	line := `fmt.Println("a very long string literal here", 12345, 0xFF) // trailing comment goes on`
	theme := tuiTheme{depth: tuiDepth256}
	rows := tuiMarkdownRows("```go\n"+line+"\n```", width, tuiInk{})
	if len(rows) < 3 {
		t.Fatalf("long line did not wrap: %q", tuiPlainRows(rows))
	}
	var rebuilt strings.Builder
	for i, r := range rows {
		if i == 0 {
			continue // row 0 is the "go" language label, not code
		}
		if got := r.width(); got != width {
			t.Fatalf("row %d width %d, want %d: %q", i, got, width, r.plain())
		}
		out := r.render(theme)
		if stripped := tuiHLEscape.ReplaceAllString(out, ""); strings.Contains(stripped, "\x1b") {
			t.Fatalf("row %d has a broken escape: %q", i, out)
		}
		if w := ansi.StringWidth(out); w != width {
			t.Fatalf("row %d rendered width %d, want %d", i, w, width)
		}
		rebuilt.WriteString(strings.TrimRight(strings.TrimPrefix(r.plain(), "  "), " "))
	}
	// Wrapping may trim the spaces at a break, so compare without spaces.
	if got, want := strings.ReplaceAll(rebuilt.String(), " ", ""), strings.ReplaceAll(line, " ", ""); got != want {
		t.Fatalf("wrapped text lost characters:\n got %q\nwant %q", got, want)
	}
}

func TestTUIHighlightWrapKeepsTokenInks(t *testing.T) {
	// A string split across rows keeps its string ink on both halves.
	rows := tuiMarkdownRows("```go\n\"abcdefghijklmnop\"\n```", 12, tuiInk{})
	ok := tuiTokInk(tuiTokString, tuiInk{fg: tuiColText, bg: tuiColBar})
	seen := 0
	for _, r := range rows {
		for _, s := range r {
			if strings.Contains(s.text, "abc") || strings.Contains(s.text, "mno") {
				if s.ink != ok {
					t.Fatalf("split string lost its ink: %#v", s)
				}
				seen++
			}
		}
	}
	if seen == 0 {
		t.Fatalf("string text not found in rows %q", tuiPlainRows(rows))
	}
}

func TestTUIHighlightPlainModeHasNoEscapes(t *testing.T) {
	src := "```go\nfunc main() { fmt.Println(\"hi\", 3) // c\n}\n```\n```diff\n+a\n-b\n@@ x @@\n```"
	rows := tuiMarkdownRows(src, 20, tuiInk{})
	for i, r := range rows {
		if out := r.render(tuiTheme{}); strings.Contains(out, "\x1b") {
			t.Fatalf("plain row %d has an escape: %q", i, out)
		}
	}
}

func TestTUIHighlightColoredModeEmitsSGRForTokens(t *testing.T) {
	rows := tuiMarkdownRows("```go\nreturn \"s\"\n```", 40, tuiInk{})
	out := ""
	for _, r := range rows {
		out += r.render(tuiTheme{depth: tuiDepth256})
	}
	if !strings.Contains(out, "\x1b[") {
		t.Fatalf("colored output has no SGR: %q", out)
	}
	if plain := ansi.Strip(out); !strings.Contains(plain, "return \"s\"") {
		t.Fatalf("stripped text = %q", plain)
	}
}

func TestTUIHighlightBlockCommentDoesNotSpanLines(t *testing.T) {
	// /* opens and never closes on this line: the rest of the line is comment,
	// and the next line is plain code again (the lexer is per line).
	lx := tuiLexerFor("ts")
	row := tuiHighlightRow("x /* open", tuiInk{fg: tuiColText}, lx)
	if got := tuiHLSpans(row, "/* open"); len(got) != 1 || got[0].ink != tuiTokInk(tuiTokComment, tuiInk{fg: tuiColText}) {
		t.Fatalf("unclosed block comment row = %#v", row)
	}
	next := tuiHighlightRow("const y = 1", tuiInk{fg: tuiColText}, lx)
	if got := tuiHLSpans(next, "const"); len(got) != 1 || got[0].ink.fg != tuiColAccent2 {
		t.Fatalf("next line not plain code: %#v", next)
	}
}

// A real go fence in a transcript reaches the lexer: the keyword carries the
// keyword ink while an identifier on the same line keeps plain code ink.
func TestTUIHighlightFencedGoThroughMarkdownKeepsKeywordInk(t *testing.T) {
	rows := tuiMarkdownRows("```go\nreturn value\n```", 40, tuiInk{})
	// Plain runs merge with their leading blank, so match on the trimmed text.
	span := func(word string) *tuiSpan {
		for _, row := range rows {
			for i := range row {
				if strings.TrimSpace(row[i].text) == word {
					return &row[i]
				}
			}
		}
		return nil
	}
	keyword, ident := span("return"), span("value")
	if keyword == nil || ident == nil {
		t.Fatalf("fenced go line did not split into spans: %#v", rows)
	}
	if keyword.ink.fg != tuiColAccent2 {
		t.Fatalf("keyword ink = %v, want the keyword ink %v: the fence did not reach the lexer", keyword.ink.fg, tuiColAccent2)
	}
	if ident.ink.fg != tuiColText {
		t.Fatalf("identifier ink = %v, want plain code ink %v", ident.ink.fg, tuiColText)
	}
}
