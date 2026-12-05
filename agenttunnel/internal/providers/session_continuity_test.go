package providers

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// visible drops session-only events, so a test about a frame's visible output
// can count log events without counting the session id beside them.
func visible(evs []Event) []Event {
	out := evs[:0:0]
	for _, ev := range evs {
		if ev.Kind == "" && ev.HarnessSession != "" {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// builtin returns the shipped driver for a harness, so the tests exercise the
// same wiring the daemon uses.
func builtin(t *testing.T, h contracts.Harness) Driver {
	t.Helper()
	for _, d := range BuiltinDrivers() {
		if d.Harness() == h {
			return d
		}
	}
	t.Fatalf("no builtin driver for %s", h)
	return nil
}

// valueAfter returns the argument that follows flag, or "" when flag is absent.
func valueAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

const claudeSessionUUID = "8f1c2d3e-4b5a-4c6d-8e7f-900112233445"

func TestSessionIDFromFrames(t *testing.T) {
	cases := []struct {
		name string
		tr   Translator
		line string
		want string
	}{
		{"claude init", JSONLineTranslator{},
			`{"type":"system","subtype":"init","cwd":"/repo","session_id":"` + claudeSessionUUID + `","model":"claude-sonnet-5-5","permissionMode":"bypassPermissions"}`,
			claudeSessionUUID},
		{"claude result", JSONLineTranslator{},
			`{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"` + claudeSessionUUID + `","usage":{"input_tokens":2,"output_tokens":4}}`,
			claudeSessionUUID},
		{"claude assistant frame is not a capture point", JSONLineTranslator{}, claudeAssistantText, ""},
		{"opencode event", JSONLineTranslator{}, openCodeText, "ses_x"},
		{"opencode non-ses sessionID ignored", JSONLineTranslator{},
			`{"type":"text","sessionID":"abc","part":{"type":"text","text":"x"}}`, ""},
		{"codex thread started", CodexTranslator{}, `{"type":"thread.started","thread_id":"019a-codex-1"}`, "019a-codex-1"},
		{"codex turn started", CodexTranslator{}, `{"type":"turn.started"}`, ""},
		{"pi session header", JSONLineTranslator{},
			`{"type":"session","version":3,"id":"0f9c-pi-1","timestamp":"2026-12-01T10:00:00Z","cwd":"/repo"}`, "0f9c-pi-1"},
		{"pi header without id", JSONLineTranslator{}, `{"type":"session","version":3}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			// The id rides on the frame's first event, which may also log the
			// frame's output, so only the captured id is checked here.
			for _, ev := range c.tr.Translate(c.line) {
				if ev.HarnessSession != "" {
					got = append(got, ev.HarnessSession)
				}
			}
			switch {
			case c.want == "" && len(got) != 0:
				t.Fatalf("captured %v, want none", got)
			case c.want != "" && !slices.Equal(got, []string{c.want}):
				t.Fatalf("captured %v, want [%s]", got, c.want)
			}
		})
	}
}

func TestCodexResumeArgs(t *testing.T) {
	fakeCodex(t, "Usage: codex exec [OPTIONS]\n  --json\n  --dangerously-bypass-hook-trust")
	d := builtin(t, contracts.HarnessCodex)

	fresh, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fresh.Args, "resume") || fresh.Args[0] != "exec" || fresh.Args[len(fresh.Args)-1] != "hi" {
		t.Fatalf("fresh args = %v", fresh.Args)
	}

	resume, _, err := d.BuildInvocation(SessionSpec{Prompt: "again", SessionID: "019a-codex-1", Resume: true, Model: "gpt-x"})
	if err != nil {
		t.Fatal(err)
	}
	args := resume.Args
	if !slices.Equal(args[:2], []string{"exec", "resume"}) {
		t.Fatalf("resume args = %v, want exec resume first", args)
	}
	// Permission flags ride a resume too: a resumed process gets none from the old one.
	if !slices.Contains(args, "--dangerously-bypass-approvals-and-sandbox") {
		t.Fatalf("resume lost the approval bypass: %v", args)
	}
	if slices.Contains(args, "-s") || slices.Contains(args, "--sandbox") {
		t.Fatalf("resume must not pass --sandbox (exec-only flag): %v", args)
	}
	if !slices.Contains(args, "--json") || valueAfter(args, "-m") != "gpt-x" {
		t.Fatalf("resume dropped json/model: %v", args)
	}
	if n := len(args); args[n-2] != "019a-codex-1" || args[n-1] != "again" {
		t.Fatalf("resume must end with <id> <prompt>: %v", args)
	}

	if _, _, err := d.BuildInvocation(SessionSpec{Prompt: "x", Resume: true}); err == nil {
		t.Fatal("resume without a session id built an invocation")
	}
}

func TestClaudeResumeAndSessionIDArgs(t *testing.T) {
	d := builtin(t, contracts.HarnessClaude)

	resume, _, err := d.BuildInvocation(SessionSpec{Prompt: "again", SessionID: claudeSessionUUID, Resume: true})
	if err != nil {
		t.Fatal(err)
	}
	if valueAfter(resume.Args, "--resume") != claudeSessionUUID || slices.Contains(resume.Args, "--session-id") {
		t.Fatalf("resume args = %v", resume.Args)
	}
	if !slices.Contains(resume.Args, "--dangerously-skip-permissions") {
		t.Fatalf("resume lost the permission flag: %v", resume.Args)
	}
	if resume.Args[len(resume.Args)-1] != "again" {
		t.Fatalf("prompt must stay the last argument: %v", resume.Args)
	}

	first, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi", SessionID: claudeSessionUUID})
	if err != nil {
		t.Fatal(err)
	}
	if valueAfter(first.Args, "--session-id") != claudeSessionUUID || slices.Contains(first.Args, "--resume") {
		t.Fatalf("first-run args = %v", first.Args)
	}

	plain, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(plain.Args, "--session-id") || slices.Contains(plain.Args, "--resume") {
		t.Fatalf("a session-less run must not name a session: %v", plain.Args)
	}

	if _, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi", SessionID: "not-a-uuid"}); err == nil {
		t.Fatal("claude accepted a non-UUID session id")
	}
}

func TestClaudeSystemPromptFileWrittenAndReleased(t *testing.T) {
	d := builtin(t, contracts.HarnessClaude)
	cs, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi", SystemPrompt: "ROLE TEXT"})
	if err != nil {
		t.Fatal(err)
	}
	path := valueAfter(cs.Args, "--append-system-prompt-file")
	if path == "" {
		t.Fatalf("no --append-system-prompt-file: %v", cs.Args)
	}
	if cs.Args[len(cs.Args)-1] != "hi" {
		t.Fatalf("argv prompt must stay the bare prompt for claude: %v", cs.Args)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "ROLE TEXT" {
		t.Fatalf("system prompt file = %q, %v", b, err)
	}
	if cs.Cleanup == nil {
		t.Fatal("system prompt file has no cleanup")
	}
	cs.Cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file survived cleanup: %v", err)
	}

	plain, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(plain.Args, "--append-system-prompt-file") || plain.Cleanup != nil {
		t.Fatalf("no system prompt, but got %v (cleanup nil=%v)", plain.Args, plain.Cleanup == nil)
	}
}

func TestSystemPromptPrependedForHarnessesWithoutChannel(t *testing.T) {
	fakeCodex(t, "--json")
	const want = "ROLE\n\nhi"
	spec := SessionSpec{Prompt: "hi", SystemPrompt: "ROLE"}

	cs, _, err := builtin(t, contracts.HarnessOpenCode).BuildInvocation(spec)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Args[len(cs.Args)-1] != want {
		t.Fatalf("opencode prompt = %q", cs.Args[len(cs.Args)-1])
	}

	cs, _, err = builtin(t, contracts.HarnessCodex).BuildInvocation(spec)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Args[len(cs.Args)-1] != want {
		t.Fatalf("codex prompt = %q", cs.Args[len(cs.Args)-1])
	}

	cs, _, err = builtin(t, contracts.HarnessPi).BuildInvocation(spec)
	if err != nil {
		t.Fatal(err)
	}
	if valueAfter(cs.Args, "-p") != want {
		t.Fatalf("pi args = %v", cs.Args)
	}

	cs, _, err = builtin(t, contracts.HarnessCommandCode).BuildInvocation(spec)
	if err != nil {
		t.Fatal(err)
	}
	if valueAfter(cs.Args, "-p") != want {
		t.Fatalf("commandcode args = %v", cs.Args)
	}
}

func TestOpenCodeSessionArgs(t *testing.T) {
	d := builtin(t, contracts.HarnessOpenCode)
	resume, _, err := d.BuildInvocation(SessionSpec{Prompt: "again", SessionID: "ses_abc", Resume: true})
	if err != nil {
		t.Fatal(err)
	}
	if valueAfter(resume.Args, "--session") != "ses_abc" {
		t.Fatalf("resume args = %v", resume.Args)
	}
	if !slices.Contains(resume.Args, "--auto") {
		t.Fatalf("resume lost auto-approval: %v", resume.Args)
	}
	fresh, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fresh.Args, "--session") {
		t.Fatalf("a fresh run must not name a session: %v", fresh.Args)
	}
}

func TestPiKeepsSessionAndResumesIt(t *testing.T) {
	d := builtin(t, contracts.HarnessPi)
	fresh, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fresh.Args, "--no-session") {
		t.Fatalf("fresh pi run is ephemeral; no id could be captured: %v", fresh.Args)
	}

	resume, _, err := d.BuildInvocation(SessionSpec{Prompt: "again", SessionID: "0f9c-pi-1", Resume: true})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(resume.Args, "--no-session") {
		t.Fatalf("pi resume must not drop the session: %v", resume.Args)
	}
	if valueAfter(resume.Args, "--session") != "0f9c-pi-1" {
		t.Fatalf("resume args = %v", resume.Args)
	}

	chosen, _, err := d.BuildInvocation(SessionSpec{Prompt: "hi", SessionID: "0f9c-pi-2"})
	if err != nil {
		t.Fatal(err)
	}
	if valueAfter(chosen.Args, "--session-id") != "0f9c-pi-2" {
		t.Fatalf("chosen-id args = %v", chosen.Args)
	}
}

func TestSessionIDForwardedThroughAdapter(t *testing.T) {
	a := NewProcessAdapter(scriptDriver(`printf '%s\n' '{"type":"session","version":3,"id":"pi-42"}'`))
	if err := a.Start(context.Background(), SessionSpec{}); err != nil {
		t.Fatal(err)
	}
	evs := collect(t, a)
	if len(evs) != 1 || evs[0].HarnessSession != "pi-42" || evs[0].Kind != "" || evs[0].Text != "" {
		t.Fatalf("events = %+v, want one session-only event", evs)
	}
}

// TestClaudeRunWritesAndRemovesSystemPromptFile runs the real claude invocation
// against a fake claude on PATH: the file must exist while the child runs and be
// gone once the stream closes, and the init frame's id must reach the consumer.
func TestClaudeRunWritesAndRemovesSystemPromptFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake claude is a shell script")
	}
	bin := t.TempDir()
	out := t.TempDir()
	script := "#!/bin/sh\n" +
		"prev=''\n" +
		"for a in \"$@\"; do\n" +
		"  if [ \"$prev\" = '--append-system-prompt-file' ]; then\n" +
		"    cp \"$a\" '" + out + "/seen' && printf '%s' \"$a\" > '" + out + "/path'\n" +
		"  fi\n" +
		"  prev=\"$a\"\n" +
		"done\n" +
		"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"" + claudeSessionUUID + "\"}'\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	a := NewProcessAdapter(NewGenericDriver(contracts.HarnessClaude, "claude", claudeInvocation, JSONLineTranslator{}))
	spec := SessionSpec{Prompt: "hi", SystemPrompt: "ROLE TEXT", SessionID: claudeSessionUUID}
	if err := a.Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	evs := collect(t, a)
	if err := a.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}

	var sessions []string
	for _, ev := range evs {
		if ev.HarnessSession != "" {
			sessions = append(sessions, ev.HarnessSession)
		}
	}
	if !slices.Equal(sessions, []string{claudeSessionUUID}) {
		t.Fatalf("session ids = %v", sessions)
	}
	seen, err := os.ReadFile(filepath.Join(out, "seen"))
	if err != nil || string(seen) != "ROLE TEXT" {
		t.Fatalf("child saw system prompt %q, %v", seen, err)
	}
	path, err := os.ReadFile(filepath.Join(out, "path"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(strings.TrimSpace(string(path))); !os.IsNotExist(err) {
		t.Fatalf("system prompt file outlived the run: %v", err)
	}
}

func TestFailedStartReleasesInvocationFiles(t *testing.T) {
	const missing = "/nonexistent/agenttunnel-no-such-harness"
	released := false
	d := NewGenericDriver(contracts.HarnessOpenCode, missing, func(SessionSpec) (CommandSpec, error) {
		return CommandSpec{Binary: missing, PromptVia: "arg", Cleanup: func() { released = true }}, nil
	}, JSONLineTranslator{})
	if err := NewProcessAdapter(d).Start(context.Background(), SessionSpec{}); err == nil {
		t.Fatal("start of a missing binary succeeded")
	}
	if !released {
		t.Fatal("invocation files were not released after a failed start")
	}
}
