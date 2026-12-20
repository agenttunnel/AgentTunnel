package artifact

import (
	"strings"
	"testing"
	"time"
)

func TestMarkdownCarriesMetadataBodyAndFencedPatch(t *testing.T) {
	a := sample("impl", "t1", 2, "Did the thing.")
	a.Kind = KindImplement
	a.ID = "art-abc123def456"
	a.Hash = "deadbeef"
	a.PrevHash = "cafe"
	a.Revision = 3
	a.Inputs = []string{"art-one", "art-two"}
	a.Vars = map[string]string{"zeta": "1", "alpha": "2"}
	a.Verdict = "ship"
	a.CreatedAt = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	a.Changes = &Changes{
		Branch: "agenttunnel/x", Head: "abc", Base: "main",
		Files:          []FileChange{{Path: "a|b.go", Added: 3, Removed: 1}},
		Patch:          "```go\nfmt.Println()\n```\n",
		PatchSHA256:    "patchsum",
		PatchTruncated: true,
	}

	out := Markdown(a)
	for _, want := range []string{
		"# Design impl\n",
		"| ID | art-abc123def456 |",
		"| Revision | 3 |",
		"| Harness / model | claude sonnet-5 |",
		"| Thread | t1 · turn 2 |",
		"| Time | 2026-12-12T09:00:00Z |",
		"| SHA-256 | deadbeef |",
		"| Previous hash | cafe |",
		"| Consumed inputs | art-one, art-two |",
		"| Verdict | ship |",
		"| Vars | alpha=2, zeta=1 |",
		"Did the thing.",
		"| a\\|b.go | 3 | 1 |",
		"SHA-256 of the full patch: patchsum",
		"the hash covers the full patch",
		"````diff\n```go\nfmt.Println()\n```\n````\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Markdown missing %q\n%s", want, out)
		}
	}
}

func TestMarkdownFenceIsLongerThanAnyBacktickRun(t *testing.T) {
	for _, patch := range []string{"no ticks", "x ``` y", "a `````` b"} {
		a := sample("n", "t", 1, "")
		a.Changes = &Changes{Patch: patch}
		out := Markdown(a)

		fence := fenceFor(patch)
		if len(fence) <= longestRun(patch) {
			t.Errorf("patch %q: fence %q is not longer than its longest backtick run", patch, fence)
		}
		if !strings.Contains(out, fence+"diff\n"+patch+"\n"+fence+"\n") {
			t.Errorf("patch %q not in a %d-tick diff fence:\n%s", patch, len(fence), out)
		}
	}
}

func longestRun(s string) int {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}

func TestLedgerMarkdownPutsVerificationFirst(t *testing.T) {
	a := sample("design", "t1", 1, "body")
	a.Seq, a.Hash, a.PrevHash, a.ID = 1, "h1", "", "art-h1"
	d := Delivery{Seq: 2, ThreadID: "t2", Artifacts: []string{"art-h1"}, PromptSHA256: "p", Hash: "h2", PrevHash: "h1"}
	l := Ledger{ID: "run-1", Artifacts: []Artifact{a}, Deliveries: []Delivery{d}}

	out := LedgerMarkdown(l, Report{OK: true, Head: "h2", Records: 2})
	verified := strings.Index(out, "**Verified.**")
	chain := strings.Index(out, "## Chain")
	artifacts := strings.Index(out, "## Artifacts")
	if verified < 0 || chain < verified || artifacts < chain {
		t.Fatalf("section order wrong:\n%s", out)
	}
	for _, want := range []string{"| 1 | artifact | art-h1 | h1 | - |", "| 2 | delivery | - | h2 | h1 |", "| 2 | t2 | art-h1 | p |"} {
		if !strings.Contains(out, want) {
			t.Errorf("LedgerMarkdown missing %q\n%s", want, out)
		}
	}

	bad := LedgerMarkdown(l, Report{OK: false, Problem: "line 2: hash does not match", Head: "h1", Records: 1})
	if !strings.Contains(bad, "**Verification failed.** line 2: hash does not match") || strings.Contains(bad, "**Verified.**") {
		t.Fatalf("failed verification not reported first:\n%s", bad)
	}
}

func TestHTMLIsSelfContainedAndInert(t *testing.T) {
	body := strings.Join([]string{
		"Intro.",
		"",
		"<script>alert(1)</script>",
		"",
		`[click](javascript:alert(1))`,
		"",
		`<img src="x" onerror="alert(1)">`,
		"",
		`[ok](https://example.com/docs)`,
	}, "\n")
	out := HTML("Run <one>", body)

	for _, bad := range []string{"<script", "javascript:", "onerror", "<img src=\"x\""} {
		if strings.Contains(out, bad) {
			t.Errorf("HTML contains %q:\n%s", bad, out)
		}
	}
	for _, want := range []string{
		"Content-Security-Policy",
		"default-src 'none'",
		"<title>Run &lt;one&gt;</title>",
		"prefers-color-scheme: dark",
		"<a href=\"https://example.com/docs\">ok</a>",
		"Intro.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML missing %q", want)
		}
	}
}
