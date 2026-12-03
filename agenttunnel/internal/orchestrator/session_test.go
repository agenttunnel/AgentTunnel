package orchestrator

import (
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// fullPrompt is the prompt a run's model reads: the static half in front of
// the dynamic one. Claude takes the static half on its system channel; the
// other harnesses prepend it to the prompt, so the join is the same for all.
func fullPrompt(spec providers.SessionSpec) string {
	if spec.SystemPrompt == "" {
		return spec.Prompt
	}
	return spec.SystemPrompt + "\n\n" + spec.Prompt
}
