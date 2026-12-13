package cli

import (
	"context"
	"strings"
	"testing"
)

// The environment riders: the dependency probe and harness update report in
// the Settings tab, the team rollup in the Usage tab, and the deps / harness
// updates / usage leaves.

func depsScript() []map[string]any {
	return []map[string]any{
		{"name": "gh", "installed": true, "version": "2.50.1", "minVersion": "2.40.0", "status": "ok"},
		{"name": "glab", "installed": true, "version": "1.20.0", "minVersion": "1.36.0", "status": "outdated"},
	}
}

func updatesScript() map[string]any {
	return map[string]any{
		"checkedAt": "2026-12-12T10:00:00Z",
		"harnesses": []map[string]any{
			{"harness": "claude", "installed": "1.0.0", "latest": "1.1.0", "updateAvailable": true, "updatable": true},
			{"harness": "codex", "installed": "2.0.0", "latest": "2.0.0", "updateAvailable": false, "updatable": false, "reason": "installed outside pnpm"},
		},
	}
}

func teamsScript() []map[string]any {
	return []map[string]any{
		{
			"members":       []string{"claude/opus", "codex/gpt-5"},
			"tasks":         10,
			"resolved":      9,
			"medianSeconds": 120,
			"p90Seconds":    300,
			"medianTokens":  51000,
		},
	}
}

// The Settings tab reads the dependency probe and the harness update report
// alongside the settings, and U updates every outdated harness after a
// confirming press.
func TestTUISettingsDepsAndUpdates(t *testing.T) {
	view, ok := tuiViewByID(tuiViewSettings)
	if !ok {
		t.Fatal("the settings view is not registered")
	}
	tuiTestRegistry(t, view)
	m := tuiViewModel()
	c := &tuiFakeCaller{replies: map[string]string{
		"settings.get":    tuiViewReplies()["settings.get"],
		"harness.list":    tuiViewReplies()["harness.list"],
		"deps.check":      mustJSONString(t, depsScript()),
		"harness.updates": mustJSONString(t, updatesScript()),
		"harness.update":  `{"updated":["claude"],"report":{}}`,
	}}
	m.view = tuiViewSettings
	v := tuiViewOf(t, tuiViewSettings)
	v.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)

	st := tuiSettingsOf(m)
	var rendered strings.Builder
	for _, row := range st.render(90, 40) {
		if row != nil {
			rendered.WriteString(row.plain() + "\n")
		}
	}
	for _, want := range []string{
		"Dependencies", "gh", "2.50.1 (needs 2.40.0)", "glab", "outdated",
		"Updates", "⬆ claude", "⬆ claude  update available",
	} {
		if !strings.Contains(rendered.String(), want) {
			t.Fatalf("settings frame missing %q:\n%s", want, rendered.String())
		}
	}
	if got := st.outdatedHarnesses(); len(got) != 1 || got[0] != "claude" {
		t.Fatalf("outdated harnesses = %v", got)
	}

	// U twice: the first arms the confirm, the second runs the update for
	// every harness.
	st.key(m, tuiKey{Kind: keyRune, Rune: 'U'})
	st.key(m, tuiKey{Kind: keyRune, Rune: 'U'})
	tuiWaitIdle(t, &st.tuiBase)
	if !c.sent("harness.update", `"harnesses":[]`) {
		t.Fatalf("update-all did not send an empty harness list; calls: %+v", c.calls)
	}
}

// The Usage tab folds the team rollup in beside the harness and model ones.
func TestTUIUsageTeams(t *testing.T) {
	view, ok := tuiViewByID(tuiViewUsage)
	if !ok {
		t.Fatal("the usage view is not registered")
	}
	tuiTestRegistry(t, view)
	m := tuiViewModel()
	c := &tuiFakeCaller{replies: map[string]string{
		"usage.get":       tuiViewReplies()["usage.get"],
		"usage.limits":    tuiViewReplies()["usage.limits"],
		"stats.harnesses": tuiViewReplies()["stats.harnesses"],
		"stats.models":    tuiViewReplies()["stats.models"],
		"stats.teams":     mustJSONString(t, teamsScript()),
	}}
	m.view = tuiViewUsage
	v := tuiViewOf(t, tuiViewUsage)
	v.Load(context.Background(), c, m)
	tuiDrainJobs(t, m, c)

	st := tuiUsageOf(m)
	var rendered strings.Builder
	for _, row := range st.lines(100) {
		if row != nil {
			rendered.WriteString(row.plain() + "\n")
		}
	}
	for _, want := range []string{
		"Teams", "claude/opus + codex/gpt-5", "9/10 resolved", "median 120s", "p90 300s", "51.0k tok",
	} {
		if !strings.Contains(rendered.String(), want) {
			t.Fatalf("usage rows missing %q:\n%s", want, rendered.String())
		}
	}
}

// The deps and harness updates leaves.
func TestDepsCLI(t *testing.T) {
	s := knobServer()
	s.results["deps.check"] = depsScript()
	env, out := newUsageTestEnv()
	c := dialScripted(t, s)

	if err := renderDeps(context.Background(), env, c); err != nil {
		t.Fatalf("renderDeps: %v", err)
	}
	for _, want := range []string{"gh", "glab", "ok", "outdated", "2.40.0", "1.36.0"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("deps output missing %q:\n%s", want, out.String())
		}
	}
}

func TestHarnessUpdatesCLI(t *testing.T) {
	s := knobServer()
	s.results["harness.updates"] = updatesScript()
	env, out := newUsageTestEnv()
	c := dialScripted(t, s)

	if err := renderHarnessUpdates(context.Background(), env, c, false); err != nil {
		t.Fatalf("renderHarnessUpdates: %v", err)
	}
	for _, want := range []string{"HARNESS", "claude", "1.0.0", "1.1.0", "update available", "outside pnpm"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("harness updates output missing %q:\n%s", want, out.String())
		}
	}

	call := s.waitCall(t, "harness.updates")
	if !strings.Contains(string(call.params), `"refresh":false`) {
		t.Fatalf("harness.updates params = %s", call.params)
	}
}

// The usage leaf prints the team rollup when the daemon answers one, and
// stays quiet when it cannot.
func TestUsageTeamsSection(t *testing.T) {
	s := knobServer()
	s.results["usage.get"] = map[string]any{}
	s.results["thread.list"] = []threadListRow{}
	s.results["stats.teams"] = teamsScript()
	env, out := newUsageTestEnv()
	c := dialScripted(t, s)

	if err := renderUsage(context.Background(), env, c, usageOptions{}); err != nil {
		t.Fatalf("renderUsage: %v", err)
	}
	for _, want := range []string{"Teams:", "claude/opus + codex/gpt-5", "9/10", "120s"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("usage output missing %q:\n%s", want, out.String())
		}
	}

	// A daemon with no team rollup keeps the rest of the view.
	s2 := knobServer()
	s2.results["usage.get"] = map[string]any{}
	s2.results["thread.list"] = []threadListRow{}
	env, out = newUsageTestEnv()
	if err := renderUsage(context.Background(), env, dialScripted(t, s2), usageOptions{}); err != nil {
		t.Fatalf("renderUsage(quiet): %v", err)
	}
	if strings.Contains(out.String(), "Teams:") {
		t.Fatalf("a missing team rollup still printed a heading:\n%s", out.String())
	}
}
