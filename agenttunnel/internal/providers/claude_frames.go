package providers

import (
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// ClaudeTranslator maps `claude -p --output-format stream-json` frames.
type ClaudeTranslator struct{}

func (ClaudeTranslator) Translate(line string) []Event {
	return translateLine(line, claudeTranslatorFrame, claudeFrameSessionID)
}

func claudeTranslatorFrame(raw map[string]any) []Event {
	if events, ok := claudeFrame(raw); ok {
		return events
	}
	return genericFrame(raw, raw, claudeStructural)
}

// claudeStructural are Claude's frames with no user-visible text: streaming
// deltas, the system init and hook frames, and rate-limit notices.
var claudeStructural = []string{"stream_event", "system", "rate_limit_event"}

// claudeFrame maps Claude's message and result frames; ok is false for any
// other frame.
//
// Claude's stream-json frames carry a full Anthropic message: content
// blocks hold text, thinking, and tool calls, while usage rides on
// message.usage. The final "result" frame aggregates usage for the whole
// process, so per-message usage is deliberately not emitted — the ledger
// adds every usage event and would double count.
func claudeFrame(raw map[string]any) ([]Event, bool) {
	frameType := frameKind(raw)
	if frameType == "assistant" || frameType == "user" {
		if msg, ok := raw["message"].(map[string]any); ok {
			content := msg["content"]
			if frameType == "user" {
				content = toolResultBlocks(content)
			}
			out := contentEvents(content)
			// The assistant frame names the model that answered, which can
			// differ from the one requested when the harness runs its default.
			if model := firstString(msg, "model"); frameType == "assistant" && model != "" {
				out = append(out, Event{Model: model})
			}
			return out, true
		}
	}
	if frameType == "result" {
		var out []Event
		if isErr, _ := raw["is_error"].(bool); isErr {
			if text := firstString(raw, "result", "error"); text != "" {
				out = append(out, Event{Kind: contracts.LogError, Text: text})
			}
		}
		if usage := usageFromFrame(raw, raw); usage != nil {
			out = append(out, Event{Kind: contracts.LogUsage, Usage: usage})
		}
		return out, true
	}
	return nil, false
}

// claudeFrameSessionID is the session id Claude names on its system/init and
// result frames.
func claudeFrameSessionID(raw map[string]any) string {
	switch firstString(raw, "type") {
	case "system":
		if firstString(raw, "subtype") == "init" {
			return firstString(raw, "session_id")
		}
	case "result":
		return firstString(raw, "session_id")
	}
	return ""
}

// contentEvents turns an Anthropic-style content array into events. Claude puts
// text, thinking, tool calls, and tool results in this shape.
func contentEvents(v any) []Event {
	if text, ok := v.(string); ok {
		return singleText(contracts.LogText, text)
	}
	blocks, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []Event
	for _, block := range blocks {
		m, ok := block.(map[string]any)
		if !ok {
			continue
		}
		switch strings.ToLower(firstString(m, "type")) {
		case "text", "output_text":
			out = append(out, singleText(contracts.LogText, firstString(m, "text"))...)
		case "thinking", "reasoning":
			out = append(out, singleText(contracts.LogReasoning,
				firstString(m, "thinking", "text", "reasoning"))...)
		case "tool_use", "tool_call":
			out = append(out, toolUseEvent(m)...)
		case "tool_result":
			out = append(out, toolResultEvent(m)...)
		}
	}
	return out
}

// toolResultBlocks keeps only the tool_result blocks of a user message. Text in
// a user frame is never the agent's answer: it is the prompt echoed back, or
// text the harness injected on the model's behalf (a loaded skill's "Base
// directory for this skill" body, system reminders). Showing it leaks harness
// internals into the transcript.
func toolResultBlocks(v any) []any {
	blocks, _ := v.([]any)
	var out []any
	for _, block := range blocks {
		if m, ok := block.(map[string]any); ok && strings.EqualFold(firstString(m, "type"), "tool_result") {
			out = append(out, block)
		}
	}
	return out
}

// toolUseEvent summarizes an Anthropic tool_use block the way the harness
// renders it: `$ <command>` for a shell call, `→ Read <path>` for a file, plus
// any remaining arguments.
func toolUseEvent(block map[string]any) []Event {
	name := firstString(block, "name", "tool")
	input, _ := block["input"].(map[string]any)
	summary := toolText(name, input, "")
	if summary == "" {
		return nil
	}
	call := toolCall(firstString(block, "id"), name, input, contracts.ToolRunning)
	return []Event{{Kind: contracts.LogTool, Text: summary, ToolName: name, Tool: call}}
}

// toolResultEvent emits an Anthropic tool_result block, folded into its call
// by tool_use_id.
func toolResultEvent(block map[string]any) []Event {
	text := ""
	switch content := block["content"].(type) {
	case string:
		text = content
	case []any:
		text = contentText(content)
	}
	isErr, _ := block["is_error"].(bool)
	return toolResult(firstString(block, "tool_use_id"), isErr, text, nil)
}
