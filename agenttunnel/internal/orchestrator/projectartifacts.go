package orchestrator

import (
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
)

// Bounds for the "## Project artifacts" section of a thread's first prompt:
// it rides one turn only, and the project's history must not crowd out the
// request.
const (
	projectArtifactLimit = 8
	projectArtifactBytes = 4096
)

// projectArtifactsContext renders the artifacts linked to the thread's project
// at the start of the thread: its first turn. Empty when the thread has no
// project, is a General thread, is past its first turn, or the project has no
// artifacts.
func (r *Runner) projectArtifactsContext(state *domain.ThreadState) string {
	if r.artifacts == nil || state == nil || state.General || state.ProjectID == "" || state.Turn > 1 {
		return ""
	}
	arts, err := r.artifacts.ProjectArtifacts(state.ProjectID, projectArtifactLimit)
	if err != nil {
		r.auditLog("project.artifacts.failed", map[string]any{"projectId": state.ProjectID, "error": err.Error()})
		return ""
	}
	return renderProjectArtifacts(arts)
}

// renderProjectArtifacts is the section's body: the artifacts oldest first,
// each named by kind, revision, hash and thread, its text clipped so a long
// stage reply cannot flood the prompt.
func renderProjectArtifacts(arts []artifact.Artifact) string {
	if len(arts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Artifacts earlier work recorded for this project, oldest first. Read them as context; check one before relying on it.\n")
	for _, a := range arts {
		title := strings.TrimSpace(a.Title)
		if title == "" {
			title = strings.TrimSpace(a.Node)
		}
		if title == "" {
			title = string(a.Kind)
		}
		fmt.Fprintf(&b, "\n### %s (%s, revision %d)\n", title, a.Kind, a.Revision)
		fmt.Fprintf(&b, "Artifact %s · %s · revision %d · sha256 %s", a.ID, a.Kind, a.Revision, a.Hash)
		if a.ThreadID != "" {
			fmt.Fprintf(&b, " · thread %s", a.ThreadID)
		}
		if a.AgentID != "" {
			fmt.Fprintf(&b, " · agent %s", a.AgentID)
			if a.Role != "" {
				fmt.Fprintf(&b, " (%s)", a.Role)
			}
		}
		if a.Failed {
			b.WriteString(" · failed")
		}
		b.WriteString("\n")
		if body := strings.TrimSpace(a.Body); body != "" {
			b.WriteString(clip(body, projectArtifactBytes))
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}
