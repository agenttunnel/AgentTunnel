package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The pipeline and knob leaves drive the same RPCs the desktop does; these
// tests assert the exact params each leaf puts on the wire, and what a person
// reads back.

func knobServer() *scriptedServer {
	s := newScriptedServer()
	s.results["thread.list"] = []threadListRow{{
		ID: "th_abc123", Title: "the build", ProjectID: "prj_1", UpdatedAt: time.Now(),
	}}
	return s
}

func TestAdvanceSendsTheNoteAndModeAndPrintsTheOutcome(t *testing.T) {
	s := knobServer()
	s.results["pipeline.advance"] = map[string]any{"threadId": "th_next789", "created": true, "steered": false}
	c := dialScripted(t, s)
	env, out := newUsageTestEnv()

	if err := renderAdvance(context.Background(), env, c, "th_abc", "ship it", "plan"); err != nil {
		t.Fatalf("renderAdvance: %v", err)
	}
	var params struct {
		ThreadID string `json:"threadId"`
		Note     string `json:"note"`
		Mode     string `json:"mode"`
	}
	if err := json.Unmarshal(s.waitCall(t, "pipeline.advance").params, &params); err != nil {
		t.Fatal(err)
	}
	if params.ThreadID != "th_abc123" || params.Note != "ship it" || params.Mode != "plan" {
		t.Fatalf("pipeline.advance params = %+v", params)
	}
	for _, want := range []string{"advanced", "th_next789", "a new stage"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output %q missing %q", out.String(), want)
		}
	}
}

func TestReturnCommandSendsTheText(t *testing.T) {
	s := knobServer()
	s.results["pipeline.return"] = map[string]any{"threadId": "th_prev000", "created": false, "steered": true}
	c := dialScripted(t, s)
	env, out := newUsageTestEnv()

	if err := renderReturn(context.Background(), env, c, "th_abc", "fix the flaky test"); err != nil {
		t.Fatalf("renderReturn: %v", err)
	}
	var params struct {
		ThreadID string `json:"threadId"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal(s.waitCall(t, "pipeline.return").params, &params); err != nil {
		t.Fatal(err)
	}
	if params.ThreadID != "th_abc123" || params.Text != "fix the flaky test" {
		t.Fatalf("pipeline.return params = %+v", params)
	}
	for _, want := range []string{"sent it back to th_prev000", "steered"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output %q missing %q", out.String(), want)
		}
	}
}

// The note and the return text are free text: no quoting needed, the words
// past the thread reference join into one string.
func TestAdvanceRunTakesAnUnquotedNote(t *testing.T) {
	s := knobServer()
	s.results["project.list"] = []map[string]any{} // the Connect ping
	s.results["pipeline.advance"] = map[string]any{"threadId": "th_next789", "created": true}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	env, _ := newUsageTestEnv()
	env.DaemonURL = "ws" + strings.TrimPrefix(srv.URL, "http")

	if err := runAdvance(context.Background(), env, []string{"th_abc", "ship", "it", "now", "--mode", "plan"}); err != nil {
		t.Fatalf("runAdvance: %v", err)
	}
	var params struct {
		ThreadID string `json:"threadId"`
		Note     string `json:"note"`
		Mode     string `json:"mode"`
	}
	if err := json.Unmarshal(s.waitCall(t, "pipeline.advance").params, &params); err != nil {
		t.Fatal(err)
	}
	if params.ThreadID != "th_abc123" || params.Note != "ship it now" || params.Mode != "plan" {
		t.Fatalf("pipeline.advance params = %+v, want the three-word note joined", params)
	}
}

// A multi-word return text also needs no quotes.
func TestReturnRunTakesUnquotedText(t *testing.T) {
	s := knobServer()
	s.results["project.list"] = []map[string]any{} // the Connect ping
	s.results["pipeline.return"] = map[string]any{"threadId": "th_prev000", "created": false}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	env, _ := newUsageTestEnv()
	env.DaemonURL = "ws" + strings.TrimPrefix(srv.URL, "http")

	if err := runReturn(context.Background(), env, []string{"th_abc", "fix", "the", "flaky", "test"}); err != nil {
		t.Fatalf("runReturn: %v", err)
	}
	var params struct {
		ThreadID string `json:"threadId"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal(s.waitCall(t, "pipeline.return").params, &params); err != nil {
		t.Fatal(err)
	}
	if params.Text != "fix the flaky test" {
		t.Fatalf("pipeline.return text = %q, want the four words joined", params.Text)
	}
}

func TestThreadKnobCLIParamsAndOutput(t *testing.T) {
	s := knobServer()
	s.results["thread.get"] = map[string]any{
		"autoApprovedModels": map[string]any{"codex": []string{"gpt-5"}},
	}
	s.results["thread.setRalph"] = map[string]any{"ok": true}
	s.results["thread.setLeads"] = map[string]any{"ok": true}
	s.results["thread.setStatusPeriod"] = map[string]any{"ok": true}
	s.results["thread.setAutoApprovedModels"] = map[string]any{"ok": true}
	c := dialScripted(t, s)

	env, out := newUsageTestEnv()
	if err := renderRalph(context.Background(), env, c, "th_abc", true); err != nil {
		t.Fatalf("renderRalph: %v", err)
	}
	var flag struct {
		ThreadID string `json:"threadId"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.setRalph").params, &flag); err != nil {
		t.Fatal(err)
	}
	if flag.ThreadID != "th_abc123" || !flag.Enabled {
		t.Fatalf("thread.setRalph params = %+v", flag)
	}
	if !strings.Contains(out.String(), "ralph loop on for th_abc123") {
		t.Fatalf("ralph output = %q", out.String())
	}

	env, out = newUsageTestEnv()
	if err := renderLeads(context.Background(), env, c, "th_abc", 3); err != nil {
		t.Fatalf("renderLeads: %v", err)
	}
	var leads struct {
		ThreadID string `json:"threadId"`
		Count    int    `json:"count"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.setLeads").params, &leads); err != nil {
		t.Fatal(err)
	}
	if leads.ThreadID != "th_abc123" || leads.Count != 3 {
		t.Fatalf("thread.setLeads params = %+v", leads)
	}

	env, out = newUsageTestEnv()
	if err := renderStatusPeriod(context.Background(), env, c, "th_abc", 0); err != nil {
		t.Fatalf("renderStatusPeriod: %v", err)
	}
	var period struct {
		ThreadID string `json:"threadId"`
		Seconds  int    `json:"seconds"`
	}
	call := s.waitCall(t, "thread.setStatusPeriod")
	if err := json.Unmarshal(call.params, &period); err != nil {
		t.Fatal(err)
	}
	if period.ThreadID != "th_abc123" || period.Seconds != 0 {
		t.Fatalf("thread.setStatusPeriod params = %+v", period)
	}
	if !strings.Contains(out.String(), "status reports off") {
		t.Fatalf("statusperiod output = %q", out.String())
	}

	// A --set reads the thread's current allowlist and replaces the whole
	// map, keeping the harnesses it does not name.
	env, out = newUsageTestEnv()
	sets := []autoModelsSet{{harness: "claude", models: []string{"opus", "sonnet"}}}
	if err := renderAutoModels(context.Background(), env, c, "th_abc", sets, false); err != nil {
		t.Fatalf("renderAutoModels: %v", err)
	}
	var models struct {
		ThreadID string              `json:"threadId"`
		Models   map[string][]string `json:"models"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.setAutoApprovedModels").params, &models); err != nil {
		t.Fatal(err)
	}
	if len(models.Models) != 2 || strings.Join(models.Models["claude"], ",") != "opus,sonnet" || strings.Join(models.Models["codex"], ",") != "gpt-5" {
		t.Fatalf("thread.setAutoApprovedModels merged map = %+v", models.Models)
	}
	if !strings.Contains(out.String(), "claude: opus, sonnet") || !strings.Contains(out.String(), "codex: gpt-5") {
		t.Fatalf("automodels output = %q", out.String())
	}

	// --clear sends an explicitly empty map, not a null.
	env, _ = newUsageTestEnv()
	autoCalls := tuiCallCount(s, "thread.setAutoApprovedModels")
	if err := renderAutoModels(context.Background(), env, c, "th_abc", nil, true); err != nil {
		t.Fatalf("renderAutoModels(clear): %v", err)
	}
	waitMoreCalls(t, s, "thread.setAutoApprovedModels", autoCalls)
	var cleared struct {
		Models map[string][]string `json:"models"`
	}
	if err := json.Unmarshal(s.waitCall(t, "thread.setAutoApprovedModels").params, &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Models == nil || len(cleared.Models) != 0 {
		t.Fatalf("--clear sent %v, want an explicitly empty map", cleared.Models)
	}
}

// A bare `automodels <thread>` reads and prints the thread's own allowlist —
// the same read the --set path merges into — instead of always claiming the
// thread inherits the environment's.
func TestAutomodelsBareReadsTheAllowlist(t *testing.T) {
	s := knobServer()
	s.results["thread.get"] = map[string]any{
		"autoApprovedModels": map[string]any{"codex": []string{"gpt-5"}, "claude": []string{"opus"}},
	}
	c := dialScripted(t, s)

	env, out := newUsageTestEnv()
	if err := renderAutoModels(context.Background(), env, c, "th_abc", nil, false); err != nil {
		t.Fatalf("renderAutoModels(bare): %v", err)
	}
	if !strings.Contains(out.String(), "claude") || !strings.Contains(out.String(), "codex: gpt-5") {
		t.Fatalf("bare output = %q, want the thread's own allowlist", out.String())
	}
	if tuiCallCount(s, "thread.setAutoApprovedModels") != 0 {
		t.Fatal("a bare read must not write the allowlist back")
	}

	// A thread with no allowlist of its own says so.
	s.results["thread.get"] = map[string]any{"exists": true}
	env, out = newUsageTestEnv()
	if err := renderAutoModels(context.Background(), env, c, "th_abc", nil, false); err != nil {
		t.Fatalf("renderAutoModels(empty): %v", err)
	}
	if !strings.Contains(out.String(), "inherits the environment's") {
		t.Fatalf("empty output = %q", out.String())
	}
}

func TestThreadKnobUsageErrors(t *testing.T) {
	env, _ := newUsageTestEnv()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"advance mode", []string{"th_1", "--mode", "review"}, "plan or implement"},
		{"advance args", []string{}, "usage"},
		{"ralph value", []string{"th_1", "maybe"}, "usage"},
		{"leads value", []string{"th_1", "two"}, "number from 1"},
		{"statusperiod value", []string{"th_1", "soon"}, "number of seconds"},
		{"automodels mix", []string{"th_1", "--set", "claude=opus", "--clear"}, "cannot combine"},
	}
	for _, tc := range cases {
		// These never reach a daemon, so the env has no daemon URL.
		var err error
		switch tc.name {
		case "advance mode":
			err = runAdvance(context.Background(), env, tc.args)
		case "advance args":
			err = runAdvance(context.Background(), env, tc.args)
		case "ralph value":
			err = runRalph(context.Background(), env, tc.args)
		case "leads value":
			err = runLeads(context.Background(), env, tc.args)
		case "statusperiod value":
			err = runStatusPeriod(context.Background(), env, tc.args)
		case "automodels mix":
			err = runAutoModels(context.Background(), env, tc.args)
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want it to mention %q", tc.name, err, tc.want)
		}
	}
}
