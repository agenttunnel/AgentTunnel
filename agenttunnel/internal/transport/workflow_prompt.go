package transport

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
	"github.com/agenttunnel/agenttunnel-go/internal/sources"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// wfClipBytes bounds one piece of material (an upstream reply, a card, a
// document) placed in a turn, so a long run cannot grow the prompt without limit.
const wfClipBytes = 16 << 10

// workflowTurn is the text a node's turn carries, in the order the workflow
// contract gives: the prompt, the revision feedback, what the upstream stages
// produced, the node's instructions, its context sources, and the output the
// node writes to.
func (d *Dispatcher) workflowTurn(ctx context.Context, r *workflow.Run, n *workflow.Node, feedback string) (string, error) {
	var b strings.Builder
	b.WriteString(wfPrompt(r))
	if feedback != "" {
		b.WriteString("\n\n## Feedback to address\n")
		b.WriteString(clipText(feedback, wfClipBytes))
	}
	b.WriteString(d.wfUpstreamText(ctx, r, n.ID))
	if n.Kind == workflow.KindCompare {
		b.WriteString(d.wfCompareText(ctx, r, n))
	}
	if strings.TrimSpace(n.Instructions) != "" {
		b.WriteString("\n\n## Instructions\n")
		b.WriteString(workflow.Render(strings.TrimSpace(n.Instructions), r.Vars()))
	}
	b.WriteString(wfVarText(r, n.ID))
	b.WriteString(d.wfContextText(ctx, r, n.ID))
	b.WriteString(wfOutputText(r, n.ID, r.Nodes[n.ID].ThreadID))
	return b.String(), nil
}

// wfPrompt is the prompt node's text with the task and inputs filled in.
func wfPrompt(r *workflow.Run) string {
	text := "{{task}}"
	for _, n := range r.Def.Nodes {
		if n.Kind == workflow.KindPrompt && strings.TrimSpace(n.Prompt) != "" {
			text = n.Prompt
		}
	}
	return workflow.Render(text, r.Vars())
}

// wfSourcesDir is the folder a thread's fetched sources live in, or "" when its
// checkout is unknown.
func wfSourcesDir(workdir string, id contracts.ThreadID) string {
	if workdir == "" {
		return ""
	}
	return filepath.Join(workdir, files.DeliverablesDir, string(id), "sources")
}

// wfFetched is where a url or repo source of the node nodeID was fetched, or ""
// when it was not (a failed fetch is read as a link).
func (d *Dispatcher) wfFetched(ctx context.Context, r *workflow.Run, src *workflow.Source, nodeID string) string {
	nr := r.Nodes[nodeID]
	if nr == nil || nr.ThreadID == "" {
		return ""
	}
	id := contracts.ThreadID(nr.ThreadID)
	st, err := d.engine.State(ctx, id)
	if err != nil || !st.Exists {
		return ""
	}
	dir := wfSourcesDir(d.stateWorkdir(st), id)
	if dir == "" {
		return ""
	}
	p := sources.Path(src.Type, src.Ref, dir)
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// wfCompareText tells a compare what to do with its candidates: a pick names
// the winner in a tag; a merge brings the other candidates into its branch.
func (d *Dispatcher) wfCompareText(ctx context.Context, r *workflow.Run, n *workflow.Node) string {
	var b strings.Builder
	criteria := strings.TrimSpace(n.Criteria)
	candidates := r.Taken(n.ID)
	if n.Mode == workflow.ModeMerge {
		b.WriteString("\n\n## Merge\nBring the other candidates' changes into this branch")
		if criteria != "" {
			fmt.Fprintf(&b, ", keeping what meets: %s", criteria)
		}
		b.WriteString(".\nThe other candidates:\n")
		for _, up := range candidates[min(1, len(candidates)):] {
			b.WriteString(d.wfBranchNote(ctx, r, up))
		}
		return b.String()
	}
	keys := make([]string, 0, len(candidates))
	for _, up := range candidates {
		keys = append(keys, r.NodeDef(up).Key)
	}
	b.WriteString("\n\n## Compare\nPick the candidate that best meets the task")
	if criteria != "" {
		fmt.Fprintf(&b, " by these criteria: %s", criteria)
	}
	fmt.Fprintf(&b, ".\nCandidates: %s.\nEnd your reply with <winner>KEY</winner>, where KEY is one of them.\n", strings.Join(keys, ", "))
	return b.String()
}

// wfBranchNote names a candidate's branch and checkout for a merge's turn.
func (d *Dispatcher) wfBranchNote(ctx context.Context, r *workflow.Run, up string) string {
	key := r.NodeDef(up).Key
	tid := d.wfThreadOf(r, up)
	if tid == "" {
		return fmt.Sprintf("- %s: no thread\n", key)
	}
	st, err := d.engine.State(ctx, contracts.ThreadID(tid))
	if err != nil || !st.Exists || st.Worktree == nil {
		return fmt.Sprintf("- %s: thread %s\n", key, tid)
	}
	return fmt.Sprintf("- %s: branch %s in %s\n", key, st.Worktree.Branch, st.Worktree.Path)
}

// wfVarText asks id to report the variables a condition elsewhere in the
// workflow reads from it, so the edge can be taken. Built-ins come from the
// runner, not the reply, and are never asked for.
func wfVarText(r *workflow.Run, id string) string {
	key := r.NodeDef(id).Key
	seen := map[string]bool{}
	var names []string
	for _, e := range r.Def.Edges {
		if e.When == "" {
			continue
		}
		expr, err := workflow.ParseExpr(e.When)
		if err != nil {
			continue
		}
		for _, ref := range expr.Refs() {
			name, ok := strings.CutPrefix(ref, key+".")
			if !ok || seen[name] || workflow.IsBuiltinVar(name) {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("\n\n## Report variables\nEnd your reply with a <var name=\"NAME\">value</var> tag for each of: %s.\n", strings.Join(names, ", "))
}

// wfUpstreamText renders the output of the stages whose work reaches id. A
// human gate is passed through to the stage behind it.
func (d *Dispatcher) wfUpstreamText(ctx context.Context, r *workflow.Run, id string) string {
	var b strings.Builder
	for _, up := range wfTakenStages(r, id) {
		n := r.NodeDef(up)
		nr := r.Nodes[up]
		switch n.Kind {
		case workflow.KindCompare:
			winner := r.NodeByKey(nr.Winner)
			fmt.Fprintf(&b, "\n\n## Decision from %s\nWinner: %s\n", n.Label, nr.Winner)
			if winner != nil {
				if tid := d.wfThreadOf(r, winner.ID); tid != "" {
					b.WriteString(d.wfThreadNote(ctx, tid))
				}
			}
			if nr.Report != "" {
				b.WriteString(clipText(nr.Report, wfClipBytes))
			}
		default:
			fmt.Fprintf(&b, "\n\n## Output of %s (%s)\n", n.Label, n.Kind)
			if tid := nr.ThreadID; tid != "" {
				b.WriteString(d.wfThreadNote(ctx, tid))
			}
			b.WriteString(clipText(nr.Report, wfClipBytes))
		}
	}
	return b.String()
}

// wfTakenStages lists the upstreams whose output reaches id. A human gate or an
// autopilot decision is passed through to the stage behind it, and an approved review hands on the
// work it reviewed, so the next stage sees the artifact and not only the review.
func wfTakenStages(r *workflow.Run, id string) []string {
	var out []string
	for _, up := range r.Taken(id) {
		switch n := r.NodeDef(up); {
		case n != nil && (n.Kind == workflow.KindHuman || n.Kind == workflow.KindAutopilot):
			out = append(out, wfTakenStages(r, up)...)
		case n != nil && n.Kind == workflow.KindReview:
			out = append(out, wfTakenStages(r, up)...)
			out = append(out, up)
		default:
			out = append(out, up)
		}
	}
	return out
}

// wfThreadNote names a stage's thread and the checkout it ran in.
func (d *Dispatcher) wfThreadNote(ctx context.Context, tid string) string {
	st, err := d.engine.State(ctx, contracts.ThreadID(tid))
	if err != nil || !st.Exists {
		return fmt.Sprintf("Thread: %s\n", tid)
	}
	return fmt.Sprintf("Thread: %s (%s)\nWorktree: %s\n", tid, st.Title, d.depWorkdir(st))
}

// wfContextText compiles the context nodes that feed id. A knowledge card and a
// deliverable are inlined; a file is named for the agent to read; a URL or repo
// is passed as a link until the sources step fetches it.
func (d *Dispatcher) wfContextText(ctx context.Context, r *workflow.Run, id string) string {
	var b strings.Builder
	for _, e := range r.Def.Edges {
		if e.Revise || e.To != id {
			continue
		}
		c := r.NodeDef(e.From)
		if c == nil || c.Kind != workflow.KindContext || c.Source == nil {
			continue
		}
		src := c.Source
		switch src.Type {
		case "knowledge":
			if d.knowledge == nil {
				continue
			}
			node, _, ok := d.knowledge.Get(src.Ref)
			if !ok {
				continue
			}
			fmt.Fprintf(&b, "\n\n## Context: %s\n", node.Title)
			b.WriteString(clipText(node.Body, wfClipBytes))
		case "deliverable":
			st, err := d.engine.State(ctx, contracts.ThreadID(src.ThreadID))
			if err != nil || !st.Exists {
				continue
			}
			doc, err := files.ReadMarkdown(d.stateWorkdir(st), src.Ref)
			if err != nil {
				fmt.Fprintf(&b, "\n\n## Context: %s\n(could not read it: %v)\n", src.Ref, err)
				continue
			}
			fmt.Fprintf(&b, "\n\n## Context: %s\n", src.Ref)
			b.WriteString(clipText(doc.Text, wfClipBytes))
		case "file":
			fmt.Fprintf(&b, "\n\n## Context: read this in your checkout\n%s\n", src.Ref)
		case "url", "repo":
			if p := d.wfFetched(ctx, r, src, id); p != "" {
				fmt.Fprintf(&b, "\n\n## Context: %s\nIt is in this checkout at %s; read it there.\n", src.Ref, p)
				continue
			}
			fmt.Fprintf(&b, "\n\n## Context: link\n%s\n", src.Ref)
		}
	}
	return b.String()
}

// wfOutputText tells a stage what document to write when an output node
// follows it.
func wfOutputText(r *workflow.Run, id, threadID string) string {
	for _, e := range r.Def.Edges {
		if e.Revise || e.From != id {
			continue
		}
		o := r.NodeDef(e.To)
		if o == nil || o.Kind != workflow.KindOutput {
			continue
		}
		format, ext := "markdown", "md"
		if o.Format == "html" {
			format, ext = "html", "html"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "\n\n## Output\nWrite the final output as a %s document. Save it under .deliverables/%s/ in your checkout as a .%s file, and say where it is.", format, threadID, ext)
		if strings.TrimSpace(o.Instructions) != "" {
			b.WriteString("\n" + strings.TrimSpace(o.Instructions))
		}
		return b.String()
	}
	return ""
}

// clipText keeps the first n bytes of s and marks the cut.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n…(clipped)"
}
