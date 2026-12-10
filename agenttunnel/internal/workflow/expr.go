package workflow

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// The condition language, in full:
//
//	expr   := or
//	or     := and ("||" and)*
//	and    := unary ("&&" unary)*
//	unary  := "!" unary | cmp
//	cmp    := value (("=="|"!="|"<"|"<="|">"|">=") value)?
//	value  := ref | "string" | number | "(" expr ")" | contains(value, value)
//
// Values are strings. < <= > >= compare numerically when both sides parse as
// numbers and lexically otherwise. A bare value is true when it is non-empty and
// not "false". A ref is a run variable: task, input.<name>, or <key>.<var>. A ref
// that was never set reads as the empty string.

// Expr is a parsed condition.
type Expr struct {
	root exprNode
	refs []string
}

// ParseExpr parses a condition, or reports the first syntax error.
func ParseExpr(src string) (*Expr, error) {
	p := &parser{toks: nil}
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	p.toks = toks
	root, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("unexpected %q", p.toks[p.pos].text)
	}
	seen := map[string]bool{}
	var refs []string
	collectRefs(root, func(name string) {
		if !seen[name] {
			seen[name] = true
			refs = append(refs, name)
		}
	})
	sort.Strings(refs)
	return &Expr{root: root, refs: refs}, nil
}

// Eval reports whether the condition holds for vars.
func (e *Expr) Eval(vars map[string]string) bool {
	return truth(e.root.eval(vars))
}

// Refs lists the variables the condition reads, sorted and without repeats.
func (e *Expr) Refs() []string {
	return append([]string(nil), e.refs...)
}

var renderRe = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.\-]+)\s*\}\}`)

// Render fills {{ref}} in text from vars. A ref that was never set becomes "".
func Render(text string, vars map[string]string) string {
	return renderRe.ReplaceAllStringFunc(text, func(m string) string {
		return vars[renderRe.FindStringSubmatch(m)[1]]
	})
}

// RenderRefs lists the variables a template reads.
func RenderRefs(text string) []string {
	var out []string
	for _, m := range renderRe.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

var varTagRe = regexp.MustCompile(`(?s)<var\s+name="([A-Za-z][A-Za-z0-9_-]*)"\s*>(.*?)</var>`)

// ParseVars returns the variables a reply sets with <var name="x">value</var>.
// When a name appears more than once, the last tag wins.
func ParseVars(reply string) map[string]string {
	out := map[string]string{}
	for _, m := range varTagRe.FindAllStringSubmatch(reply, -1) {
		out[m[1]] = strings.TrimSpace(m[2])
	}
	return out
}

// --- lexer ---

type tokKind int

const (
	tIdent tokKind = iota
	tString
	tNumber
	tOp
)

type token struct {
	kind tokKind
	text string
}

func lex(src string) ([]token, error) {
	var out []token
	rs := []rune(src)
	for i := 0; i < len(rs); {
		r := rs[i]
		switch {
		case unicode.IsSpace(r):
			i++
		case r == '"':
			j := i + 1
			var b strings.Builder
			for ; j < len(rs) && rs[j] != '"'; j++ {
				if rs[j] == '\\' && j+1 < len(rs) {
					j++
				}
				b.WriteRune(rs[j])
			}
			if j >= len(rs) {
				return nil, errors.New("unterminated string")
			}
			out = append(out, token{tString, b.String()})
			i = j + 1
		case unicode.IsDigit(r):
			j := i
			for j < len(rs) && (unicode.IsDigit(rs[j]) || rs[j] == '.') {
				j++
			}
			num := string(rs[i:j])
			if _, err := strconv.ParseFloat(num, 64); err != nil {
				return nil, fmt.Errorf("bad number %q", num)
			}
			out = append(out, token{tNumber, num})
			i = j
		case unicode.IsLetter(r) || r == '_':
			j := i
			for j < len(rs) && (unicode.IsLetter(rs[j]) || unicode.IsDigit(rs[j]) || rs[j] == '_' || rs[j] == '-' || rs[j] == '.') {
				j++
			}
			out = append(out, token{tIdent, string(rs[i:j])})
			i = j
		default:
			two := ""
			if i+1 < len(rs) {
				two = string(rs[i : i+2])
			}
			switch two {
			case "&&", "||", "==", "!=", "<=", ">=":
				out = append(out, token{tOp, two})
				i += 2
				continue
			}
			switch r {
			case '!', '<', '>', '(', ')', ',':
				out = append(out, token{tOp, string(r)})
				i++
			default:
				return nil, fmt.Errorf("unexpected character %q", r)
			}
		}
	}
	return out, nil
}

// --- parser ---

type parser struct {
	toks []token
	pos  int
}

func (p *parser) peek() (token, bool) {
	if p.pos >= len(p.toks) {
		return token{}, false
	}
	return p.toks[p.pos], true
}

func (p *parser) isOp(op string) bool {
	t, ok := p.peek()
	return ok && t.kind == tOp && t.text == op
}

func (p *parser) expect(op string) error {
	if !p.isOp(op) {
		return fmt.Errorf("expected %q", op)
	}
	p.pos++
	return nil
}

func (p *parser) parseOr() (exprNode, error) {
	l, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.isOp("||") {
		p.pos++
		r, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l = orNode{l, r}
	}
	return l, nil
}

func (p *parser) parseAnd() (exprNode, error) {
	l, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.isOp("&&") {
		p.pos++
		r, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l = andNode{l, r}
	}
	return l, nil
}

func (p *parser) parseUnary() (exprNode, error) {
	if p.isOp("!") {
		p.pos++
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return notNode{x}, nil
	}
	return p.parseCmp()
}

var cmpOps = map[string]bool{"==": true, "!=": true, "<": true, "<=": true, ">": true, ">=": true}

func (p *parser) parseCmp() (exprNode, error) {
	l, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	t, ok := p.peek()
	if !ok || t.kind != tOp || !cmpOps[t.text] {
		return l, nil
	}
	p.pos++
	r, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	return cmpNode{t.text, l, r}, nil
}

func (p *parser) parseValue() (exprNode, error) {
	t, ok := p.peek()
	if !ok {
		return nil, errors.New("expected a value")
	}
	switch t.kind {
	case tString, tNumber:
		p.pos++
		return litNode{t.text}, nil
	case tIdent:
		p.pos++
		if t.text == "contains" && p.isOp("(") {
			p.pos++
			a, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			if err := p.expect(","); err != nil {
				return nil, err
			}
			b, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			if err := p.expect(")"); err != nil {
				return nil, err
			}
			return containsNode{a, b}, nil
		}
		return refNode{t.text}, nil
	case tOp:
		if t.text == "(" {
			p.pos++
			x, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if err := p.expect(")"); err != nil {
				return nil, err
			}
			return x, nil
		}
	}
	return nil, fmt.Errorf("unexpected %q", t.text)
}

// --- evaluation ---

// val is a value in a condition: a string, or a boolean from a sub-condition.
type val struct {
	s      string
	b      bool
	isBool bool
}

func (v val) str() string {
	if v.isBool {
		if v.b {
			return "true"
		}
		return "false"
	}
	return v.s
}

func truth(v val) bool {
	if v.isBool {
		return v.b
	}
	return v.s != "" && v.s != "false"
}

type exprNode interface {
	eval(vars map[string]string) val
}

type orNode struct{ l, r exprNode }
type andNode struct{ l, r exprNode }
type notNode struct{ x exprNode }
type cmpNode struct {
	op   string
	l, r exprNode
}
type containsNode struct{ a, b exprNode }
type litNode struct{ s string }
type refNode struct{ name string }

func (n orNode) eval(v map[string]string) val {
	return val{b: truth(n.l.eval(v)) || truth(n.r.eval(v)), isBool: true}
}

func (n andNode) eval(v map[string]string) val {
	return val{b: truth(n.l.eval(v)) && truth(n.r.eval(v)), isBool: true}
}

func (n notNode) eval(v map[string]string) val {
	return val{b: !truth(n.x.eval(v)), isBool: true}
}

func (n cmpNode) eval(v map[string]string) val {
	l := n.l.eval(v).str()
	r := n.r.eval(v).str()
	lf, lerr := strconv.ParseFloat(l, 64)
	rf, rerr := strconv.ParseFloat(r, 64)
	numeric := lerr == nil && rerr == nil
	var c int
	if numeric {
		switch {
		case lf < rf:
			c = -1
		case lf > rf:
			c = 1
		}
	} else {
		c = strings.Compare(l, r)
	}
	var ok bool
	switch n.op {
	case "==":
		ok = c == 0
	case "!=":
		ok = c != 0
	case "<":
		ok = c < 0
	case "<=":
		ok = c <= 0
	case ">":
		ok = c > 0
	case ">=":
		ok = c >= 0
	}
	return val{b: ok, isBool: true}
}

func (n containsNode) eval(v map[string]string) val {
	return val{b: strings.Contains(n.a.eval(v).str(), n.b.eval(v).str()), isBool: true}
}

func (n litNode) eval(map[string]string) val { return val{s: n.s} }

func (n refNode) eval(v map[string]string) val { return val{s: v[n.name]} }

// collectRefs visits every variable name a parsed condition reads.
func collectRefs(n exprNode, visit func(string)) {
	switch x := n.(type) {
	case orNode:
		collectRefs(x.l, visit)
		collectRefs(x.r, visit)
	case andNode:
		collectRefs(x.l, visit)
		collectRefs(x.r, visit)
	case notNode:
		collectRefs(x.x, visit)
	case cmpNode:
		collectRefs(x.l, visit)
		collectRefs(x.r, visit)
	case containsNode:
		collectRefs(x.a, visit)
		collectRefs(x.b, visit)
	case refNode:
		visit(x.name)
	}
}
