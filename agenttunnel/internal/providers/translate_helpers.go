package providers

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// decodeFrame parses one stdout line. A blank line yields nothing; a line that
// is not JSON yields its fallback events; a JSON object yields raw and ok.
func decodeFrame(line string) (raw map[string]any, fallback []Event, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil, nil, false
	}
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		// A non-JSON line is still one complete output line: the scanner
		// stripped its terminator, so restore it. Without it, two adjacent
		// prose lines merge when consumers reassemble the stream, which
		// corrupts printed tool commands next to other output.
		return nil, []Event{{Kind: contracts.LogText, Text: line + "\n"}}, false
	}
	return raw, nil, true
}

// translateLine is a harness translator's whole pipeline: decode the line, map
// the frame to events with the harness's grammar, then stamp the harness's
// session id on them.
func translateLine(line string, frame func(map[string]any) []Event, session func(map[string]any) string) []Event {
	raw, fallback, ok := decodeFrame(line)
	if !ok {
		return fallback
	}
	return attachSession(frame(raw), session(raw))
}

// attachSession stamps the harness's session id on a frame's events. It rides
// on the frame's first event; a frame with no other output is a session-only
// event. The orchestrator keeps only the latest id.
func attachSession(events []Event, id string) []Event {
	if id == "" {
		return events
	}
	if len(events) == 0 {
		return []Event{{HarnessSession: id}}
	}
	events[0].HarnessSession = id
	return events
}

// frameKind is a frame's lower-cased type, which harnesses name type, role or
// kind.
func frameKind(raw map[string]any) string {
	return strings.ToLower(firstString(raw, "type", "role", "kind"))
}

// toolEvents turns a tool frame into a readable summary plus its output. The
// summary mirrors what the harness shows in its own TUI: `$ <command>` for a
// shell call, `→ Read <path>` for a file read, followed by every argument the
// harness sent that the summary does not already show.
func toolEvents(scope map[string]any) []Event {
	name := firstString(scope, "tool", "name", "toolName")
	state, _ := scope["state"].(map[string]any)
	input, _ := state["input"].(map[string]any)
	// As with the rest of this translator, tolerate harnesses that put the
	// call's arguments at the frame's top level instead of under state.
	if len(input) == 0 {
		input, _ = scope["args"].(map[string]any)
	}
	if len(input) == 0 {
		input, _ = scope["input"].(map[string]any)
	}

	summary := toolText(name, input, firstString(state, "title"))
	// opencode reports a call once, finished, with its timing, exit code, and
	// (for edits) a real unified diff under state.metadata.
	id := firstString(scope, "callID", "callId", "id")
	if summary == "" {
		id = ""
	}
	failed := strings.EqualFold(firstString(state, "status"), "error")
	var out []Event
	if summary != "" {
		call := toolCall(id, name, input, contracts.ToolRunning)
		if call != nil {
			call.Status = openCodeStatus(firstString(state, "status"))
			meta, _ := state["metadata"].(map[string]any)
			if _, ok := meta["exit"].(float64); ok {
				exit := int(intField(meta, "exit"))
				call.ExitCode = &exit
			}
			if diff := firstString(meta, "diff"); diff != "" {
				call.Diff = capDiff(strings.TrimRight(diff, "\n"))
			}
			if t, ok := state["time"].(map[string]any); ok {
				if start, end := intField(t, "start"), intField(t, "end"); start > 0 && end >= start {
					call.DurationMs = end - start
				}
			}
		}
		out = append(out, Event{Kind: contracts.LogTool, Text: summary, ToolName: name, Tool: call})
	}
	output := firstString(state, "output", "result")
	if failed && output == "" {
		output = firstString(state, "error")
	}
	if output != "" {
		out = append(out, toolResult(id, failed, output, nil)...)
	}
	return out
}

// toolText renders a tool call for the log: the harness-style summary, then the
// remaining arguments as one "key: value" line each. Shell commands stay on the
// summary line verbatim, so a multi-line command keeps its shape in the
// monospace log.
func toolText(name string, args map[string]any, title string) string {
	summary, shown := toolSummary(name, args, title)
	if summary == "" {
		return ""
	}
	return summary + toolDetail(args, shown)
}

// toolSummary names a call the way the harness TUI does and reports the
// argument keys already visible on that line.
func toolSummary(name string, args map[string]any, title string) (string, []string) {
	if command, key := pickString(args, "command", "cmd"); command != "" {
		return "$ " + command, []string{key}
	}
	if target, key := pickString(args, "file_path", "filePath", "path", "file", "pattern", "query", "url"); target != "" {
		return "→ " + titleFirst(name) + " " + target, []string{key}
	}
	if title != "" {
		return "→ " + titleFirst(name) + " " + title, nil
	}
	if name != "" {
		return "→ " + titleFirst(name), nil
	}
	return "", nil
}

// toolDetail lists the arguments a summary does not show, sorted by key so the
// same call always renders the same way. Values stay verbatim (multi-line
// commands and prompts keep their shape); long values are truncated so a Write
// payload cannot flood the log.
func toolDetail(args map[string]any, shown []string) string {
	if len(args) == 0 {
		return ""
	}
	skip := make(map[string]bool, len(shown))
	for _, key := range shown {
		skip[key] = true
	}
	keys := make([]string, 0, len(args))
	for key := range args {
		if !skip[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		value := toolValue(args[key])
		if value == "" {
			continue
		}
		b.WriteString("\n  ")
		b.WriteString(key)
		b.WriteString(": ")
		b.WriteString(value)
	}
	return truncate(b.String(), 2000)
}

// toolValue renders one argument value: strings verbatim, everything else as
// compact JSON.
func toolValue(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		if strings.TrimSpace(value) == "" {
			return ""
		}
		return truncate(strings.TrimRight(value, "\n"), 800)
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			return ""
		}
		return truncate(string(raw), 800)
	}
}

// contentText joins the text blocks of a Pi/Anthropic-style content array.
func contentText(v any) string {
	blocks, ok := v.([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, block := range blocks {
		m, ok := block.(map[string]any)
		if !ok {
			continue
		}
		if text := firstString(m, "text"); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func singleText(kind contracts.LogKind, text string) []Event {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return []Event{{Kind: kind, Text: text}}
}

func titleFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n… (truncated)"
}

// usageFromFrame looks for token accounting in either the nested scope or the
// top level. opencode reports usage as part.tokens (+ part.cost) on the
// step-finish frame; other harnesses use a top-level "usage" object.
func usageFromFrame(raw, scope map[string]any) *contracts.TokenUsage {
	if usage := usageFromMap(scope); usage != nil {
		addFrameCost(usage, scope)
		return usage
	}
	if usage := usageFromMap(raw); usage != nil {
		addFrameCost(usage, raw)
		return usage
	}
	tokens, ok := scope["tokens"].(map[string]any)
	if !ok {
		return nil
	}
	usage := &contracts.TokenUsage{
		InputTokens:     intField(tokens, "input", "input_tokens", "inputTokens", "prompt_tokens"),
		OutputTokens:    intField(tokens, "output", "output_tokens", "outputTokens", "completion_tokens"),
		ReasoningTokens: intField(tokens, "reasoning", "reasoning_tokens"),
		CachedTokens:    intField(tokens, "cached", "cached_tokens", "cache_read_input_tokens"),
		CostUSD:         floatField(scope, "cost", "cost_usd", "costUsd", "total_cost_usd"),
		ToolUses:        intField(tokens, "tool_uses", "toolUses"),
	}
	if cache, ok := tokens["cache"].(map[string]any); ok {
		usage.CachedTokens += intField(cache, "read") + intField(cache, "write")
	}
	if *usage == (contracts.TokenUsage{}) {
		return nil
	}
	return usage
}

func usageFromMap(m map[string]any) *contracts.TokenUsage {
	return usageFromValue(m["usage"])
}

// addFrameCost picks up cost reported beside a usage object rather than inside
// it, as Claude's result frame does with total_cost_usd.
func addFrameCost(u *contracts.TokenUsage, frame map[string]any) {
	if u.CostUSD == 0 {
		u.CostUSD = floatField(frame, "total_cost_usd", "cost_usd", "costUsd")
	}
}

// usageFromValue parses the common usage object shapes. Pi reports short keys
// (input/output/cacheRead/cacheWrite/reasoning) and a nested cost object; other
// harnesses use *_tokens keys with a flat cost. Claude separates cache reads
// from cache writes, so both count as cached tokens.
func usageFromValue(v any) *contracts.TokenUsage {
	u, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	usage := contracts.TokenUsage{
		InputTokens:     intField(u, "input", "input_tokens", "inputTokens", "prompt_tokens"),
		OutputTokens:    intField(u, "output", "output_tokens", "outputTokens", "completion_tokens"),
		ReasoningTokens: intField(u, "reasoning", "reasoning_tokens"),
		CachedTokens: intField(u, "cached", "cached_tokens", "cachedTokens",
			"cache_read_input_tokens", "cacheReadInputTokens"),
		ToolUses: intField(u, "tool_uses", "toolUses"),
	}
	usage.CachedTokens += intField(u, "cache_creation_input_tokens", "cacheCreationInputTokens")
	if details, ok := u["output_tokens_details"].(map[string]any); ok {
		usage.ReasoningTokens += intField(details, "thinking_tokens", "reasoning_tokens")
	}
	if cache, ok := u["cache"].(map[string]any); ok {
		usage.CachedTokens += intField(cache, "read") + intField(cache, "write")
	}
	usage.CachedTokens += intField(u, "cacheRead", "cache_read") + intField(u, "cacheWrite", "cache_write")
	if cost, ok := u["cost"].(map[string]any); ok {
		usage.CostUSD = floatField(cost, "total", "cost", "usd")
	} else {
		usage.CostUSD = floatField(u, "cost_usd", "costUsd", "total_cost_usd")
	}
	if usage == (contracts.TokenUsage{}) {
		return nil
	}
	return &usage
}

func firstString(m map[string]any, keys ...string) string {
	value, _ := pickString(m, keys...)
	return value
}

// pickString returns the first non-empty string among keys, plus the key it
// came from so callers can skip that argument when listing the rest.
func pickString(m map[string]any, keys ...string) (string, string) {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v, k
		}
	}
	return "", ""
}

func intField(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return int64(v)
		case int64:
			return v
		case json.Number:
			if n, err := v.Int64(); err == nil {
				return n
			}
		}
	}
	return 0
}

func floatField(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case json.Number:
			if f, err := v.Float64(); err == nil {
				return f
			}
		}
	}
	return 0
}
