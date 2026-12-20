package artifact

import (
	"bytes"
	"fmt"
	"html"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// Markdown renders one artifact as a markdown document: title, a metadata
// table, the body, then the changed files and the patch in a diff fence.
func Markdown(a Artifact) string {
	return artifactMarkdown(a, "#")
}

// LedgerMarkdown renders a whole ledger as an audit document: the verification
// result first, then the chain, every artifact in order, and where each
// delivery went.
func LedgerMarkdown(l Ledger, r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Ledger %s\n\n", oneLine(l.ID))

	b.WriteString("## Verification\n\n")
	if r.OK {
		fmt.Fprintf(&b, "**Verified.** The chain is intact across %d records.\n\n", r.Records)
	} else {
		fmt.Fprintf(&b, "**Verification failed.** %s\n\n", oneLine(r.Problem))
		fmt.Fprintf(&b, "Records before the problem: %d.\n\n", r.Records)
	}
	if r.Warning != "" {
		fmt.Fprintf(&b, "**Warning.** %s. The chain continues past it, so it is reported, not a failure.\n\n", oneLine(r.Warning))
	}
	fmt.Fprintf(&b, "Head: %s\n\n", code(r.Head))

	type row struct {
		seq                        int
		record, id, hash, prev, at string
	}
	var rows []row
	for _, a := range l.Artifacts {
		rows = append(rows, row{a.Seq, "artifact", a.ID, a.Hash, a.PrevHash, stamp(a.CreatedAt)})
	}
	for _, d := range l.Deliveries {
		rows = append(rows, row{d.Seq, "delivery", "-", d.Hash, d.PrevHash, stamp(d.CreatedAt)})
	}
	slices.SortFunc(rows, func(a, b row) int { return a.seq - b.seq })

	b.WriteString("## Chain\n\n")
	if len(rows) == 0 {
		b.WriteString("_No records._\n\n")
	} else {
		b.WriteString("| Seq | Record | ID | Hash | Previous hash | Created |\n|---|---|---|---|---|---|\n")
		for _, x := range rows {
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n",
				x.seq, x.record, cell(x.id), cell(orDash(x.hash)), cell(orDash(x.prev)), cell(x.at))
		}
		b.WriteString("\n")
	}

	b.WriteString("## Artifacts\n\n")
	if len(l.Artifacts) == 0 {
		b.WriteString("_No artifacts._\n\n")
	}
	for i, a := range l.Artifacts {
		if i > 0 {
			b.WriteString("---\n\n")
		}
		b.WriteString(artifactMarkdown(a, "###"))
		b.WriteString("\n")
	}

	b.WriteString("## Deliveries\n\n")
	if len(l.Deliveries) == 0 {
		b.WriteString("_No deliveries._\n")
	} else {
		b.WriteString("| Seq | Thread | Artifacts | Prompt SHA-256 | Delivered |\n|---|---|---|---|---|\n")
		for _, d := range l.Deliveries {
			ids := make([]string, len(d.Artifacts))
			for i, id := range d.Artifacts {
				ids[i] = cell(id)
			}
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n",
				d.Seq, cell(d.ThreadID), orDash(strings.Join(ids, ", ")), cell(orDash(d.PromptSHA256)), cell(stamp(d.CreatedAt)))
		}
	}
	return b.String()
}

// HTML wraps markdown in a self-contained page: inline CSS, light and dark, no
// scripts and no external requests. Raw HTML in the markdown is dropped, since
// bodies are untrusted agent output, and a CSP meta tag backs that up.
func HTML(title, markdown string) string {
	md := goldmark.New(goldmark.WithExtensions(extension.GFM))
	var body bytes.Buffer
	if err := md.Convert([]byte(markdown), &body); err != nil {
		body.Reset()
		body.WriteString("<pre>" + html.EscapeString(markdown) + "</pre>")
	}
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta http-equiv=\"Content-Security-Policy\" content=\"" + pageCSP + "\">\n")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "<title>%s</title>\n<style>%s</style>\n</head>\n<body>\n<main>\n", html.EscapeString(title), pageCSS)
	b.Write(body.Bytes())
	b.WriteString("</main>\n</body>\n</html>\n")
	return b.String()
}

const pageCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'"

const pageCSS = `
:root { color-scheme: light dark; --bg: #ffffff; --text: #1f2328; --dim: #59636e; --border: #d1d9e0; --code: #f6f8fa; --accent: #0969da; }
@media (prefers-color-scheme: dark) { :root { --bg: #0d1117; --text: #e6edf3; --dim: #9198a1; --border: #3d444d; --code: #161b22; --accent: #4493f8; } }
* { box-sizing: border-box; }
body { margin: 0; background: var(--bg); color: var(--text); font: 15px/1.6 -apple-system, BlinkMacSystemFont, "Segoe UI", Helvetica, Arial, sans-serif; }
main { max-width: 960px; margin: 0 auto; padding: 32px 24px 64px; overflow-wrap: anywhere; }
h1, h2, h3, h4 { line-height: 1.25; margin: 1.6em 0 0.6em; }
h1 { font-size: 2em; border-bottom: 1px solid var(--border); padding-bottom: 0.3em; }
a { color: var(--accent); }
table { border-collapse: collapse; width: 100%; margin: 1em 0; display: block; overflow-x: auto; }
th, td { border: 1px solid var(--border); padding: 6px 10px; text-align: left; vertical-align: top; }
th { background: var(--code); }
code, pre { font: 13px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; }
code { background: var(--code); padding: 0.15em 0.35em; border-radius: 4px; }
pre { background: var(--code); padding: 12px 14px; border-radius: 6px; overflow-x: auto; }
pre code { background: none; padding: 0; }
blockquote { margin: 1em 0; padding: 0 1em; color: var(--dim); border-left: 0.25em solid var(--border); }
hr { border: 0; border-top: 1px solid var(--border); margin: 2em 0; }
img { max-width: 100%; }
`

// artifactMarkdown renders a at heading level h ("#" or "###").
func artifactMarkdown(a Artifact, h string) string {
	var b strings.Builder
	title := oneLine(a.Title)
	if title == "" {
		title = "Untitled " + string(a.Kind)
	}
	fmt.Fprintf(&b, "%s %s\n\n", h, title)

	b.WriteString("| Field | Value |\n|---|---|\n")
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "| %s | %s |\n", k, cell(v))
		}
	}
	row("ID", a.ID)
	row("Kind", string(a.Kind))
	row("Revision", strconv.Itoa(a.Revision))
	row("Author", a.Author)
	row("Agent", a.AgentID)
	row("Role", a.Role)
	var rts []string
	for _, rt := range a.Runtimes {
		rts = append(rts, strings.TrimSpace(strings.Join(nonEmpty(string(rt.Harness), rt.Model, rt.Variant), " ")))
	}
	row("Harness / model", strings.Join(rts, "; "))
	thread := a.ThreadID
	if a.Turn > 0 {
		thread += " · turn " + strconv.Itoa(a.Turn)
	}
	row("Thread", thread)
	row("Time", stamp(a.CreatedAt))
	row("SHA-256", a.Hash)
	row("Previous hash", a.PrevHash)
	row("Consumed inputs", strings.Join(a.Inputs, ", "))
	row("Verdict", a.Verdict)
	row("Winner", a.Winner)
	var vars []string
	for _, k := range slices.Sorted(maps.Keys(a.Vars)) {
		vars = append(vars, k+"="+a.Vars[k])
	}
	row("Vars", strings.Join(vars, ", "))
	if a.Failed {
		row("Failed", "yes")
	}
	b.WriteString("\n")

	if a.Body != "" {
		b.WriteString(strings.TrimRight(a.Body, "\n") + "\n\n")
	}
	if a.BodyTruncated {
		b.WriteString("_The body was truncated; the hash covers the stored text._\n\n")
	}

	if c := a.Changes; c != nil {
		sub := h + "#"
		fmt.Fprintf(&b, "%s Changes\n\n", sub)
		fmt.Fprintf(&b, "Branch: %s. Head: %s. Base: %s.\n\n", oneLine(orDash(c.Branch)), oneLine(orDash(c.Head)), oneLine(orDash(c.Base)))
		if len(c.Files) == 0 {
			b.WriteString("_No files changed._\n\n")
		} else {
			b.WriteString("| File | Added | Removed |\n|---|---|---|\n")
			for _, f := range c.Files {
				fmt.Fprintf(&b, "| %s | %d | %d |\n", cell(f.Path), f.Added, f.Removed)
			}
			b.WriteString("\n")
		}
		if c.Patch != "" {
			fmt.Fprintf(&b, "%s Patch\n\n", sub)
			if c.PatchSHA256 != "" {
				fmt.Fprintf(&b, "SHA-256 of the full patch: %s\n\n", c.PatchSHA256)
			}
			if c.PatchTruncated {
				b.WriteString("_The patch was truncated; the hash covers the full patch._\n\n")
			}
			fence := fenceFor(c.Patch)
			b.WriteString(fence + "diff\n" + strings.TrimRight(c.Patch, "\n") + "\n" + fence + "\n\n")
		}
	}
	return b.String()
}

// fenceFor returns a backtick fence longer than any backtick run in s.
func fenceFor(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

// oneLine collapses s to a single line, for titles and table cells.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// cell makes s safe in a markdown table cell.
func cell(s string) string {
	return strings.ReplaceAll(oneLine(s), "|", `\|`)
}

// code wraps s in an inline code span, using "none" for an empty value.
func code(s string) string {
	if s == "" {
		return "none"
	}
	return "`" + s + "`"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func nonEmpty(vals ...string) []string {
	var out []string
	for _, v := range vals {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// AuditLimit caps an audit document. Past it the document keeps less text; see
// LedgerDocument.
const AuditLimit = 2 << 20

// LedgerDocument is LedgerMarkdown kept within maxBytes. A longer ledger loses
// its patches first, then its bodies are clipped to ever smaller limits. The
// document says what it left out, so an audit reader knows the text is partial.
// Export a single artifact to get its full text.
func LedgerDocument(l Ledger, r Report, maxBytes int) string {
	md := LedgerMarkdown(l, r)
	if len(md) <= maxBytes {
		return md
	}
	lean := l
	lean.Artifacts = make([]Artifact, len(l.Artifacts))
	for i, a := range l.Artifacts {
		a = clone(a)
		if a.Changes != nil {
			a.Changes.Patch = ""
		}
		lean.Artifacts[i] = a
	}
	notes := []string{"This audit document is capped at 2 MiB. Patches are left out. Export an artifact for its full change."}
	md = LedgerMarkdown(lean, r)
	for _, limit := range []int{64 << 10, 8 << 10, 1 << 10, 0} {
		if len(md) <= maxBytes {
			break
		}
		clipped := lean
		clipped.Artifacts = make([]Artifact, len(lean.Artifacts))
		for i, a := range lean.Artifacts {
			if len(a.Body) > limit {
				a.Body, a.BodyTruncated = capText(a.Body, limit, a.BodyTruncated)
			}
			clipped.Artifacts[i] = a
		}
		md = LedgerMarkdown(clipped, r)
		notes = append(notes[:1], fmt.Sprintf("Bodies are clipped to %d bytes to fit. Export an artifact for its full text.", limit))
	}
	heading, rest, _ := strings.Cut(md, "\n\n")
	return heading + "\n\n" + strings.Join(notes, "\n\n") + "\n\n" + rest
}
