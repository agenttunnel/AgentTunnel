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
		return d.artifactExport(p.Ledger, p.ID, p.Format)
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
	l, r, err := d.auditOf(ledger)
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

// auditOf reads a ledger and verifies it. A ledger that belongs to a workflow run
// is verified against the hashes the run recorded on its nodes, so a truncated
// tail or a removed artifact is caught.
func (d *Dispatcher) auditOf(ledger string) (artifact.Ledger, artifact.Report, error) {
	var heads []string
	if d.workflows != nil {
		run, err := d.workflows.GetRun(ledger)
		switch {
		case errors.Is(err, workflow.ErrNotFound):
		case err != nil:
			return artifact.Ledger{}, artifact.Report{}, err
		default:
			heads = runHeads(run)
		}
	}
	l, err := d.artifacts.List(ledger)
	if err != nil {
		return artifact.Ledger{}, artifact.Report{}, err
	}
	return l, d.artifacts.Verify(ledger, heads), nil
}

// runHeads are the hashes a run saved: the ledger head at its last save, and the
// record of every node output and decision. Verify requires each to be in the
// chain, so a tail cut after the save is caught.
func runHeads(run *workflow.Run) []string {
	var heads []string
	if run.LedgerHead != "" {
		heads = append(heads, run.LedgerHead)
	}
	for _, nr := range run.Nodes {
		if nr == nil {
			continue
		}
		for _, h := range []string{nr.ArtifactHash, nr.DecisionHash} {
			if h != "" {
				heads = append(heads, h)
			}
		}
	}
	return heads
}

// artifactExport renders one artifact, or the whole ledger as an audit document,
// as markdown or as a standalone HTML page.
func (d *Dispatcher) artifactExport(ledger, id, format string) (any, error) {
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
		l, r, err := d.auditOf(ledger)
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
