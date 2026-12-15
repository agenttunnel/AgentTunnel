package providers

import (
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// OpenCodeTranslator maps `opencode run --format json` frames. opencode nests
// each event's payload under "part": text, reasoning, tool calls (reported
// once, finished), and step boundaries whose finish carries token usage.
type OpenCodeTranslator struct{}

func (OpenCodeTranslator) Translate(line string) []Event {
	return translateLine(line, openCodeFrame, openCodeSessionID)
}

func openCodeFrame(raw map[string]any) []Event {
	return genericFrame(raw, openCodeScope(raw), openCodeStructural)
}

// openCodeStructural are opencode's step boundaries. Both spellings appear
// across releases; the finish still reports its usage.
var openCodeStructural = []string{"step_start", "step-start", "step_finish", "step-finish"}

// openCodeScope is where a frame keeps its payload: the nested part, which
// takes precedence over the top level, or the frame itself.
func openCodeScope(raw map[string]any) map[string]any {
	if part, ok := raw["part"].(map[string]any); ok {
		return part
	}
	return raw
}

// openCodeSessionID is the ses_ session id opencode stamps on every event.
func openCodeSessionID(raw map[string]any) string {
	if id := firstString(raw, "sessionID"); strings.HasPrefix(id, "ses_") {
		return id
	}
	return ""
}

// openCodeStatus maps opencode's part state onto a tool status.
func openCodeStatus(s string) contracts.ToolStatus {
	switch strings.ToLower(s) {
	case "completed":
		return contracts.ToolDone
	case "error":
		return contracts.ToolFailed
	}
	return contracts.ToolRunning
}
