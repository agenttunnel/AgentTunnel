package providers

import (
	"errors"
	"slices"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// InvocationFunc builds the argv for one session.
type InvocationFunc func(spec SessionSpec) (CommandSpec, error)

// GenericDriver is a data-driven Driver: a harness is described by its binary,
// an argv builder, and a line translator.
type GenericDriver struct {
	kind       contracts.Harness
	binary     string
	invoke     InvocationFunc
	translator Translator
	img        ImageSupport
	sessions   SessionWriter
}

// NewGenericDriver constructs a driver for a harness.
func NewGenericDriver(kind contracts.Harness, binary string, invoke InvocationFunc, translator Translator) *GenericDriver {
	return &GenericDriver{kind: kind, binary: binary, invoke: invoke, translator: translator}
}

// WithImageSupport sets the driver's declared image capability. Unset reads as
// unknown, which degrades to a prompt note.
func (g *GenericDriver) WithImageSupport(s ImageSupport) *GenericDriver {
	g.img = s
	return g
}

// WithSessions sets how the driver writes a conversation as its own session.
func (g *GenericDriver) WithSessions(w SessionWriter) *GenericDriver {
	g.sessions = w
	return g
}

// ImageSupport reports the declared image capability.
func (g *GenericDriver) ImageSupport() ImageSupport { return g.img }

func (g *GenericDriver) Harness() contracts.Harness { return g.kind }
func (g *GenericDriver) Binary() string             { return g.binary }

func (g *GenericDriver) BuildInvocation(spec SessionSpec) (CommandSpec, Translator, error) {
	if spec.Resume && spec.SessionID == "" {
		return CommandSpec{}, nil, errors.New("resume needs the session id to continue")
	}
	cs, err := g.invoke(spec)
	if err != nil {
		return CommandSpec{}, nil, err
	}
	return cs, g.translator, nil
}

// JSONLineTranslator is the any-harness translator: it reads a frame from any
// supported harness by trying Pi's and Claude's grammars, then the generic
// fallback over opencode's nested part, with every harness's structural types.
// Codex and Command Code fall back to it for frames their own grammar does not
// claim.
type JSONLineTranslator struct{}

func (JSONLineTranslator) Translate(line string) []Event {
	return translateLine(line, anyHarnessFrame, anyHarnessSessionID)
}

func anyHarnessFrame(raw map[string]any) []Event {
	if events, ok := piFrame(raw); ok {
		return events
	}
	if events, ok := claudeFrame(raw); ok {
		return events
	}
	return genericFrame(raw, openCodeScope(raw), piStructural, claudeStructural, openCodeStructural)
}

// anyHarnessSessionID is the first session id a harness names on the frame.
func anyHarnessSessionID(raw map[string]any) string {
	for _, session := range []func(map[string]any) string{claudeFrameSessionID, piSessionID, openCodeSessionID} {
		if id := session(raw); id != "" {
			return id
		}
	}
	return ""
}

// neutralStructural are frame types no harness shows text for.
var neutralStructural = []string{"message_start", "message_started", "turn_start", "turn_end"}

// genericFrame maps a frame no harness grammar claimed. The mapping is
// intentionally tolerant — it prefers recognized keys in scope (the frame, or a
// nested payload), then the top level. Frames whose type is neutral or listed in
// structural carry no user-visible text and report only their usage.
func genericFrame(raw, scope map[string]any, structural ...[]string) []Event {
	if usage := usageFromFrame(raw, scope); usage != nil {
		return []Event{{Kind: contracts.LogUsage, Usage: usage}}
	}

	frameType := frameKind(raw)
	switch frameType {
	case "tool", "tool_use", "tool_call":
		return toolEvents(scope)
	case "error":
		return singleText(contracts.LogError, firstString(scope, "text", "message", "error"))
	}
	if slices.Contains(neutralStructural, frameType) {
		return nil
	}
	for _, types := range structural {
		if slices.Contains(types, frameType) {
			return nil
		}
	}

	kind := contracts.LogText
	switch frameType {
	case "reasoning", "thinking":
		kind = contracts.LogReasoning
	}

	text := firstString(scope, "text", "message", "content", "delta")
	if text == "" {
		text = firstString(raw, "text", "message", "content", "delta")
	}
	if text == "" {
		return nil
	}
	return singleText(kind, text)
}
