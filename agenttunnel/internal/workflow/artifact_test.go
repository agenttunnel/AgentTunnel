package workflow

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A stage's artifact rides on its node, and a failed stage keeps the record of
// its failure with its note.
func TestStageDoneKeepsTheStageArtifact(t *testing.T) {
	r := newTestRun(t, authExample())
	Start(r)
	StageDone(r, "d", Outcome{Report: "design", Artifact: "art-d", ArtifactHash: "h-d"})
	if nr := r.Nodes["d"]; nr.Artifact != "art-d" || nr.ArtifactHash != "h-d" {
		t.Fatalf("design artifact = %q/%q, want art-d/h-d", nr.Artifact, nr.ArtifactHash)
	}

	f := newTestRun(t, authExample())
	Start(f)
	StageDone(f, "d", Outcome{Failed: true, Note: "boom", Artifact: "art-f", ArtifactHash: "h-f"})
	if nr := f.Nodes["d"]; nr.Status != StatusFailed || nr.Artifact != "art-f" || nr.Note != "boom" {
		t.Fatalf("failed design = %+v, want its artifact kept and its note", nr)
	}
	// A retry is a new turn, so the failed attempt's record is cleared.
	if _, err := Decide(f, "d", Decision{Action: DecideRetry}); err != nil {
		t.Fatal(err)
	}
	if nr := f.Nodes["d"]; nr.Status != StatusRunning || nr.Artifact != "" {
		t.Fatalf("retried design = %+v, want running with no artifact", nr)
	}
}

// Revising a stage clears the artifacts of everything it resets, and the stage's
// next turn names the artifact that sent it back.
func TestReviseClearsArtifactsAndCitesTheSender(t *testing.T) {
	r := newTestRun(t, authExample())
	Start(r)
	StageDone(r, "d", Outcome{Report: "design", Artifact: "art-d1", ArtifactHash: "h1"})
	StageDone(r, "r", Outcome{Report: "<verdict>REVISE</verdict>", Artifact: "art-r1", ArtifactHash: "hr1"})

	d := r.Nodes["d"]
	if d.Status != StatusRunning || d.Artifact != "" || d.FeedbackFrom != "art-r1" {
		t.Fatalf("revised design = %+v, want running, its old artifact cleared, citing art-r1", d)
	}
	if rv := r.Nodes["r"]; rv.Status != StatusPending || rv.Artifact != "" {
		t.Fatalf("reset review = %+v, want pending with no artifact", rv)
	}
}

// Approving a gate records the decision as the gate's artifact, so the stages
// after it receive the decision. A revision from the gate cites the decision.
func TestGateDecisionIsTheGatesArtifact(t *testing.T) {
	r := newTestRun(t, authExample())
	Start(r)
	StageDone(r, "d", Outcome{Report: "design", Artifact: "art-d1", ArtifactHash: "h1"})
	StageDone(r, "r", Outcome{Verdict: "APPROVE", Report: "ok", Artifact: "art-r1", ArtifactHash: "hr1"})
	if r.Nodes["h"].Status != StatusWaiting {
		t.Fatalf("gate = %s, want waiting for a human", r.Nodes["h"].Status)
	}
	if _, err := Decide(r, "h", Decision{Action: DecideApprove, Artifact: "art-dec", ArtifactHash: "hdec"}); err != nil {
		t.Fatal(err)
	}
	if h := r.Nodes["h"]; h.Artifact != "art-dec" || h.ArtifactHash != "hdec" {
		t.Fatalf("approved gate = %q/%q, want the decision", h.Artifact, h.ArtifactHash)
	}
	if ia := r.Nodes["ia"]; ia.Status != StatusRunning {
		t.Fatalf("build after the gate = %s, want running", ia.Status)
	}

	v := newTestRun(t, authExample())
	Start(v)
	StageDone(v, "d", Outcome{Report: "design", Artifact: "art-d1", ArtifactHash: "h1"})
	StageDone(v, "r", Outcome{Verdict: "APPROVE", Report: "ok", Artifact: "art-r1", ArtifactHash: "hr1"})
	if _, err := Decide(v, "h", Decision{Action: DecideRevise, Text: "more detail", Artifact: "art-rev"}); err != nil {
		t.Fatal(err)
	}
	// The nearest upstream stage is the review, which takes the revision.
	if rv := v.Nodes["r"]; rv.Status != StatusRunning || rv.FeedbackFrom != "art-rev" || rv.Feedback != "more detail" {
		t.Fatalf("review after a gate revision = %+v, want it citing the decision", rv)
	}
}

// The artifact fields persist under the names the client reads.
func TestNodeRunArtifactFieldsUseWireNames(t *testing.T) {
	raw, err := json.Marshal(NodeRun{Status: StatusDone, Artifact: "art-1", ArtifactHash: "h1"})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); !strings.Contains(s, `"artifact":"art-1"`) || !strings.Contains(s, `"artifactHash":"h1"`) {
		t.Fatalf("node JSON = %s", s)
	}
}

// A human approving a capped review keeps the review's own artifact beside the
// decision, so downstream stages still receive the findings.
func TestHumanApprovalKeepsReviewArtifact(t *testing.T) {
	def := designReview()
	def.Nodes[2].MaxLoops = 1
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "d", Outcome{Report: "v1", Artifact: "art-d1", ArtifactHash: "hd1"})
	StageDone(r, "r", Outcome{Report: "<verdict>REVISE</verdict>", Artifact: "art-r1", ArtifactHash: "hr1"})
	StageDone(r, "d", Outcome{Report: "v2", Artifact: "art-d2", ArtifactHash: "hd2"})
	StageDone(r, "r", Outcome{Report: "<verdict>REVISE</verdict>", Artifact: "art-r2", ArtifactHash: "hr2"})
	if r.Nodes["r"].Status != StatusWaiting {
		t.Fatalf("capped review = %s, want waiting for a human", r.Nodes["r"].Status)
	}
	if _, err := Decide(r, "r", Decision{Action: DecideApprove, Artifact: "art-dec", ArtifactHash: "hdec"}); err != nil {
		t.Fatal(err)
	}
	nr := r.Nodes["r"]
	if nr.Artifact != "art-dec" || nr.ArtifactHash != "hdec" {
		t.Fatalf("approved review artifact = %q/%q, want the decision", nr.Artifact, nr.ArtifactHash)
	}
	if nr.StageArtifact != "art-r2" || nr.StageArtifactHash != "hr2" {
		t.Fatalf("approved review stage artifact = %q/%q, want the review's findings art-r2/hr2", nr.StageArtifact, nr.StageArtifactHash)
	}
}

// A human picking a compare candidate keeps the compare's own rationale beside
// the decision.
func TestPickKeepsCompareArtifact(t *testing.T) {
	def := Workflow{
		Nodes: []Node{
			node("p", KindPrompt), node("a", KindImplement), node("b", KindImplement),
			node("c", KindCompare), node("x", KindImplement),
		},
		Edges: []Edge{
			edge("p", "a"), edge("p", "b"), edge("a", "c"), edge("b", "c"), edge("c", "x"),
		},
	}
	r := newTestRun(t, def)
	Start(r)
	StageDone(r, "a", Outcome{Report: "a", Artifact: "art-a", ArtifactHash: "ha"})
	StageDone(r, "b", Outcome{Report: "b", Artifact: "art-b", ArtifactHash: "hb"})
	if got := actionsOf(StageDone(r, "c", Outcome{Report: "both are close", Artifact: "art-c", ArtifactHash: "hc"})); !reflect.DeepEqual(got, []string{"pause:c"}) {
		t.Fatalf("compare with no winner = %v, want a pause at the compare", got)
	}
	if _, err := Decide(r, "c", Decision{Action: DecidePick, Text: "a", Artifact: "art-pick", ArtifactHash: "hpick"}); err != nil {
		t.Fatal(err)
	}
	nr := r.Nodes["c"]
	if nr.Winner != "a" || nr.Artifact != "art-pick" || nr.ArtifactHash != "hpick" {
		t.Fatalf("picked compare = %+v, want winner a and the decision", nr)
	}
	if nr.StageArtifact != "art-c" || nr.StageArtifactHash != "hc" {
		t.Fatalf("picked compare stage artifact = %q/%q, want the compare's rationale art-c/hc", nr.StageArtifact, nr.StageArtifactHash)
	}
}
