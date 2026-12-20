package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// artifactRPC serves the artifact.* reads. A ledger is named by a workflow run's
// id, or found from a thread. These methods only read, so every client gets the
// same audit, relayed ones included.
func (d *Dispatcher) artifactRPC(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if d.artifacts == nil {
		return nil, errors.New("artifacts are unavailable")
	}
	switch method {
	case "artifact.list":
		var p struct {
			RunID    string             `json:"runId"`
			ThreadID contracts.ThreadID `json:"threadId"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return d.artifactList(ctx, p.RunID, p.ThreadID)

	case "artifact.get":
		var p struct {
			Ledger string `json:"ledger"`
			ID     string `json:"id"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if p.Ledger == "" || p.ID == "" {
			return nil, errors.New("ledger and id are required")
		}
		return d.artifacts.Get(p.Ledger, p.ID)

	case "artifact.export":
		var p struct {
			Ledger string `json:"ledger"`
			ID     string `json:"id"`
			Format string `json:"format"`
		}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return d.artifactExport(ctx, p.Ledger, p.ID, p.Format)
	}
	return nil, fmt.Errorf("unknown artifact method %q", method)
}

// artifactListing is a ledger's metadata, its deliveries, and its verification.
type artifactListing struct {
	Ledger     string              `json:"ledger"`
	Artifacts  []artifactRow       `json:"artifacts"`
	Deliveries []artifact.Delivery `json:"deliveries"`
	Verify     artifact.Report     `json:"verify"`
}

// artifactRow is an artifact without its text. The body and the patch come from
// artifact.get. Body and patch are shadowed by fields of the same JSON name that
// stay empty, so omitempty drops them from the output.
type artifactRow struct {
	artifact.Artifact
	Body      string     `json:"body,omitempty"`
	BodyBytes int        `json:"bodyBytes"`
	Changes   *changeRow `json:"changes,omitempty"`
}

// changeRow is a stage's changes with the patch left out.
type changeRow struct {
	artifact.Changes
	Patch string `json:"patch,omitempty"`
}

// rowOf strips a's text, keeping its size.
func rowOf(a artifact.Artifact) artifactRow {
	row := artifactRow{BodyBytes: len(a.Body)}
	if a.Changes != nil {
		c := *a.Changes
		c.Patch = ""
		row.Changes = &changeRow{Changes: c}
	}
	a.Body, a.Changes = "", nil
	row.Artifact = a
	return row
}

// artifactList reads the ledger a run or a thread keeps. An unknown thread has
// no ledger and lists nothing.
func (d *Dispatcher) artifactList(ctx context.Context, runID string, threadID contracts.ThreadID) (any, error) {
	ledger := runID
	if ledger == "" {
		if threadID == "" {
			return nil, errors.New("runId or threadId is required")
		}
		st, err := d.engine.State(ctx, threadID)
		if err != nil {
			return nil, err
		}
		if st.Exists {
			ledger = d.pipelineLedger(st)
		}
	}
	if ledger == "" {
		return artifactListing{Artifacts: []artifactRow{}, Deliveries: []artifact.Delivery{}, Verify: artifact.Report{OK: true}}, nil
	}
	l, r, err := d.auditOf(ctx, ledger)
	if err != nil {
		return nil, err
	}
	out := artifactListing{Ledger: ledger, Artifacts: make([]artifactRow, 0, len(l.Artifacts)), Deliveries: l.Deliveries, Verify: r}
	for _, a := range l.Artifacts {
		out.Artifacts = append(out.Artifacts, rowOf(a))
	}
	if out.Deliveries == nil {
		out.Deliveries = []artifact.Delivery{}
	}
	return out, nil
}

// auditOf reads a ledger and verifies it. A workflow run's ledger is checked
// against the hashes its nodes recorded and its head; a pipeline ledger is
// checked against the heads its stages and root thread recorded. Anchors catch
// a truncated tail or a removed artifact or delivery.
func (d *Dispatcher) auditOf(ctx context.Context, ledger string) (artifact.Ledger, artifact.Report, error) {
	anchors := map[string]string{}
	var head string
	isRun := false
	if d.workflows != nil {
		run, err := d.workflows.GetRun(ledger)
		switch {
		case errors.Is(err, workflow.ErrNotFound):
		case err != nil:
			return artifact.Ledger{}, artifact.Report{}, err
		default:
			isRun = true
			for _, nr := range run.Nodes {
				if nr == nil {
					continue
				}
				if nr.Artifact != "" {
					anchors[nr.Artifact] = nr.ArtifactHash
				}
				if nr.Decision != "" {
					anchors[nr.Decision] = nr.DecisionHash
				}
			}
			head = run.LedgerHead
		}
	}
	l, r, err := d.artifacts.Audit(ledger, anchors)
	if err != nil {
		return artifact.Ledger{}, artifact.Report{}, err
	}
	if !r.OK {
		return l, r, nil
	}
	if isRun {
		if head != "" && !ledgerHasHash(l, head) {
			r = artifact.Report{
				Problem: fmt.Sprintf("anchor head %s is missing (the ledger was truncated or its last record removed)", head),
				Head:    r.Head, Records: r.Records, Warning: r.Warning,
			}
		}
		return l, r, nil
	}
	if d.engine == nil {
		return l, r, nil
	}
	for _, id := range ledgerThreads(l, ledger) {
		st, err := d.engine.State(ctx, contracts.ThreadID(id))
		if err != nil {
			return artifact.Ledger{}, artifact.Report{}, err
		}
		if st.ArtifactHead == "" || ledgerHasHash(l, st.ArtifactHead) {
			continue
		}
		r = artifact.Report{
			Problem: fmt.Sprintf("anchor head %s is missing (the ledger was truncated or its last record removed)", st.ArtifactHead),
			Head:    r.Head, Records: r.Records, Warning: r.Warning,
		}
		return l, r, nil
	}
	return l, r, nil
}

// ledgerThreads lists the threads a pipeline ledger's records name, plus the
// thread that roots it when its ledger is its own id.
func ledgerThreads(l artifact.Ledger, ledger string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	add(ledger)
	for _, a := range l.Artifacts {
		add(a.ThreadID)
	}
	for _, dl := range l.Deliveries {
		add(dl.ThreadID)
	}
	return out
}

// ledgerHasHash reports whether l holds a record whose hash is h.
func ledgerHasHash(l artifact.Ledger, h string) bool {
	for _, a := range l.Artifacts {
		if a.Hash == h {
			return true
		}
	}
	for _, dl := range l.Deliveries {
		if dl.Hash == h {
			return true
		}
	}
	return false
}

// artifactExport renders one artifact, or the whole ledger as an audit document,
// as markdown or as a standalone HTML page.
func (d *Dispatcher) artifactExport(ctx context.Context, ledger, id, format string) (any, error) {
	if ledger == "" {
		return nil, errors.New("ledger is required")
	}
	if format != "md" && format != "html" {
		return nil, fmt.Errorf("format must be md or html, not %q", format)
	}
	var name, title, md string
	if id != "" {
		a, err := d.artifacts.Get(ledger, id)
		if err != nil {
			return nil, err
		}
		name, title, md = artifactFileBase(a), a.Title, artifact.Markdown(a)
		if title == "" {
			title = a.ID
		}
	} else {
		l, r, err := d.auditOf(ctx, ledger)
		if err != nil {
			return nil, err
		}
		name, title, md = "ledger-"+ledger, "Ledger "+ledger, artifact.LedgerDocument(l, r, artifact.AuditLimit)
	}
	if format == "md" {
		return map[string]any{"name": name + ".md", "content": md}, nil
	}
	return map[string]any{"name": name + ".html", "content": artifact.HTML(title, md)}, nil
}
