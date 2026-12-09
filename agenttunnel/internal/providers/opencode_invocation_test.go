package providers

import (
	"reflect"
	"slices"
	"testing"
)

// `opencode run` has no --variant flag: it prints its help and exits 1. A
// variant rides the model slug instead, as provider/model#variant.
func TestOpenCodeInvocationPutsTheVariantOnTheModel(t *testing.T) {
	cs, err := openCodeInvocation(SessionSpec{Prompt: "fix it", Model: "cai/glm-5-4", Variant: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cs.Args, "-m") || !slices.Contains(cs.Args, "cai/glm-5-4#high") {
		t.Fatalf("args = %v, want -m cai/glm-5-4#high", cs.Args)
	}
	if slices.Contains(cs.Args, "--variant") {
		t.Fatalf("args = %v, opencode has no --variant flag", cs.Args)
	}
}

func TestOpenCodeInvocationKeepsThePlainModelWithoutAVariant(t *testing.T) {
	cs, err := openCodeInvocation(SessionSpec{Prompt: "fix it", Model: "cai/glm-5-4"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"run", "-m", "cai/glm-5-4", "--auto", "--format", "json", "--thinking", "fix it"}
	if !reflect.DeepEqual(cs.Args, want) {
		t.Fatalf("args = %v, want %v", cs.Args, want)
	}
}

// A variant the model does not define fails the run, and a slug that already
// names one is the user's more specific choice.
func TestOpenCodeInvocationKeepsTheVariantTheModelNames(t *testing.T) {
	cs, err := openCodeInvocation(SessionSpec{Prompt: "fix it", Model: "cai/glm-5-4#low", Variant: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cs.Args, "cai/glm-5-4#low") {
		t.Fatalf("args = %v, want -m cai/glm-5-4#low", cs.Args)
	}
}
