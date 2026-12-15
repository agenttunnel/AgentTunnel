package providers

import (
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// PiTranslator maps `pi --mode json` frames.
type PiTranslator struct{}

func (PiTranslator) Translate(line string) []Event {
	return translateLine(line, piTranslatorFrame, piSessionID)
}

func piTranslatorFrame(raw map[string]any) []Event {
	if events, ok := piFrame(raw); ok {
		return events
	}
	return genericFrame(raw, raw, piStructural)
}

// piStructural are Pi's lifecycle frames beyond the neutral ones (turn and
// message starts): they carry no user-visible text.
var piStructural = []string{"agent_start", "agent_end", "session"}

// piFrame maps Pi's streamed message and tool execution frames; ok is false
// for any other frame.
//
// Pi streams assistant output as deltas inside message_update and reports
// token accounting once on the assistant's message_end. Handle those shapes
// before the generic usage probe: every delta carries cumulative usage, so
// treating it as a usage frame would both hide the text and overcount spend.
func piFrame(raw map[string]any) ([]Event, bool) {
	switch frameKind(raw) {
	case "message_update":
		delta, _ := raw["assistantMessageEvent"].(map[string]any)
		switch strings.ToLower(firstString(delta, "type")) {
		case "text_delta":
			return singleText(contracts.LogText, firstString(delta, "delta")), true
		case "thinking_delta":
			return singleText(contracts.LogReasoning, firstString(delta, "delta")), true
		}
		return nil, true
	case "message_end":
		if msg, ok := raw["message"].(map[string]any); ok && firstString(msg, "role") == "assistant" {
			if usage := usageFromValue(msg["usage"]); usage != nil {
				return []Event{{Kind: contracts.LogUsage, Usage: usage}}, true
			}
		}
		return nil, true
	case "tool_execution_start":
		return executionStart(raw), true
	case "tool_execution_end":
		return executionEnd(raw), true
	}
	return nil, false
}

// piSessionID is the session id in Pi's session header.
func piSessionID(raw map[string]any) string {
	if firstString(raw, "type") == "session" {
		return firstString(raw, "id")
	}
	return ""
}

// executionStart summarizes a Pi tool call. Pi reports the call before it runs,
// with the tool name and its arguments at the top level.
func executionStart(raw map[string]any) []Event {
	name := firstString(raw, "toolName", "tool")
	args, _ := raw["args"].(map[string]any)
	summary := toolText(name, args, "")
	if summary == "" {
		return nil
	}
	call := toolCall(firstString(raw, "toolCallId"), name, args, contracts.ToolRunning)
	return []Event{{Kind: contracts.LogTool, Text: summary, ToolName: name, Tool: call}}
}

// executionEnd emits the tool's result. Pi puts the readable output under
// result.structuredContent.output, with a content-block fallback.
func executionEnd(raw map[string]any) []Event {
	isErr, _ := raw["isError"].(bool)
	result, _ := raw["result"].(map[string]any)
	output := ""
	if structured, ok := result["structuredContent"].(map[string]any); ok {
		output = firstString(structured, "output", "result")
	}
	if output == "" {
		output = contentText(result["content"])
	}
	return toolResult(firstString(raw, "toolCallId"), isErr, output, nil)
}
