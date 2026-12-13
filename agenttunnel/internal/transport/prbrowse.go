package transport

import (
	"context"
	"fmt"

	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
	"github.com/agenttunnel/agenttunnel-go/internal/scm"
)

// The Pull requests page. Every method takes a project id, never a directory or
// a repository: the daemon reads the repository from that project's origin.

type prBrowseParams struct {
	ProjectID string          `json:"projectId"`
	State     scm.ListState   `json:"state"`
	Number    int             `json:"number"`
	Method    scm.MergeMethod `json:"method"`
	HeadSHA   string          `json:"headSha"`
}

// prBrowse answers pr.browse, pr.view, pr.diff and pr.mergeRequest.
func (d *Dispatcher) prBrowse(ctx context.Context, req Request) (any, error) {
	var p prBrowseParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	repo, err := d.projectPath(p.ProjectID)
	if err != nil {
		return nil, err
	}
	c := d.forgeClient()
	switch req.Method {
	case "pr.browse":
		state := p.State
		switch state {
		case "":
			state = scm.ListOpen
		case scm.ListOpen, scm.ListMerged, scm.ListClosed:
		default:
			return nil, fmt.Errorf("%w: unknown request state %q", domain.ErrInvalidCommand, state)
		}
		return c.ListRequests(ctx, repo, state), nil
	case "pr.view":
		return c.ViewRequest(ctx, repo, p.Number)
	case "pr.diff":
		patch, clipped, err := c.RequestPatch(ctx, repo, p.Number)
		if err != nil {
			return nil, err
		}
		// The parsed files carry every line, so the raw patch is not sent too.
		return map[string]any{"files": gitdiff.ParseDiff(patch).Files, "clipped": clipped}, nil
	default: // pr.mergeRequest
		// Not cancellable: a dropped socket must not kill gh halfway through.
		if err := c.MergeRequest(context.WithoutCancel(ctx), repo, p.Number, p.Method, p.HeadSHA); err != nil {
			return nil, err
		}
		d.auditLog("pr.merged", map[string]any{"projectId": p.ProjectID, "number": p.Number, "method": string(p.Method)})
		return map[string]any{"ok": true}, nil
	}
}
