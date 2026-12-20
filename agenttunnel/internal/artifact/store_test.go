package artifact

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

func openStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	tick := 0
	s.now = func() time.Time {
		tick++
		return base.Add(time.Duration(tick) * time.Second)
	}
	return s, dir
}

func sample(node, thread string, turn int, body string) Artifact {
	return Artifact{
		Kind:     KindDesign,
		Node:     node,
		Title:    "Design " + node,
		ThreadID: thread,
		Turn:     turn,
		Author:   "agent",
		Runtimes: []contracts.LeadRuntime{{Harness: contracts.HarnessClaude, Model: "sonnet-5"}},
		Body:     body,
	}
}

func mustAppend(t *testing.T, s *Store, ledger string, a Artifact) Artifact {
	t.Helper()
	got, err := s.Append(ledger, a)
	if err != nil {
		t.Fatalf("Append(%s): %v", a.Node, err)
	}
	return got
}

func mustVerifyOK(t *testing.T, s *Store, ledger string, anchors map[string]string) Report {
	t.Helper()
	r := s.Verify(ledger, anchors)
	if !r.OK {
		t.Fatalf("Verify: %s", r.Problem)
	}
	return r
}

// fileLines returns the ledger file split into lines, without the final newline.
func fileLines(t *testing.T, dir, ledger string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ledger+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

func writeLines(t *testing.T, dir, ledger string, lines []string) {
	t.Helper()
	body := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, ledger+".jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestChainVerifiesAcrossArtifactsAndDeliveries(t *testing.T) {
	s, _ := openStore(t)
	a1 := mustAppend(t, s, "run-1", sample("design", "t1", 1, "first"))
	a2 := mustAppend(t, s, "run-1", sample("plan", "t1", 1, "second"))
	d, err := s.Deliver("run-1", Delivery{ThreadID: "t2", Artifacts: []string{a1.ID, a2.ID}, PromptSHA256: "abc"})
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	a3 := mustAppend(t, s, "run-1", sample("review", "t2", 1, "third"))

	if a1.Seq != 1 || a2.Seq != 2 || d.Seq != 3 || a3.Seq != 4 {
		t.Fatalf("seqs = %d %d %d %d, want one chain over both kinds", a1.Seq, a2.Seq, d.Seq, a3.Seq)
	}
	if a2.PrevHash != a1.Hash || d.PrevHash != a2.Hash || a3.PrevHash != d.Hash {
		t.Fatal("records do not chain from the one before them")
	}
	if a1.PrevHash != "" || !strings.HasPrefix(a1.ID, "art-") || a1.ID != "art-"+a1.Hash[:12] {
		t.Fatalf("first artifact id %q prev %q", a1.ID, a1.PrevHash)
	}
	r := mustVerifyOK(t, s, "run-1", map[string]string{a1.ID: a1.Hash, a3.ID: a3.Hash})
	if r.Records != 4 || r.Head != a3.Hash {
		t.Fatalf("report = %+v", r)
	}
	if r := s.Verify("run-empty", nil); !r.OK || r.Records != 0 || r.Head != "" {
		t.Fatalf("unknown ledger verify = %+v", r)
	}
}

func TestTamperIsReported(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, dir string)
		want   string
	}{
		{"edited body", func(t *testing.T, dir string) {
			lines := fileLines(t, dir, "run")
			writeLines(t, dir, "run", []string{strings.Replace(lines[0], `"body":"first"`, `"body":"FIRST"`, 1), lines[1], lines[2]})
		}, "edited"},
		{"middle record deleted", func(t *testing.T, dir string) {
			lines := fileLines(t, dir, "run")
			writeLines(t, dir, "run", []string{lines[0], lines[2]})
		}, "removed or reordered"},
		{"records reordered", func(t *testing.T, dir string) {
			lines := fileLines(t, dir, "run")
			writeLines(t, dir, "run", []string{lines[1], lines[0], lines[2]})
		}, "removed or reordered"},
		{"unknown field in a record", func(t *testing.T, dir string) {
			lines := fileLines(t, dir, "run")
			lines[1] = strings.Replace(lines[1], `"body":"second"`, `"body":"second","extra":true`, 1)
			writeLines(t, dir, "run", lines)
		}, "removed or reordered"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, dir := openStore(t)
			mustAppend(t, s, "run", sample("a", "t1", 1, "first"))
			mustAppend(t, s, "run", sample("b", "t1", 1, "second"))
			mustAppend(t, s, "run", sample("c", "t1", 1, "third"))
			mustVerifyOK(t, s, "run", nil)

			tc.mutate(t, dir)
			r := s.Verify("run", nil)
			if r.OK || !strings.Contains(r.Problem, tc.want) {
				t.Fatalf("Verify = %+v, want a problem mentioning %q", r, tc.want)
			}
		})
	}
}

func TestTruncatedTailIsOnlyCaughtWithAnchor(t *testing.T) {
	s, dir := openStore(t)
	a1 := mustAppend(t, s, "run", sample("a", "t1", 1, "first"))
	a2 := mustAppend(t, s, "run", sample("b", "t1", 1, "second"))
	a3 := mustAppend(t, s, "run", sample("c", "t1", 1, "third"))
	lines := fileLines(t, dir, "run")
	writeLines(t, dir, "run", lines[:2])

	// Without an anchor, a cut tail still looks like a shorter, valid chain.
	if r := mustVerifyOK(t, s, "run", nil); r.Records != 2 || r.Head != a2.Hash {
		t.Fatalf("unanchored report = %+v", r)
	}
	r := s.Verify("run", map[string]string{a1.ID: a1.Hash, a3.ID: a3.Hash})
	if r.OK || !strings.Contains(r.Problem, "anchor "+a3.ID+" is missing") {
		t.Fatalf("anchored Verify = %+v", r)
	}
	if r := s.Verify("run", map[string]string{a2.ID: "not-the-hash"}); r.OK || !strings.Contains(r.Problem, "has hash") {
		t.Fatalf("wrong anchor hash Verify = %+v", r)
	}
}

func TestTornLineDoesNotStopAppendsButStaysReported(t *testing.T) {
	s, dir := openStore(t)
	a1 := mustAppend(t, s, "run", sample("a", "t1", 1, "first"))
	f, err := os.OpenFile(filepath.Join(dir, "run.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"artifact":{"id":"art-`); err != nil {
		t.Fatal(err)
	}
	f.Close()

	if r := s.Verify("run", nil); !r.OK || !strings.Contains(r.Warning, "line 2") {
		t.Fatalf("torn Verify = %+v, want ok with a warning on line 2", r)
	}
	a2 := mustAppend(t, s, "run", sample("b", "t1", 1, "second"))
	if a2.Seq != 2 || a2.PrevHash != a1.Hash {
		t.Fatalf("append after a torn line chained from seq %d prev %q", a2.Seq, a2.PrevHash)
	}
	if r := s.Verify("run", nil); !r.OK || !strings.Contains(r.Warning, "line 2") {
		t.Fatalf("torn line must stay reported as a warning, got %+v", r)
	}
	list, err := s.List("run")
	if err != nil || len(list.Artifacts) != 2 {
		t.Fatalf("List after torn line = %d artifacts, %v; want the 2 valid ones", len(list.Artifacts), err)
	}
}

func TestReappendWithSameContentIsIdempotent(t *testing.T) {
	s, dir := openStore(t)
	first := mustAppend(t, s, "run", sample("design", "t1", 1, "same"))
	before := len(fileLines(t, dir, "run"))

	again := sample("design", "t1", 1, "same")
	again.Inputs = []string{"art-other"}
	got := mustAppend(t, s, "run", again)
	if got.ID != first.ID || got.Hash != first.Hash || got.Revision != 1 {
		t.Fatalf("re-append returned %+v, want %+v", got, first)
	}
	if after := len(fileLines(t, dir, "run")); after != before {
		t.Fatalf("re-append wrote a record: %d lines, was %d", after, before)
	}

	changed := mustAppend(t, s, "run", sample("design", "t1", 1, "changed"))
	if changed.ID == first.ID || changed.Revision != 2 {
		t.Fatalf("changed body = id %q revision %d", changed.ID, changed.Revision)
	}
	mustVerifyOK(t, s, "run", nil)
}

func TestIdempotentReappendOfTruncatedPatch(t *testing.T) {
	s, _ := openStore(t)
	patch := strings.Repeat("+line\n", maxPatch/6+100)
	a := sample("impl", "t1", 1, "done")
	a.Kind = KindImplement
	a.Changes = &Changes{Branch: "agenttunnel/x", Patch: patch}
	first := mustAppend(t, s, "run", a)
	again := mustAppend(t, s, "run", a)
	if again.ID != first.ID || !first.Changes.PatchTruncated {
		t.Fatalf("truncated patch re-append: ids %q %q truncated %v", first.ID, again.ID, first.Changes.PatchTruncated)
	}
}

func TestRevisionsCountEarlierArtifactsForTheSameNodeAndThread(t *testing.T) {
	s, _ := openStore(t)
	r1 := mustAppend(t, s, "run", sample("design", "t1", 1, "v1"))
	r2 := mustAppend(t, s, "run", sample("design", "t1", 2, "v2"))
	r3 := mustAppend(t, s, "run", sample("design", "t1", 3, "v3"))
	other := mustAppend(t, s, "run", sample("plan", "t1", 1, "plan"))
	otherThread := mustAppend(t, s, "run", sample("design", "t2", 1, "elsewhere"))

	if r1.Revision != 1 || r2.Revision != 2 || r3.Revision != 3 {
		t.Fatalf("revisions = %d %d %d", r1.Revision, r2.Revision, r3.Revision)
	}
	if other.Revision != 1 || otherThread.Revision != 1 {
		t.Fatalf("other node/thread revisions = %d %d, want 1 1", other.Revision, otherThread.Revision)
	}
}

func TestDeliveriesRecordWhereArtifactsWent(t *testing.T) {
	s, _ := openStore(t)
	a1 := mustAppend(t, s, "run", sample("design", "t1", 1, "one"))
	a2 := mustAppend(t, s, "run", sample("plan", "t1", 1, "two"))

	if _, err := s.Deliver("run", Delivery{ThreadID: "t2", Artifacts: []string{"art-missing"}}); err == nil {
		t.Fatal("a delivery naming an artifact outside the ledger was stored")
	}
	if _, err := s.Deliver("run", Delivery{Artifacts: []string{a1.ID}}); err == nil {
		t.Fatal("a delivery without a thread was stored")
	}
	if ids, err := s.Delivered("run", "t2"); err != nil || ids != nil {
		t.Fatalf("Delivered before any delivery = %v, %v", ids, err)
	}

	if _, err := s.Deliver("run", Delivery{ThreadID: "t2", Artifacts: []string{a1.ID, a2.ID}, PromptSHA256: "p1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Deliver("run", Delivery{ThreadID: "t2", Artifacts: []string{a2.ID}}); err != nil {
		t.Fatal(err)
	}
	ids, err := s.Delivered("run", "t2")
	if err != nil || len(ids) != 1 || ids[0] != a2.ID {
		t.Fatalf("Delivered = %v, %v; want only the latest delivery", ids, err)
	}
	mustVerifyOK(t, s, "run", nil)
}

func TestLedgerOfPicksTheNewestRecordForTheThread(t *testing.T) {
	s, _ := openStore(t)
	if _, ok := s.LedgerOf("t1"); ok {
		t.Fatal("LedgerOf found a thread nothing was written for")
	}
	mustAppend(t, s, "alpha", sample("design", "t1", 1, "older"))
	mustAppend(t, s, "beta", sample("design", "t9", 1, "unrelated"))
	mustAppend(t, s, "beta", sample("design", "t1", 1, "newer"))

	if ledger, ok := s.LedgerOf("t1"); !ok || ledger != "beta" {
		t.Fatalf("LedgerOf(t1) = %q, %v; want beta", ledger, ok)
	}
}

func TestBadLedgerIDsAreRefused(t *testing.T) {
	s, dir := openStore(t)
	for _, id := range []string{"", "../escape", "a/b", "Upper", "-lead", strings.Repeat("a", 65)} {
		if _, err := s.Append(id, sample("n", "t", 1, "x")); err == nil {
			t.Errorf("Append(%q) succeeded", id)
		}
		if _, err := s.Deliver(id, Delivery{ThreadID: "t"}); err == nil {
			t.Errorf("Deliver(%q) succeeded", id)
		}
		if _, err := s.List(id); err == nil {
			t.Errorf("List(%q) succeeded", id)
		}
		if _, err := s.Get(id, "art-x"); err == nil {
			t.Errorf("Get(%q) succeeded", id)
		}
		if r := s.Verify(id, nil); r.OK {
			t.Errorf("Verify(%q) passed", id)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "escape.jsonl")); err == nil {
		t.Fatal("a path-like ledger id wrote outside the store")
	}
	if _, err := s.Append(strings.Repeat("a", 64), sample("n", "t", 1, "x")); err != nil {
		t.Fatalf("64-character id refused: %v", err)
	}
}

func TestRejectsUnknownKindAndAuthor(t *testing.T) {
	s, _ := openStore(t)
	bad := sample("n", "t", 1, "x")
	bad.Kind = "essay"
	if _, err := s.Append("run", bad); err == nil {
		t.Fatal("unknown kind stored")
	}
	bad = sample("n", "t", 1, "x")
	bad.Author = "robot"
	if _, err := s.Append("run", bad); err == nil {
		t.Fatal("unknown author stored")
	}
}

func TestReopenContinuesTheChain(t *testing.T) {
	s, dir := openStore(t)
	a1 := mustAppend(t, s, "run", sample("a", "t1", 1, "first"))

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a2 := mustAppend(t, reopened, "run", sample("b", "t1", 1, "second"))
	if a2.Seq != 2 || a2.PrevHash != a1.Hash {
		t.Fatalf("after reopen seq %d prev %q", a2.Seq, a2.PrevHash)
	}
	mustVerifyOK(t, reopened, "run", map[string]string{a1.ID: a1.Hash})
	got, err := reopened.Get("run", a1.ID)
	if err != nil || got.Body != "first" {
		t.Fatalf("Get after reopen = %+v, %v", got, err)
	}
}

func TestGetListAndNotFound(t *testing.T) {
	s, _ := openStore(t)
	if _, err := s.Get("run", "art-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing = %v, want ErrNotFound", err)
	}
	if list, err := s.List("never-written"); err != nil || len(list.Artifacts) != 0 || len(list.Deliveries) != 0 {
		t.Fatalf("List unknown ledger = %+v, %v", list, err)
	}
	a := mustAppend(t, s, "run", sample("a", "t1", 1, "first"))
	mustAppend(t, s, "run", sample("b", "t1", 1, "second"))
	list, err := s.List("run")
	if err != nil || len(list.Artifacts) != 2 || list.Artifacts[0].ID != a.ID {
		t.Fatalf("List = %d artifacts, %v", len(list.Artifacts), err)
	}
}

func TestReturnedCopiesDoNotAliasTheStore(t *testing.T) {
	s, _ := openStore(t)
	a := sample("a", "t1", 1, "first")
	a.Vars = map[string]string{"k": "v"}
	a.Inputs = []string{"art-1"}
	stored := mustAppend(t, s, "run", a)
	stored.Vars["k"] = "changed"
	stored.Inputs[0] = "changed"

	got, err := s.Get("run", stored.ID)
	if err != nil || got.Vars["k"] != "v" || got.Inputs[0] != "art-1" {
		t.Fatalf("store changed through a returned copy: %+v, %v", got, err)
	}
}

func TestBodyAndPatchCaps(t *testing.T) {
	s, _ := openStore(t)
	body := strings.Repeat("é", maxBody) // two bytes each, so the cut must land on a rune boundary
	a := sample("big", "t1", 1, body)
	patch := strings.Repeat("+x\n", maxPatch)
	a.Changes = &Changes{Patch: patch}
	got := mustAppend(t, s, "run", a)

	if !got.BodyTruncated || len(got.Body) > maxBody || !utf8.ValidString(got.Body) {
		t.Fatalf("body cap: truncated %v len %d valid %v", got.BodyTruncated, len(got.Body), utf8.ValidString(got.Body))
	}
	if !got.Changes.PatchTruncated || len(got.Changes.Patch) != maxPatch {
		t.Fatalf("patch cap: truncated %v len %d", got.Changes.PatchTruncated, len(got.Changes.Patch))
	}
	if got.Changes.PatchSHA256 != sha256Text(patch) {
		t.Fatal("PatchSHA256 does not cover the full patch")
	}
	mustVerifyOK(t, s, "run", nil)
}

func TestConcurrentAppendsKeepOneChain(t *testing.T) {
	s, _ := openStore(t)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Append("run", sample(fmt.Sprintf("n%d", i), "t1", 1, "x")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	r := mustVerifyOK(t, s, "run", nil)
	if r.Records != 16 {
		t.Fatalf("records = %d, want 16", r.Records)
	}
	list, _ := s.List("run")
	for i, a := range list.Artifacts {
		if a.Seq != i+1 {
			t.Fatalf("artifact %d has seq %d", i, a.Seq)
		}
	}
}

func TestDeliverRejectsEmptyThreadBeforeTouchingDisk(t *testing.T) {
	s, dir := openStore(t)
	if _, err := s.Deliver("run", Delivery{}); err == nil {
		t.Fatal("delivery without a thread stored")
	}
	if _, err := os.Stat(filepath.Join(dir, "run.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("ledger file created by a refused delivery: %v", err)
	}
}

// Repeated decisions with the same action and text are distinct records: their
// inputs change across a revision cycle, so they must not dedupe onto the old one.
func TestRepeatedDecisionsAreDistinctRecords(t *testing.T) {
	s, dir := openStore(t)
	first := Artifact{Kind: KindDecision, Node: "gate", Title: "Decision: Gate", Author: "user", Body: "approve", Inputs: []string{"art-old"}}
	a1 := mustAppend(t, s, "run", first)
	before := len(fileLines(t, dir, "run"))

	again := first
	again.Inputs = []string{"art-new"}
	a2 := mustAppend(t, s, "run", again)
	if a2.ID == a1.ID || a2.Revision != 2 || len(a2.Inputs) != 1 || a2.Inputs[0] != "art-new" {
		t.Fatalf("second decision = %+v, want a new revision naming art-new (first %+v)", a2, a1)
	}
	if after := len(fileLines(t, dir, "run")); after != before+1 {
		t.Fatalf("second decision wrote %d lines, was %d", after, before)
	}
	mustVerifyOK(t, s, "run", nil)
}

// Node names are part of deliverable file names, so the store rejects names
// that could traverse out of the folder; an empty node stays allowed.
func TestNodeNamesMustBeSafe(t *testing.T) {
	s, _ := openStore(t)
	for _, node := range []string{"../escape", "a/b", "Upper", "-lead", "stage_1", ".."} {
		if _, err := s.Append("run", sample(node, "t", 1, "x")); err == nil {
			t.Errorf("Append accepted node %q", node)
		}
	}
	if _, err := s.Append("run", sample("", "t", 1, "x")); err != nil {
		t.Fatalf("empty node refused: %v", err)
	}
}

// Another store instance appending to the same ledger is picked up from the
// tail without reloading the whole chain.
func TestExternalAppendIsReadFromTheTail(t *testing.T) {
	s1, dir := openStore(t)
	a1 := mustAppend(t, s1, "run", sample("a", "t1", 1, "one"))

	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a2 := mustAppend(t, s2, "run", sample("b", "t1", 1, "two"))

	list, err := s1.List("run")
	if err != nil || len(list.Artifacts) != 2 || list.Artifacts[1].ID != a2.ID {
		t.Fatalf("List after an external append = %+v, %v; want both artifacts", list, err)
	}
	if r := s1.Verify("run", map[string]string{a1.ID: a1.Hash, a2.ID: a2.Hash}); !r.OK {
		t.Fatalf("Verify after an external append = %+v", r)
	}
}

// The parsed-ledger cache is bounded: loading more ledgers than the limit keeps
// the most recently used ones and reloads an evicted ledger from disk.
func TestLedgerCacheIsBounded(t *testing.T) {
	s, _ := openStore(t)
	for i := 0; i < ledgerCacheLimit+5; i++ {
		mustAppend(t, s, fmt.Sprintf("run-%d", i), sample("a", "t", 1, "body"))
	}
	if len(s.ledgers) > ledgerCacheLimit {
		t.Fatalf("cache holds %d ledgers, want at most %d", len(s.ledgers), ledgerCacheLimit)
	}
	oldest := "run-0"
	if _, ok := s.ledgers[oldest]; ok {
		t.Fatal("the oldest ledger stayed cached past the limit")
	}
	led, err := s.List(oldest)
	if err != nil || len(led.Artifacts) != 1 {
		t.Fatalf("reloading an evicted ledger = %+v, %v", led, err)
	}
	if len(s.ledgers) > ledgerCacheLimit {
		t.Fatalf("cache holds %d ledgers after reload", len(s.ledgers))
	}
	if _, ok := s.ledgers[oldest]; !ok {
		t.Fatal("the reloaded ledger was not cached")
	}
	mustAppend(t, s, oldest, sample("b", "t", 1, "more"))
	if led, err := s.List(oldest); err != nil || len(led.Artifacts) != 2 {
		t.Fatalf("append after eviction = %+v, %v", led, err)
	}
	if r := s.Verify(oldest, nil); !r.OK {
		t.Fatalf("Verify after eviction = %+v", r)
	}
}

// Audit returns the ledger and its verification from one parsed snapshot.
func TestAuditReturnsLedgerAndVerification(t *testing.T) {
	s, _ := openStore(t)
	a := mustAppend(t, s, "run", sample("a", "t1", 1, "one"))
	led, rep, err := s.Audit("run", map[string]string{a.ID: a.Hash})
	if err != nil || !rep.OK || len(led.Artifacts) != 1 || led.Artifacts[0].ID != a.ID {
		t.Fatalf("Audit = %+v, %+v, %v", led, rep, err)
	}
	_, missing, err := s.Audit("run", map[string]string{"art-missing": "hash"})
	if err != nil || missing.OK || !strings.Contains(missing.Problem, "anchor art-missing is missing") {
		t.Fatalf("Audit with a missing anchor = %+v, %v", missing, err)
	}
}

// ProjectArtifacts returns the newest artifacts linked to one project, oldest
// first, across ledgers, without the artifacts that have no project link. The
// index follows appends after its first read and survives a reload.
func TestProjectArtifactsListsProjectHistory(t *testing.T) {
	s, dir := openStore(t)
	link := func(project string, a Artifact) Artifact {
		a.ProjectID = project
		return a
	}
	first := mustAppend(t, s, "run-1", link("p1", sample("design", "th-a", 1, "one")))
	// A read before the other writes builds the index; later appends keep it current.
	if got, err := s.ProjectArtifacts("p1", 10); err != nil || len(got) != 1 || got[0].ID != first.ID {
		t.Fatalf("ProjectArtifacts after one write = %+v (%v), want [%s]", got, err, first.ID)
	}
	mustAppend(t, s, "run-1", link("p2", sample("design", "th-b", 1, "elsewhere")))
	review := sample("review", "th-a", 1, "two")
	review.Kind = KindReview
	second := mustAppend(t, s, "run-2", link("p1", review))
	third := mustAppend(t, s, "run-1", link("p1", sample("plan", "th-c", 1, "three")))
	mustAppend(t, s, "run-1", sample("task", "th-d", 1, "no project"))

	ids := func(arts []Artifact) []string {
		out := make([]string, len(arts))
		for i, a := range arts {
			out[i] = a.ID
		}
		return out
	}
	got, err := s.ProjectArtifacts("p1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{first.ID, second.ID, third.ID}; !slices.Equal(ids(got), want) {
		t.Fatalf("ProjectArtifacts(p1) = %v, want %v oldest first", ids(got), want)
	}
	if got, err := s.ProjectArtifacts("p1", 2); err != nil || !slices.Equal(ids(got), []string{second.ID, third.ID}) {
		t.Fatalf("ProjectArtifacts(p1, 2) = %v (%v), want the newest two oldest first", ids(got), err)
	}
	for _, p := range []string{"", "p9"} {
		if got, err := s.ProjectArtifacts(p, 10); err != nil || len(got) != 0 {
			t.Fatalf("ProjectArtifacts(%q) = %v (%v), want nothing", p, got, err)
		}
	}
	if got, err := s.ProjectArtifacts("p1", 0); err != nil || len(got) != 0 {
		t.Fatalf("ProjectArtifacts(limit 0) = %v (%v), want nothing", got, err)
	}
	mustVerifyOK(t, s, "run-1", nil)
	mustVerifyOK(t, s, "run-2", nil)

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err = reopened.ProjectArtifacts("p1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{first.ID, second.ID, third.ID}; !slices.Equal(ids(got), want) {
		t.Fatalf("ProjectArtifacts after reopen = %v, want %v", ids(got), want)
	}
}
