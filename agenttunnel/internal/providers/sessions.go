package providers

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// No harness reads another's sessions, so a thread that moves between harnesses
// is written out again in the new one's own format. The harness then resumes it
// like a session it ran itself: earlier turns are real turns, not prompt text.
// Hidden reasoning is left behind, since no provider takes another's.

// Turn is one exchange in no harness's format: what the user said, then what
// the agent said and did.
type Turn struct {
	At     time.Time
	Prompt string
	Images []ImageInput
	Steps  []Step
}

// Step is one stretch of a reply: prose, then the tools called after it.
type Step struct {
	Text  string
	Calls []Call
}

// Call is one tool call with its result.
type Call struct {
	// Tool is the name the harness that ran it used.
	Tool    string
	Command string
	Path    string
	// Detail is the call as logged, for one that is neither.
	Detail string
	Output string
	Failed bool
}

// SessionWriter saves turns as one harness's session for workdir and returns
// what SessionSpec.SessionID takes to resume it.
type SessionWriter func(ctx context.Context, workdir string, turns []Turn) (string, error)

// ErrNoSessionWriter is a harness whose sessions cannot be written.
var ErrNoSessionWriter = errors.New("harness sessions cannot be written")

// WriteSession writes turns as a session of harness h.
func (r *Registry) WriteSession(ctx context.Context, h contracts.Harness, workdir string, turns []Turn) (string, error) {
	d, ok := r.Get(h)
	if !ok {
		return "", ErrNoSessionWriter
	}
	g, ok := d.(*GenericDriver)
	if !ok || g.sessions == nil {
		return "", ErrNoSessionWriter
	}
	if len(turns) == 0 {
		return "", errors.New("no turns to write")
	}
	// Harnesses key sessions by the process's working directory, which has its
	// symlinks resolved.
	abs, err := filepath.Abs(workdir)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	// A message of images alone still needs words: APIs reject empty text.
	turns = slices.Clone(turns)
	for i := range turns {
		if strings.TrimSpace(turns[i].Prompt) == "" {
			turns[i].Prompt = "(no text)"
		}
	}
	return g.sessions(ctx, abs, turns)
}

// noReply stands in for the reply of a turn that never got one, so user and
// assistant keep alternating.
const noReply = "(this turn ended before a reply)"

// steps is a turn's reply with nothing empty in it, ending in words: APIs
// reject a history whose last tool result was never answered.
func (t Turn) steps() []Step {
	var out []Step
	for _, s := range t.Steps {
		if strings.TrimSpace(s.Text) != "" || len(s.Calls) > 0 {
			out = append(out, s)
		}
	}
	if len(out) == 0 || len(out[len(out)-1].Calls) > 0 {
		out = append(out, Step{Text: noReply})
	}
	return out
}

func (c Call) result() string {
	if strings.TrimSpace(c.Output) == "" {
		return "(no output recorded)"
	}
	return c.Output
}

var badToolName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// native names a call the way a harness's own tools are named: shell commands
// move to its shell tool, everything else keeps the name it ran under.
func (c Call) native(shell, commandKey, pathKey string) (string, map[string]any) {
	if c.Command != "" {
		return shell, map[string]any{commandKey: c.Command}
	}
	name := badToolName.ReplaceAllString(c.Tool, "_")
	if name == "" {
		name = "tool"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	if c.Path != "" {
		return name, map[string]any{pathKey: c.Path}
	}
	return name, map[string]any{"detail": c.Detail}
}

// imageData reads an attachment as base64. A missing file is left out.
func imageData(img ImageInput) (string, bool) {
	data, err := os.ReadFile(img.Path)
	if err != nil {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(data), true
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return b
}

func formatUUID(b []byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func uuidV4() string {
	b := randomBytes(16)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return formatUUID(b)
}

// uuidV7 is time-ordered, the form codex mints.
func uuidV7(at time.Time) string {
	b := randomBytes(16)
	ms := at.UnixMilli()
	for i := range 6 {
		b[i] = byte(ms >> (8 * (5 - i)))
	}
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	return formatUUID(b)
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// homeDir is a harness's state directory: the one its environment variable
// names, else the default under the user's home.
func homeDir(env string, def ...string) (string, error) {
	if dir := os.Getenv(env); env != "" && dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{home}, def...)...), nil
}

// writeJSONL writes a new session file. Sessions hold the conversation, so the
// file is private to the user.
func writeJSONL(path string, records []any) error {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	for _, r := range records {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// writeClaudeSession writes ~/.claude/projects/<cwd>/<uuid>.jsonl.
func writeClaudeSession(_ context.Context, workdir string, turns []Turn) (string, error) {
	root, err := homeDir("CLAUDE_CONFIG_DIR", ".claude")
	if err != nil {
		return "", err
	}
	// Past this length claude shortens the directory name with its own hash.
	slug := nonAlnum.ReplaceAllString(workdir, "-")
	if len(slug) > 200 {
		return "", errors.New("working directory path is too long to name a claude session")
	}
	id := uuidV4()
	var records []any
	var parent any
	calls := 0
	add := func(kind string, at time.Time, message map[string]any) {
		uuid := uuidV4()
		records = append(records, map[string]any{
			"type": kind, "uuid": uuid, "parentUuid": parent, "sessionId": id,
			"timestamp": stamp(at), "cwd": workdir, "isSidechain": false,
			"userType": "external", "message": message,
		})
		parent = uuid
	}
	for _, t := range turns {
		var content []any
		for _, img := range t.Images {
			if data, ok := imageData(img); ok {
				content = append(content, map[string]any{"type": "image", "source": map[string]any{
					"type": "base64", "media_type": img.Mime, "data": data,
				}})
			}
		}
		content = append(content, map[string]any{"type": "text", "text": t.Prompt})
		add("user", t.At, map[string]any{"role": "user", "content": content})
		for _, s := range t.steps() {
			var blocks, results []any
			if strings.TrimSpace(s.Text) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": s.Text})
			}
			for _, c := range s.Calls {
				calls++
				callID := fmt.Sprintf("toolu_history%d", calls)
				name, input := c.native("Bash", "command", "file_path")
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": callID, "name": name, "input": input})
				results = append(results, map[string]any{"type": "tool_result", "tool_use_id": callID, "content": c.result(), "is_error": c.Failed})
			}
			stop := "end_turn"
			if len(results) > 0 {
				stop = "tool_use"
			}
			add("assistant", t.At, map[string]any{
				"id": "msg_" + strings.ReplaceAll(uuidV4(), "-", ""), "type": "message", "role": "assistant",
				"model": "claude-history", "content": blocks, "stop_reason": stop, "stop_sequence": nil,
				"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
			})
			if len(results) > 0 {
				add("user", t.At, map[string]any{"role": "user", "content": results})
			}
		}
	}
	return id, writeJSONL(filepath.Join(root, "projects", slug, id+".jsonl"), records)
}

// writeCodexSession writes a rollout file under ~/.codex/sessions. The
// response_item lines are what the model is sent; the event_msg lines are what
// codex shows as the conversation.
func writeCodexSession(_ context.Context, workdir string, turns []Turn) (string, error) {
	root, err := homeDir("CODEX_HOME", ".codex")
	if err != nil {
		return "", err
	}
	now := time.Now()
	id := uuidV7(now)
	var records []any
	line := func(at time.Time, kind string, payload map[string]any) {
		records = append(records, map[string]any{"timestamp": stamp(at), "type": kind, "payload": payload})
	}
	// No model_provider: codex refuses to resume a session under a provider
	// other than the one it records.
	line(turns[0].At, "session_meta", map[string]any{
		"id": id, "timestamp": stamp(turns[0].At), "cwd": workdir, "originator": "codex_exec",
		"cli_version": "0.0.0", "source": "exec",
	})
	calls := 0
	for _, t := range turns {
		content := []any{map[string]any{"type": "input_text", "text": t.Prompt}}
		for _, img := range t.Images {
			if data, ok := imageData(img); ok {
				content = append(content, map[string]any{"type": "input_image", "image_url": "data:" + img.Mime + ";base64," + data})
			}
		}
		line(t.At, "response_item", map[string]any{"type": "message", "role": "user", "content": content})
		line(t.At, "event_msg", map[string]any{"type": "user_message", "message": t.Prompt, "images": []any{}})
		for _, s := range t.steps() {
			if strings.TrimSpace(s.Text) != "" {
				line(t.At, "response_item", map[string]any{"type": "message", "role": "assistant", "content": []any{
					map[string]any{"type": "output_text", "text": s.Text},
				}})
				line(t.At, "event_msg", map[string]any{"type": "agent_message", "message": s.Text})
			}
			ids := make([]string, len(s.Calls))
			for i, c := range s.Calls {
				calls++
				ids[i] = fmt.Sprintf("call_history%d", calls)
				name, input := c.native("exec_command", "cmd", "path")
				args, err := json.Marshal(input)
				if err != nil {
					return "", err
				}
				line(t.At, "response_item", map[string]any{"type": "function_call", "name": name, "arguments": string(args), "call_id": ids[i]})
			}
			for i, c := range s.Calls {
				line(t.At, "response_item", map[string]any{"type": "function_call_output", "call_id": ids[i], "output": c.result()})
			}
		}
	}
	local := now.Local()
	path := filepath.Join(root, "sessions", local.Format("2006/01/02"),
		"rollout-"+local.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	return id, writeJSONL(path, records)
}

// treeLog builds the line format pi and command code share: a header, then
// entries chained by parent id.
type treeLog struct {
	records []any
	parent  any
}

func newTreeLog(id, workdir string, at time.Time) *treeLog {
	return &treeLog{records: []any{map[string]any{
		"type": "session", "version": 3, "id": id, "timestamp": stamp(at), "cwd": workdir,
	}}}
}

func (l *treeLog) add(at time.Time, message map[string]any) {
	id := fmt.Sprintf("%x", randomBytes(4))
	l.records = append(l.records, map[string]any{
		"type": "message", "id": id, "parentId": l.parent, "timestamp": stamp(at), "message": message,
	})
	l.parent = id
}

// writePiSession writes pi's session file and returns its path, which resumes
// it wherever the user's session directory setting points.
func writePiSession(_ context.Context, workdir string, turns []Turn) (string, error) {
	dir := os.Getenv("PI_CODING_AGENT_SESSION_DIR")
	if dir == "" {
		agent, err := homeDir("PI_CODING_AGENT_DIR", ".pi", "agent")
		if err != nil {
			return "", err
		}
		safe := strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(strings.TrimLeft(workdir, `/\`))
		dir = filepath.Join(agent, "sessions", "--"+safe+"--")
	}
	now := time.Now()
	id := uuidV7(now)
	log := newTreeLog(id, workdir, turns[0].At)
	// The provider is one pi does not know, so a resumed run keeps the user's
	// default model instead of restoring this one.
	assistant := func(at time.Time, content []any, stop string) {
		zero := map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0}
		log.add(at, map[string]any{
			"role": "assistant", "content": content, "api": "anthropic-messages",
			"provider": "agenttunnel", "model": "history", "stopReason": stop, "timestamp": at.UnixMilli(),
			"usage": map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 0, "cost": zero},
		})
	}
	calls := 0
	for _, t := range turns {
		content := []any{map[string]any{"type": "text", "text": t.Prompt}}
		for _, img := range t.Images {
			if data, ok := imageData(img); ok {
				content = append(content, map[string]any{"type": "image", "data": data, "mimeType": img.Mime})
			}
		}
		log.add(t.At, map[string]any{"role": "user", "content": content, "timestamp": t.At.UnixMilli()})
		for _, s := range t.steps() {
			var blocks []any
			if strings.TrimSpace(s.Text) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": s.Text})
			}
			ids := make([]string, len(s.Calls))
			names := make([]string, len(s.Calls))
			for i, c := range s.Calls {
				calls++
				ids[i] = fmt.Sprintf("call_history%d", calls)
				var input map[string]any
				names[i], input = c.native("bash", "command", "path")
				blocks = append(blocks, map[string]any{"type": "toolCall", "id": ids[i], "name": names[i], "arguments": input})
			}
			stop := "stop"
			if len(s.Calls) > 0 {
				stop = "toolUse"
			}
			assistant(t.At, blocks, stop)
			for i, c := range s.Calls {
				log.add(t.At, map[string]any{
					"role": "toolResult", "toolCallId": ids[i], "toolName": names[i], "isError": c.Failed,
					"content": []any{map[string]any{"type": "text", "text": c.result()}}, "timestamp": t.At.UnixMilli(),
				})
			}
		}
	}
	path := filepath.Join(dir, strings.NewReplacer(":", "-", ".", "-").Replace(stamp(now))+"_"+id+".jsonl")
	return path, writeJSONL(path, log.records)
}

// commandCodeSlug names a project directory as command code does:
// "/Users/a/AgentTunnel" is "users-a-agent-tunnel".
func commandCodeSlug(path string) string {
	var b strings.Builder
	var prev rune
	for _, r := range path {
		switch {
		case r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r):
			if b.Len() > 0 && prev != '-' {
				b.WriteByte('-')
				prev = '-'
			}
			continue
		case unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev)):
			b.WriteByte('-')
		}
		b.WriteRune(unicode.ToLower(r))
		prev = r
	}
	return strings.Trim(b.String(), "-")
}

// writeCommandCodeSession writes command code's session file and returns its
// path. The path resumes it even if the directory name above differs from the
// one command code would pick.
func writeCommandCodeSession(_ context.Context, workdir string, turns []Turn) (string, error) {
	root, err := homeDir("", ".commandcode")
	if err != nil {
		return "", err
	}
	id := uuidV4()
	log := newTreeLog(id, workdir, turns[0].At)
	add := func(at time.Time, role, source string, content []any) {
		log.add(at, map[string]any{"role": role, "content": content, "meta": map[string]any{
			"source": source, "createdAt": at.UnixMilli(), "messageId": uuidV4(),
		}})
	}
	calls := 0
	for _, t := range turns {
		// Command code takes no images, so it gets their paths.
		text := t.Prompt
		for _, img := range t.Images {
			text += "\n[attached image: " + img.Path + "]"
		}
		add(t.At, "user", "user", []any{map[string]any{"type": "text", "text": text}})
		for _, s := range t.steps() {
			var blocks, results []any
			if strings.TrimSpace(s.Text) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": s.Text})
			}
			for _, c := range s.Calls {
				calls++
				callID := fmt.Sprintf("call_history%d", calls)
				name, input := c.native("shell_command", "command", "file_path")
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": callID, "name": name, "input": input})
				results = append(results, map[string]any{"type": "tool_result", "tool_use_id": callID,
					"content": []any{map[string]any{"type": "text", "text": c.result()}}, "is_error": c.Failed})
			}
			add(t.At, "assistant", "model", blocks)
			if len(results) > 0 {
				add(t.At, "user", "tool", results)
			}
		}
	}
	path := filepath.Join(root, "projects", commandCodeSlug(workdir), id+".jsonl")
	return path, writeJSONL(path, log.records)
}

// writeOpenCodeSession builds the document `opencode session export` prints and
// imports it, since opencode keeps sessions in its own database.
func writeOpenCodeSession(ctx context.Context, workdir string, turns []Turn) (string, error) {
	id := fmt.Sprintf("ses_%012x%x", turns[0].At.UnixMilli(), randomBytes(8))
	var messages []any
	n := 0
	nextID := func() string {
		n++
		return fmt.Sprintf("msg_%s%05d", strings.TrimPrefix(id, "ses_"), n)
	}
	calls := 0
	for _, t := range turns {
		files := []any{}
		for _, img := range t.Images {
			if data, ok := imageData(img); ok {
				files = append(files, map[string]any{"data": data, "mime": img.Mime, "name": img.Name, "source": map[string]any{"type": "inline"}})
			}
		}
		at := t.At.UnixMilli()
		messages = append(messages, map[string]any{
			"id": nextID(), "type": "user", "text": t.Prompt, "files": files, "time": map[string]any{"created": at},
		})
		for _, s := range t.steps() {
			var content []any
			if strings.TrimSpace(s.Text) != "" {
				content = append(content, map[string]any{"type": "text", "text": s.Text})
			}
			for _, c := range s.Calls {
				calls++
				name, input := c.native("bash", "command", "filePath")
				state := map[string]any{"status": "completed", "input": input, "metadata": map[string]any{},
					"content": []any{map[string]any{"type": "text", "text": c.result()}}}
				if c.Failed {
					state["status"] = "error"
					state["error"] = map[string]any{"type": "unknown", "message": c.result()}
				}
				content = append(content, map[string]any{"type": "tool", "id": fmt.Sprintf("call_history%d", calls),
					"name": name, "state": state, "time": map[string]any{"created": at, "completed": at}})
			}
			finish := "stop"
			if len(s.Calls) > 0 {
				finish = "tool-calls"
			}
			messages = append(messages, map[string]any{
				"id": nextID(), "type": "assistant", "agent": "build", "content": content, "finish": finish,
				"model": map[string]any{"providerID": "agenttunnel", "id": "history"},
				"time":  map[string]any{"created": at, "completed": at},
			})
		}
	}
	title := turns[0].Prompt
	if r := []rune(title); len(r) > 60 {
		title = string(r[:60])
	}
	doc, err := json.Marshal(map[string]any{
		"info": map[string]any{
			"id": id, "projectID": "global", "title": title, "cost": 0,
			"tokens":   map[string]any{"input": 0, "output": 0, "reasoning": 0, "cache": map[string]any{"read": 0, "write": 0}},
			"time":     map[string]any{"created": turns[0].At.UnixMilli(), "updated": turns[len(turns)-1].At.UnixMilli()},
			"location": map[string]any{"directory": workdir},
		},
		"messages": messages,
	})
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "agenttunnel-session-*.json")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(doc)
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "opencode", "session", "import", "--directory", workdir, f.Name())
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("opencode session import: %w: %s", err, truncate(strings.TrimSpace(string(out)), 500))
	}
	return id, nil
}
