package transport

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// setStageText keeps text under key in a thread's shared context, as a stage's
// turn would.
func (f *wtFixture) setStageText(id contracts.ThreadID, key, text string) {
	f.t.Helper()
	if err := f.eng.Dispatch(f.ctx, contracts.Command{
		ID: f.disp.nextID(), Type: contracts.CmdSharedContextSet, ThreadID: id,
		SharedContext: &contracts.SharedContextSet{Key: key, Value: text},
	}); err != nil {
		f.t.Fatal(err)
	}
}

// agentSays appends an agent's reply to a thread, the way a finished turn does.
func (f *wtFixture) agentSays(id contracts.ThreadID, text string) {
	f.t.Helper()
	if err := f.eng.Dispatch(f.ctx, contracts.Command{
		ID: f.disp.nextID(), Type: contracts.CmdMessageAppend, ThreadID: id,
		Message: &contracts.MessageSent{MessageID: f.disp.nextID(), Author: "agent", Text: text},
	}); err != nil {
		f.t.Fatal(err)
	}
}

// ledgerArtifacts reads a ledger the test names, failing on error.
func (f *wtFixture) ledgerArtifacts(ledger string) artifact.Ledger {
	f.t.Helper()
	l, err := f.disp.artifacts.List(ledger)
	if err != nil {
		f.t.Fatal(err)
	}
	return l
}

// artifactOfKind returns the one artifact of kind in l.
func (f *wtFixture) artifactOfKind(l artifact.Ledger, kind artifact.Kind) artifact.Artifact {
	f.t.Helper()
	var found []artifact.Artifact
	for _, a := range l.Artifacts {
		if a.Kind == kind {
			found = append(found, a)
		}
	}
	if len(found) != 1 {
		f.t.Fatalf("%d %s artifacts in ledger %s, want 1", len(found), kind, l.ID)
	}
	return found[0]
}

// artifactPipelineFixture is a plan thread in a git project, with the turn
// harness wired and an artifact store open.
func artifactPipelineFixture(t *testing.T) (*wtFixture, contracts.ThreadID) {
	t.Helper()
	f := newWorktreeFixture(t)
	f.withTurns()
	f.disp.artifacts = openArtifactStore(t)
	plan := f.createThread("Cache the index", false)
	f.mustCall("thread.setPlan", map[string]any{"threadId": plan, "runtimes": []map[string]any{{"harness": "opencode"}}})
	f.setStageText(plan, planContextKey, "# Cache the index\n## Steps\n1. Add the cache.")
	return f, plan
}

// A plan, the build that implements it, and the review of that build, with the
// review sending a finding back: one ledger that verifies, each stage's inputs
// are exactly what was delivered to it, and the handoff turns name what they carry.
func TestPipelineHandoffsCarryVerifiedArtifacts(t *testing.T) {
	f, plan := artifactPipelineFixture(t)
	ledger := string(plan)

	out := f.mustCall("pipeline.advance", map[string]any{"threadId": plan}).(map[string]any)
	build := out["threadId"].(contracts.ThreadID)
	planArt := f.artifactOfKind(f.ledgerArtifacts(ledger), artifact.KindPlan)
	if planArt.Body != "# Cache the index\n## Steps\n1. Add the cache." || planArt.Author != "agent" || len(planArt.Inputs) != 0 {
		t.Fatalf("plan artifact = %+v", planArt)
	}
	st := f.received(build, planArt.ID)
	if !strings.Contains(st.Messages[0].Text, planArt.Hash) || !strings.Contains(st.Messages[0].Text, "1. Add the cache.") {
		t.Fatalf("the build's turn does not name the plan's hash and carry its content: %q", st.Messages[0].Text)
	}

	// The build finishes: its reply is its output, and the review gets it.
	f.agentSays(build, "Added the cache in cache.go.")
	out = f.mustCall("pipeline.advance", map[string]any{"threadId": build, "harness": "opencode"}).(map[string]any)
	review := out["threadId"].(contracts.ThreadID)
	buildArt := f.artifactOfKind(f.ledgerArtifacts(ledger), artifact.KindImplement)
	if !strings.Contains(buildArt.Body, "Added the cache in cache.go.") || !slices.Equal(buildArt.Inputs, []string{planArt.ID}) {
		t.Fatalf("build artifact = %+v, want its reply with the plan as its input", buildArt)
	}
	rt := f.received(review, buildArt.ID)
	if !strings.Contains(rt.Messages[0].Text, "Added the cache in cache.go.") || !strings.Contains(rt.Messages[0].Text, reviewOpener) {
		t.Fatalf("the review's turn = %q, want the opener and the build's report", rt.Messages[0].Text)
	}

	// The review replies with its findings; sending them back also records the
	// person's words as a decision. Both go to the build.
	reviewReply := "cache.go: evict on write"
	f.agentSays(review, reviewReply)
	f.mustCall("pipeline.return", map[string]any{"threadId": review, "text": "Fix the cache eviction"})
	back := f.received(build, "Fix the cache eviction")
	l := f.ledgerArtifacts(ledger)
	reviewArt := f.artifactOfKind(l, artifact.KindReview)
	if reviewArt.Author != "agent" || !slices.Equal(reviewArt.Inputs, []string{buildArt.ID}) || reviewArt.Body != reviewReply {
		t.Fatalf("review artifact = %+v, want the review's reply with the build as its input", reviewArt)
	}
	decisionArt := f.artifactOfKind(l, artifact.KindDecision)
	if decisionArt.Author != "user" || !slices.Equal(decisionArt.Inputs, []string{buildArt.ID}) || decisionArt.Body != "Fix the cache eviction" {
		t.Fatalf("decision artifact = %+v, want the person's send-back text", decisionArt)
	}
	returned := back.Messages[len(back.Messages)-1].Text
	if !strings.Contains(returned, reviewArt.ID) || !strings.Contains(returned, decisionArt.ID) {
		t.Fatalf("the build's return turn does not name the review artifact %s and the decision %s: %q", reviewArt.ID, decisionArt.ID, returned)
	}

	// The chain holds: four artifacts, three deliveries, and each delivery went to
	// the thread that its next artifact came from.
	if v := f.disp.artifacts.Verify(ledger, nil); !v.OK || v.Records != 7 {
		t.Fatalf("verify = %+v, want seven verified records", v)
	}
	want := []struct {
		thread contracts.ThreadID
		arts   []string
	}{
		{build, []string{planArt.ID}},
		{review, []string{buildArt.ID}},
		{build, []string{reviewArt.ID, decisionArt.ID}},
	}
	if len(l.Deliveries) != len(want) {
		t.Fatalf("deliveries = %+v, want %d", l.Deliveries, len(want))
	}
	for i, w := range want {
		if dl := l.Deliveries[i]; dl.ThreadID != string(w.thread) || !slices.Equal(dl.Artifacts, w.arts) {
			t.Fatalf("delivery %d = to %s %v, want to %s %v", i, dl.ThreadID, dl.Artifacts, w.thread, w.arts)
		}
	}
	if ledgerOf, _ := f.disp.artifacts.LedgerOf(string(review)); ledgerOf != ledger {
		t.Fatalf("the review records in ledger %q, want the plan's %q", ledgerOf, ledger)
	}
	// Each stage's readable copy sits in its own thread's folder.
	for _, c := range []struct {
		thread contracts.ThreadID
		a      artifact.Artifact
	}{{build, buildArt}, {review, reviewArt}} {
		copy := f.copyPath(string(c.thread), c.a, "md")
		if _, err := os.Stat(copy); err != nil {
			t.Fatalf("no readable copy of %s in its thread's folder: %v", c.a.ID, err)
		}
	}
}

// A design hands its artifact to the plan it opens, and the plan's first turn
// names it. The plan's ledger is the design's.
func TestDesignHandsItsArtifactToThePlan(t *testing.T) {
	f := newPlainWorkflowFixture(t)
	f.withTurns()
	f.disp.artifacts = openArtifactStore(t)
	design := f.createThread("Queue", false)
	f.setDesign(design, "# Queue\n- api -> worker")

	out := f.mustCall("pipeline.advance", map[string]any{"threadId": design}).(map[string]any)
	plan := out["threadId"].(contracts.ThreadID)
	da := f.artifactOfKind(f.ledgerArtifacts(string(design)), artifact.KindDesign)
	if da.Body != "# Queue\n- api -> worker" || len(da.Inputs) != 0 {
		t.Fatalf("design artifact = %+v", da)
	}
	st := f.received(plan, da.ID)
	if !strings.Contains(st.Messages[0].Text, "Turn this design into a plan") || !strings.Contains(st.Messages[0].Text, "- api -> worker") {
		t.Fatalf("the plan's turn = %q", st.Messages[0].Text)
	}
	if got, _ := f.disp.artifacts.LedgerOf(string(plan)); got != string(design) {
		t.Fatalf("the plan records in ledger %q, want the design's %q", got, design)
	}
}

// artifact.list strips the body and the patch, and keeps the sizes and the file
// list of the changes.
func TestArtifactRowDropsBodyAndPatch(t *testing.T) {
	row := rowOf(artifact.Artifact{
		ID: "art-x", Body: "reply", Changes: &artifact.Changes{
			Files: []artifact.FileChange{{Path: "a.go", Added: 2}}, Patch: "diff --git a/a.go", PatchSHA256: "abc",
		},
	})
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if _, ok := out["body"]; ok || out["bodyBytes"] != float64(len("reply")) {
		t.Fatalf("row carries its body or lost its size: %s", raw)
	}
	changes, _ := out["changes"].(map[string]any)
	if _, ok := changes["patch"]; ok || changes["patchSha256"] != "abc" || len(changes["files"].([]any)) != 1 {
		t.Fatalf("row changes = %s, want the file list and no patch", raw)
	}
}

// A build that left no reply and no changes hands nothing on: no review thread
// is opened and no delivery is recorded.
func TestPipelineEmptyStageHandsOffNothing(t *testing.T) {
	f, _ := artifactPipelineFixture(t)
	build := f.createThread("Cache", false)
	if err := f.eng.Dispatch(f.ctx, contracts.Command{
		ID: f.disp.nextID(), Type: contracts.CmdMessageAppend, ThreadID: build,
		Message: &contracts.MessageSent{MessageID: "m1", Author: "user", Text: "build it"},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := f.call("pipeline.advance", map[string]any{"threadId": build}); err == nil || !strings.Contains(err.Error(), "no output") {
		t.Fatalf("advance with nothing built: err = %v", err)
	}
	if got := f.threadsFrom(build); len(got) != 0 {
		t.Fatalf("threads from the empty build = %v, want none", got)
	}
	if l := f.ledgerArtifacts(string(build)); len(l.Artifacts) != 0 || len(l.Deliveries) != 0 {
		t.Fatalf("ledger after the refused handoff = %+v, want nothing", l)
	}
}

// Without an artifact store a handoff is refused before anything is created.
func TestPipelineRefusedWithoutArtifacts(t *testing.T) {
	f, plan := artifactPipelineFixture(t)
	f.disp.artifacts = nil
	if _, err := f.call("pipeline.advance", map[string]any{"threadId": plan}); err == nil || !strings.Contains(err.Error(), "artifacts are unavailable") {
		t.Fatalf("advance without an artifact store: err = %v", err)
	}
	if got := f.threadsFrom(plan); len(got) != 0 {
		t.Fatalf("threads from the plan = %v, want none", got)
	}
}

// artifact.list carries no bodies or patches; artifact.get returns the full
// artifact; export renders one artifact or the whole ledger in either format.
// The ledger outlives the thread that started it.
func TestArtifactRPCReadsLedger(t *testing.T) {
	f, plan := artifactPipelineFixture(t)
	out := f.mustCall("pipeline.advance", map[string]any{"threadId": plan}).(map[string]any)
	build := out["threadId"].(contracts.ThreadID)
	f.received(build, "1. Add the cache.")
	ledger := string(plan)
	planArt := f.artifactOfKind(f.ledgerArtifacts(ledger), artifact.KindPlan)

	raw, err := json.Marshal(f.mustCall("artifact.list", map[string]any{"threadId": build}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "1. Add the cache.") {
		t.Fatalf("artifact.list carries the body: %s", raw)
	}
	var listing struct {
		Ledger    string `json:"ledger"`
		Artifacts []struct {
			ID        string `json:"id"`
			BodyBytes int    `json:"bodyBytes"`
			Body      string `json:"body"`
		} `json:"artifacts"`
		Deliveries []artifact.Delivery `json:"deliveries"`
		Verify     artifact.Report     `json:"verify"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Ledger != ledger || !listing.Verify.OK || len(listing.Artifacts) != 1 || listing.Artifacts[0].ID != planArt.ID {
		t.Fatalf("listing = %+v", listing)
	}
	if listing.Artifacts[0].BodyBytes != len(planArt.Body) || listing.Artifacts[0].Body != "" {
		t.Fatalf("listed artifact = %+v, want its size and no body", listing.Artifacts[0])
	}
	if len(listing.Deliveries) != 1 || listing.Deliveries[0].ThreadID != string(build) {
		t.Fatalf("deliveries = %+v, want the plan delivered to the build", listing.Deliveries)
	}

	got := f.mustCall("artifact.get", map[string]any{"ledger": ledger, "id": planArt.ID}).(artifact.Artifact)
	if got.Body != planArt.Body || got.Hash != planArt.Hash {
		t.Fatalf("artifact.get = %+v", got)
	}

	md := f.mustCall("artifact.export", map[string]any{"ledger": ledger, "id": planArt.ID, "format": "md"}).(map[string]any)
	if !strings.Contains(md["content"].(string), "1. Add the cache.") || md["name"] != "artifact-stage-r1-"+planArt.ID+".md" {
		t.Fatalf("md export = %+v", md)
	}
	html := f.mustCall("artifact.export", map[string]any{"ledger": ledger, "id": planArt.ID, "format": "html"}).(map[string]any)
	if !strings.Contains(html["content"].(string), "<html") || !strings.HasSuffix(html["name"].(string), ".html") {
		t.Fatalf("html export = %+v", html)
	}
	audit := f.mustCall("artifact.export", map[string]any{"ledger": ledger, "format": "md"}).(map[string]any)
	if !strings.Contains(audit["content"].(string), "Verified.") || !strings.Contains(audit["content"].(string), planArt.ID) {
		t.Fatalf("audit export = %+v", audit)
	}
	if _, err := f.call("artifact.export", map[string]any{"ledger": ledger, "format": "pdf"}); err == nil {
		t.Fatal("export in an unknown format succeeded")
	}

	// Deleting the thread that started the chain leaves its ledger in place.
	f.mustCall("thread.delete", map[string]any{"threadId": plan})
	after := f.mustCall("artifact.get", map[string]any{"ledger": ledger, "id": planArt.ID}).(artifact.Artifact)
	if after.Hash != planArt.Hash {
		t.Fatalf("the ledger lost its plan after the thread was deleted: %+v", after)
	}
	if v := f.disp.artifacts.Verify(ledger, nil); !v.OK {
		t.Fatalf("verify after delete = %+v", v)
	}

	// A thread that does not exist has no ledger and lists nothing.
	empty := f.mustCall("artifact.list", map[string]any{"threadId": "th_unknown"}).(artifactListing)
	if empty.Ledger != "" || len(empty.Artifacts) != 0 || len(empty.Deliveries) != 0 || !empty.Verify.OK {
		t.Fatalf("list for an unknown thread = %+v", empty)
	}
}
