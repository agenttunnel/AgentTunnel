package cli

import "strings"

// Fenced code is colored by a small hand-written lexer per language family:
// keywords, strings, comments and numbers, and for diffs the line kind. It
// runs once per source line when the block is wrapped, and its output is
// memoized with the rest of the block. The lexer only sees one line at a
// time, so a /* block comment */ that spans lines is colored only on the
// lines where it opens and closes.

// tuiTokKind is the class of one token in a highlighted line.
type tuiTokKind int

const (
	tuiTokPlain tuiTokKind = iota
	tuiTokKeyword
	tuiTokString
	tuiTokComment
	tuiTokNumber
	tuiTokHunk // diff @@ header
	tuiTokAdd  // diff added line
	tuiTokDel  // diff removed line
	tuiTokMeta // diff file and index headers
)

// tuiLexer describes one language. A nil *tuiLexer means "no highlighting".
type tuiLexer struct {
	keywords    map[string]bool
	lineComment string // "//", "#", or "" for none
	blockOpen   bool   // true when /* ... */ comments close on the same line
	quotes      string // bytes that open a string literal
	diff        bool   // line-kind highlighting instead of tokens
}

// tuiLexers maps every accepted fence tag to its lexer. Tags are matched
// lowercase; see tuiLexerFor.
var tuiLexers = func() map[string]*tuiLexer {
	words := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, w := range strings.Fields(s) {
			m[w] = true
		}
		return m
	}
	goLexer := &tuiLexer{
		keywords: words(`break case chan const continue default defer else fallthrough
			for func go goto if import interface map package range return select
			struct switch type var true false nil iota`),
		lineComment: "//", blockOpen: true, quotes: "\"'`",
	}
	jsLexer := &tuiLexer{
		keywords: words(`async await break case catch class const continue debugger
			default delete do else enum export extends false finally for function if
			implements import in instanceof interface let new null of private protected
			public readonly return static super switch this throw true try type typeof
			undefined var void while with yield as from`),
		lineComment: "//", blockOpen: true, quotes: "\"'`",
	}
	pyLexer := &tuiLexer{
		keywords: words(`and as assert async await break class continue def del elif
			else except False finally for from global if import in is lambda None
			nonlocal not or pass raise return True try while with yield`),
		lineComment: "#", quotes: "\"'",
	}
	shLexer := &tuiLexer{
		keywords: words(`if then else elif fi case esac for while until do done in
			function select return exit local export readonly declare unset shift
			source alias eval exec set`),
		lineComment: "#", quotes: "\"'",
	}
	jsonLexer := &tuiLexer{
		keywords: words(`true false null`),
		quotes:   "\"",
	}
	diffLexer := &tuiLexer{diff: true}

	m := map[string]*tuiLexer{}
	add := func(lx *tuiLexer, tags ...string) {
		for _, t := range tags {
			m[t] = lx
		}
	}
	add(goLexer, "go", "golang")
	add(jsLexer, "ts", "typescript", "tsx", "js", "javascript", "jsx", "mjs", "cjs")
	add(pyLexer, "py", "python")
	add(shLexer, "sh", "bash", "shell", "zsh")
	add(jsonLexer, "json")
	add(diffLexer, "diff", "patch")
	return m
}()

// tuiLexerFor is the lexer for a fence tag such as "go" or "Go title=x", or
// nil when the tag is empty or unknown. Only the first word of the tag counts.
func tuiLexerFor(tag string) *tuiLexer {
	fields := strings.Fields(tag)
	if len(fields) == 0 {
		return nil
	}
	return tuiLexers[strings.ToLower(fields[0])]
}

// tuiTokInk is the ink for a token of kind, built from base so the code
// background survives. Plain tokens keep base exactly.
func tuiTokInk(kind tuiTokKind, base tuiInk) tuiInk {
	fg := base.fg
	switch kind {
	case tuiTokKeyword:
		fg = tuiColAccent2
	case tuiTokString, tuiTokAdd:
		fg = tuiColOK
	case tuiTokComment, tuiTokMeta:
		fg = tuiColFaint
	case tuiTokNumber:
		fg = tuiColWarn
	case tuiTokHunk:
		fg = tuiColAccent
	case tuiTokDel:
		fg = tuiColErr
	}
	base.fg = fg
	return base
}

// tuiHighlightRow is one line of code as spans of base's background with a
// token ink each. A nil lexer returns the line as a single plain span, the
// same row fenced code has always been.
func tuiHighlightRow(line string, base tuiInk, lx *tuiLexer) tuiRow {
	if lx == nil || line == "" {
		return tuiText(line, base)
	}
	if lx.diff {
		return tuiLexDiff(line, base)
	}
	var out tuiRow
	// plainStart is where the unstyled run that precedes the next token begins.
	plainStart := 0
	token := func(start, end int, kind tuiTokKind) {
		if start > plainStart {
			out = append(out, tuiSpan{text: line[plainStart:start], ink: base})
		}
		out = append(out, tuiSpan{text: line[start:end], ink: tuiTokInk(kind, base)})
		plainStart = end
	}
	i := 0
	for i < len(line) {
		c := line[i]
		switch {
		case lx.lineComment != "" && strings.HasPrefix(line[i:], lx.lineComment):
			token(i, len(line), tuiTokComment)
			i = len(line)
		case lx.blockOpen && strings.HasPrefix(line[i:], "/*"):
			end := len(line)
			if k := strings.Index(line[i+2:], "*/"); k >= 0 {
				end = i + 2 + k + 2
			}
			token(i, end, tuiTokComment)
			i = end
		case strings.IndexByte(lx.quotes, c) >= 0:
			end := tuiScanString(line, i)
			token(i, end, tuiTokString)
			i = end
		case c >= '0' && c <= '9':
			end := tuiScanNumber(line, i)
			token(i, end, tuiTokNumber)
			i = end
		case tuiIdentByte(c):
			end := i
			for end < len(line) && tuiIdentByte(line[end]) {
				end++
			}
			if lx.keywords[line[i:end]] {
				token(i, end, tuiTokKeyword)
			}
			i = end
		default:
			i++
		}
	}
	if plainStart < len(line) {
		out = append(out, tuiSpan{text: line[plainStart:], ink: base})
	}
	return out
}

// tuiLexDiff colors one diff line by its kind. Headers that start with "+++"
// or "---" are file names, not additions or deletions.
func tuiLexDiff(line string, base tuiInk) tuiRow {
	kind := tuiTokPlain
	switch {
	case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"),
		strings.HasPrefix(line, "diff "), strings.HasPrefix(line, "index "):
		kind = tuiTokMeta
	case strings.HasPrefix(line, "@@"):
		kind = tuiTokHunk
	case strings.HasPrefix(line, "+"):
		kind = tuiTokAdd
	case strings.HasPrefix(line, "-"):
		kind = tuiTokDel
	}
	return tuiRow{{text: line, ink: tuiTokInk(kind, base)}}
}

// tuiScanString is the index just past the string literal that opens at i. A
// backslash escapes the next byte; an unclosed literal runs to the line end.
func tuiScanString(line string, i int) int {
	quote := line[i]
	for j := i + 1; j < len(line); j++ {
		switch line[j] {
		case '\\':
			j++
		case quote:
			return j + 1
		}
	}
	return len(line)
}

// tuiScanNumber is the index just past the number that starts at i. It takes
// letters, digits and underscores so 0x1F and 1_000 read whole, and a dot only
// when a digit follows it, so a method call like 1.String() stays apart.
func tuiScanNumber(line string, i int) int {
	j := i
	for j < len(line) {
		c := line[j]
		switch {
		case tuiIdentByte(c):
			j++
		case c == '.' && j+1 < len(line) && line[j+1] >= '0' && line[j+1] <= '9':
			j++
		default:
			return j
		}
	}
	return j
}

// tuiIdentByte is a byte that can sit inside an identifier or a number.
func tuiIdentByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}
