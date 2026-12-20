package workflow

import (
	"encoding/json"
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

// Approving a gate records the decision on the gate, so the stages after it
// receive the decision. A revision from the gate cites the decision.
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
	if h := r.Nodes["h"]; h.Decision != "art-dec" || h.DecisionHash != "hdec" || h.Artifact != "" {
		t.Fatalf("approved gate = artifact %q, decision %q/%q; want the decision alone", h.Artifact, h.Decision, h.DecisionHash)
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

// Approving a review keeps the review's report as its artifact and records the
// decision beside it, so the next stage still reads the findings that were
// signed off. A revision clears both.
func TestApproveKeepsTheReviewOutput(t *testing.T) {
	r := newTestRun(t, authExample())
	Start(r)
	StageDone(r, "d", Outcome{Report: "design", Artifact: "art-d1", ArtifactHash: "h1"})
	StageDone(r, "r", Outcome{Report: "two findings", Artifact: "art-r1", ArtifactHash: "hr1"})
	if rv := r.Nodes["r"]; rv.Status != StatusWaiting {
		t.Fatalf("review = %s, want waiting for a decision", rv.Status)
	}
	if _, err := Decide(r, "r", Decision{Action: DecideApprove, Artifact: "art-dec", ArtifactHash: "hdec"}); err != nil {
		t.Fatal(err)
	}
	rv := r.Nodes["r"]
	if rv.Status != StatusDone || rv.Artifact != "art-r1" || rv.ArtifactHash != "hr1" {
		t.Fatalf("approved review = %+v, want its report artifact kept", rv)
	}
	if rv.Decision != "art-dec" || rv.DecisionHash != "hdec" {
		t.Fatalf("approved review decision = %q/%q, want art-dec/hdec", rv.Decision, rv.DecisionHash)
	}
	if _, err := Decide(r, "r", Decision{Action: DecideRevise, Text: "again"}); err == nil {
		t.Fatal("a done review should not take a revision")
	}
}
