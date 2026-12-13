package workflow

import (
	"reflect"
	"strings"
	"testing"
)

func TestExprEvaluates(t *testing.T) {
	vars := map[string]string{"design.risk": "high", "design.score": "10", "task": "auth", "n.flag": "false", "n.empty": ""}
	cases := []struct {
		src  string
		want bool
	}{
		{`design.risk == "high"`, true},
		{`design.risk != "high"`, false},
		{`design.risk == "high" && task == "auth"`, true},
		{`design.risk == "low" || task == "auth"`, true},
		// && binds tighter than ||: false && true || true is true.
		{`design.risk == "low" && task == "auth" || task == "auth"`, true},
		{`!(design.risk == "low")`, true},
		{`!design.risk == "high"`, false}, // ! applies to the comparison's left value only when parenthesised
		{`design.score > 9`, true},        // numeric: 10 > 9
		{`design.score < "9"`, false},     // both numeric: 10 < 9 is false
		{`design.risk < "zebra"`, true},   // lexical: "high" < "zebra"
		{`contains(design.risk, "ig")`, true},
		{`contains(task, "x")`, false},
		{`n.flag`, false},  // bare "false" is false
		{`n.empty`, false}, // bare empty is false
		{`design.risk`, true},
		{`missing.var == ""`, true}, // unset reads as empty
		{`(design.risk == "high") == "true"`, true},
		{`"a" == "a"`, true},
	}
	for _, tc := range cases {
		e, err := ParseExpr(tc.src)
		if err != nil {
			t.Errorf("ParseExpr(%q): %v", tc.src, err)
			continue
		}
		if got := e.Eval(vars); got != tc.want {
			t.Errorf("%q = %v, want %v", tc.src, got, tc.want)
		}
	}
}

func TestExprRefsAreSortedAndUnique(t *testing.T) {
	e, err := ParseExpr(`b.x == a.y && a.y != input.tone || contains(c.z, "q")`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a.y", "b.x", "c.z", "input.tone"}
	if got := e.Refs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Refs = %v, want %v", got, want)
	}
}

func TestExprParseErrors(t *testing.T) {
	for _, src := range []string{``, `a ==`, `a == "unterminated`, `(a == b`, `a = b`, `contains(a)`, `a == b c`, `1.2.3 == x`, `a && || b`} {
		if _, err := ParseExpr(src); err == nil {
			t.Errorf("ParseExpr(%q) was accepted", src)
		}
	}
}

func TestRenderFillsRefsAndBlanksUnset(t *testing.T) {
	vars := map[string]string{"task": "login", "design.risk": "high"}
	got := Render("Task {{task}}; risk {{ design.risk }}; gone [{{review.verdict}}]", vars)
	if got != "Task login; risk high; gone []" {
		t.Fatalf("Render = %q", got)
	}
	if refs := RenderRefs("{{task}} and {{input.tone}}"); !reflect.DeepEqual(refs, []string{"task", "input.tone"}) {
		t.Fatalf("RenderRefs = %v", refs)
	}
}

func TestParseVarsLastTagWins(t *testing.T) {
	reply := strings.Join([]string{
		`Summary. <var name="risk">low</var>`,
		`<var name="files">3</var> then <var name="risk">  high  </var>`,
		`<var name="Bad Name">x</var> <var name="ok-1">multi` + "\n" + `line</var>`,
	}, "\n")
	got := ParseVars(reply)
	want := map[string]string{"risk": "high", "files": "3", "ok-1": "multi\nline"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseVars = %v, want %v", got, want)
	}
}
