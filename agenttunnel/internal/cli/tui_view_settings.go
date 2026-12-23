package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/deps"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// The Settings tab: the switches that change how the daemon runs threads, each
// role's and harness's enabled state, the lead runtime, and the model catalog.
// Every toggle is one settings.set patch; the view reloads after it lands.

const tuiViewSettings = "settings"

// tuiSettingsWire mirrors transport.SettingsView, the fields this view shows.
type tuiSettingsWire struct {
	Workdir           string            `json:"workdir"`
	AutoMode          bool              `json:"autoMode"`
	Roles             []tuiRoleWire     `json:"roles"`
	Lead              tuiLeadWire       `json:"lead"`
	StaleAfterMinutes int               `json:"staleAfterMinutes"`
	ExperimentalRoles bool              `json:"experimentalRoles"`
	Workflows         bool              `json:"workflows"`
	Autopilot         tuiAutopilotWire  `json:"autopilot"`
	AutopilotServe    tuiAutopilotServe `json:"autopilotServe"`
}

// tuiRoleWire mirrors transport.RoleConfigView.
type tuiRoleWire struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Harness      string `json:"harness"`
	Model        string `json:"model"`
	Variant      string `json:"variant"`
	Enabled      bool   `json:"enabled"`
	Required     bool   `json:"required"`
	Experimental bool   `json:"experimental"`
}

// tuiLeadWire mirrors transport.LeadRuntimeView.
type tuiLeadWire struct {
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Variant string `json:"variant"`
}

// tuiAutopilotWire mirrors contracts.AutopilotConfig, the fields the settings
// view shows and patches. The daemon replaces the whole config on
// settings.set, so every patch starts from the fetched one — which is why
// every field must survive this round-trip, not just the ones the TUI draws.
type tuiAutopilotWire struct {
	Mode          string             `json:"mode"`
	Serve         bool               `json:"serve"`
	Runtime       string             `json:"runtime,omitempty"`
	ServeModel    string             `json:"serveModel,omitempty"`
	Endpoint      string             `json:"endpoint"`
	DecisionModel string             `json:"decisionModel"`
	Rules         string             `json:"rules"`
	Models        []tuiAutopilotPick `json:"models"`
}

// tuiAutopilotPick mirrors contracts.AutopilotModel. Disabled keeps a model
// in the list with its note while switched off.
type tuiAutopilotPick struct {
	Harness  string `json:"harness"`
	Model    string `json:"model,omitempty"`
	Note     string `json:"note,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// tuiAutopilotServe mirrors autopilot.Status, what the daemon reports about
// the decision model it serves itself.
type tuiAutopilotServe struct {
	State   string `json:"state"`
	Runtime string `json:"runtime,omitempty"`
	Error   string `json:"error,omitempty"`
}

// tuiSettingItem is one selectable row: a toggle, or a harness.
type tuiSettingItem struct {
	kind string // auto | experimental | workflows | role | harness | autopilot-pick
	id   string
	on   bool
}

type tuiSettingsState struct {
	tuiBase
	cfg   tuiSettingsWire
	harn  harnessListResult
	addTo string // the harness the open model editor adds to
	// deps is the forge-CLI probe; updates each installed harness's version
	// state, the way the desktop's update chip reads it.
	deps    []deps.Tool
	updates providers.UpdateReport
}

func tuiSettingsOf(m *tuiModel) *tuiSettingsState {
	return tuiStateOf[tuiSettingsState](m, tuiViewSettings)
}

// fetchJob reads the settings, the harness list, the dependency probe and the
// harness update report in the background.
func (st *tuiSettingsState) fetchJob() tuiJob {
	base := &st.tuiBase
	return func(ctx context.Context, c cliCaller) func(*tuiModel) {
		var cfg tuiSettingsWire
		if err := c.Call(ctx, "settings.get", nil, &cfg); err != nil {
			return tuiViewErrJob(base, err)
		}
		var harn harnessListResult
		if err := c.Call(ctx, "harness.list", nil, &harn); err != nil {
			return tuiViewErrJob(base, err)
		}
		var tools []deps.Tool
		if err := c.Call(ctx, "deps.check", nil, &tools); err != nil {
			return tuiViewErrJob(base, err)
		}
		var updates providers.UpdateReport
		if err := c.Call(ctx, "harness.updates", map[string]bool{"refresh": false}, &updates); err != nil {
			return tuiViewErrJob(base, err)
		}
		return func(m *tuiModel) {
			st := tuiSettingsOf(m)
			st.cfg, st.harn = cfg, harn
			st.deps, st.updates = tools, updates
			st.cursor = tuiMoveCursor(st.cursor, 0, len(st.items()))
		}
	}
}

// harnesses is every harness the list knows, in daemon order, falling back to
// the union of the sets when the daemon sent no full list.
func (st *tuiSettingsState) harnesses() []string {
	if len(st.harn.All) > 0 {
		return st.harn.All
	}
	seen := map[string]bool{}
	var out []string
	for _, group := range [][]string{st.harn.Available, st.harn.Enabled} {
		for _, h := range group {
			if !seen[h] {
				seen[h] = true
				out = append(out, h)
			}
		}
	}
	for h := range st.harn.Models {
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	slices.Sort(out)
	return out
}

// items is the selectable rows in display order: the switches, the roles,
// the harnesses, then Autopilot's model picks.
func (st *tuiSettingsState) items() []tuiSettingItem {
	items := []tuiSettingItem{
		{kind: "auto", on: st.cfg.AutoMode},
		{kind: "experimental", on: st.cfg.ExperimentalRoles},
		{kind: "workflows", on: st.cfg.Workflows},
	}
	for _, r := range st.cfg.Roles {
		items = append(items, tuiSettingItem{kind: "role", id: r.ID, on: r.Enabled})
	}
	for _, h := range st.harnesses() {
		items = append(items, tuiSettingItem{kind: "harness", id: h, on: slices.Contains(st.harn.Enabled, h)})
	}
	for _, p := range st.cfg.Autopilot.Models {
		items = append(items, tuiSettingItem{kind: "autopilot-pick", id: p.Harness, on: true})
	}
	return items
}

// togglePatch is the settings.set patch that flips the switch it names, or nil
// for a row that is not a switch.
func (it tuiSettingItem) togglePatch() map[string]any {
	switch it.kind {
	case "auto":
		return map[string]any{"autoMode": !it.on}
	case "experimental":
		return map[string]any{"experimentalRoles": !it.on}
	case "workflows":
		return map[string]any{"workflows": !it.on}
	case "role":
		return map[string]any{"roleEnabled": map[string]any{"id": it.id, "enabled": !it.on}}
	case "harness":
		return map[string]any{"harness": map[string]any{"id": it.id, "enabled": !it.on}}
	}
	return nil
}

// toggle flips a switch in the background. The notice names the new state; the
// palette's auto-mode command passes no notice and stays silent.
func (st *tuiSettingsState) toggle(it tuiSettingItem, notice string) {
	patch := it.togglePatch()
	if patch == nil {
		return
	}
	st.run("saving", func(ctx context.Context, c cliCaller) (string, error) {
		return notice, c.Call(ctx, "settings.set", patch, nil)
	})
}

// setAutopilot saves the whole Autopilot config (the daemon replaces it
// wholesale), starting from the fetched one with apply on top.
func (st *tuiSettingsState) setAutopilot(notice string, apply func(*tuiAutopilotWire)) {
	cfg := st.cfg.Autopilot
	apply(&cfg)
	if cfg.Models == nil {
		cfg.Models = []tuiAutopilotPick{}
	}
	st.run("saving autopilot", func(ctx context.Context, c cliCaller) (string, error) {
		return notice, c.Call(ctx, "settings.set", map[string]any{"autopilot": cfg}, nil)
	})
}

// autopilotModeNext cycles off → shadow → on → off.
func autopilotModeNext(mode string) string {
	switch mode {
	case "off":
		return "shadow"
	case "shadow":
		return "on"
	default:
		return "off"
	}
}

func (st *tuiSettingsState) selected() (tuiSettingItem, bool) {
	items := st.items()
	if st.cursor < 0 || st.cursor >= len(items) {
		return tuiSettingItem{}, false
	}
	return items[st.cursor], true
}

// key handles the Settings keys. Every key it does not use returns false, so
// Esc, Tab, ctrl+k and q reach the global layer.
func (st *tuiSettingsState) key(m *tuiModel, k tuiKey) bool {
	st.touch(k)
	if st.ed.on {
		if st.ed.key(k) {
			model := st.ed.value()
			harness := st.addTo
			st.ed.text = nil
			if model != "" {
				st.run("adding "+model, func(ctx context.Context, c cliCaller) (string, error) {
					err := c.Call(ctx, "models.add", map[string]string{"harness": harness, "model": model}, nil)
					return "added " + model + " to " + harness, err
				})
			}
		}
		return true
	}
	if step := tuiNav(k, 8); step != 0 {
		st.cursor = tuiMoveCursor(st.cursor, step, len(st.items()))
		return true
	}
	switch {
	case k.Kind == keyEnter || (k.Kind == keyRune && k.Rune == ' '):
		if it, ok := st.selected(); ok {
			if it.kind == "autopilot-pick" {
				st.editPickNote(m)
				break
			}
			notice := fmt.Sprintf("%s %s", it.kind, map[bool]string{true: "off", false: "on"}[it.on])
			st.toggle(it, notice)
		}
	case k.Kind == keyRune && k.Rune == 'm':
		if it, ok := st.selected(); ok && it.kind == "harness" {
			st.addTo = it.id
			st.ed.open("model for "+it.id, "")
		}
	case k.Kind == keyRune && k.Rune == 'R':
		if it, ok := st.selected(); ok && it.kind == "harness" {
			harness := it.id
			st.run("refreshing models for "+harness, func(ctx context.Context, c cliCaller) (string, error) {
				err := c.Call(ctx, "models.refresh", map[string]string{"harness": harness}, nil)
				return "refreshed " + harness + " models", err
			})
		}
	case k.Kind == keyRune && k.Rune == 'u':
		if it, ok := st.selected(); ok && it.kind == "harness" {
			harness := it.id
			st.run("updating "+harness, func(ctx context.Context, c cliCaller) (string, error) {
				err := c.Call(ctx, "harness.update", map[string][]string{"harnesses": {harness}}, nil)
				return "updated " + harness, err
			})
		}
	case k.Kind == keyRune && k.Rune == 'U':
		if len(st.outdatedHarnesses()) == 0 {
			st.say("no harness has an update available")
			return true
		}
		if !st.confirm("update-all", "press U again to update every harness with one available", k) {
			return true
		}
		st.run("updating every harness", func(ctx context.Context, c cliCaller) (string, error) {
			err := c.Call(ctx, "harness.update", map[string][]string{"harnesses": {}}, nil)
			return "harness updates applied", err
		})
	case k.Kind == keyRune && k.Rune == 'A':
		next := autopilotModeNext(st.cfg.Autopilot.Mode)
		st.setAutopilot("autopilot mode "+next, func(cfg *tuiAutopilotWire) { cfg.Mode = next })
	case k.Kind == keyRune && k.Rune == 'S':
		serve := !st.cfg.Autopilot.Serve
		notice := "autopilot serve off"
		if serve {
			notice = "autopilot serve on (downloads the model on first start)"
		}
		st.setAutopilot(notice, func(cfg *tuiAutopilotWire) { cfg.Serve = serve })
	case k.Kind == keyRune && k.Rune == 'g':
		m.openEditor("the autopilot rules (one per line)", st.cfg.Autopilot.Rules, func(m *tuiModel, saved string) {
			st.setAutopilot("autopilot rules saved", func(cfg *tuiAutopilotWire) { cfg.Rules = saved })
		})
	case k.Kind == keyRune && k.Rune == '+':
		st.addPick(m)
	case k.Kind == keyRune && k.Rune == 'e':
		if it, ok := st.selected(); ok && it.kind == "autopilot-pick" {
			st.editPickNote(m)
		}
	case k.Kind == keyRune && k.Rune == 'x':
		if it, ok := st.selected(); ok && it.kind == "autopilot-pick" {
			if !st.confirm("remove-pick", "press x again to remove the "+it.id+" pick", k) {
				break
			}
			idx := st.pickIndex()
			if idx < 0 {
				break
			}
			st.setAutopilot("pick removed", func(cfg *tuiAutopilotWire) {
				cfg.Models = append(cfg.Models[:idx:idx], cfg.Models[idx+1:]...)
			})
		}
	case k.Kind == keyRune && k.Rune == 'r':
		tuiReloadJob(m, &st.tuiBase, st.fetchJob())
	default:
		return false
	}
	return true
}

// pickIndex is the index into Autopilot.Models of the pick under the cursor,
// or -1 when the cursor is not on a pick. Items and models are built in the
// same order, so it is the number of picks before the cursor row.
func (st *tuiSettingsState) pickIndex() int {
	items := st.items()
	if st.cursor < 0 || st.cursor >= len(items) || items[st.cursor].kind != "autopilot-pick" {
		return -1
	}
	n := 0
	for i := 0; i < st.cursor; i++ {
		if items[i].kind == "autopilot-pick" {
			n++
		}
	}
	return n
}

// editPickNote opens the note of the pick under the cursor in $EDITOR.
func (st *tuiSettingsState) editPickNote(m *tuiModel) {
	it, ok := st.selected()
	if !ok || it.kind != "autopilot-pick" {
		return
	}
	idx := st.pickIndex()
	if idx < 0 || idx >= len(st.cfg.Autopilot.Models) {
		return
	}
	pick := st.cfg.Autopilot.Models[idx]
	m.openEditor("what "+pick.Harness+" "+usageDash(pick.Model)+" is good for", pick.Note, func(m *tuiModel, saved string) {
		st.setAutopilot("autopilot pick saved", func(cfg *tuiAutopilotWire) {
			cfg.Models[idx].Note = saved
		})
	})
}

// addPick prompts for a harness and a model, then appends the pick.
func (st *tuiSettingsState) addPick(m *tuiModel) {
	harnesses := st.harnesses()
	if len(harnesses) == 0 {
		st.say("no harnesses to pick from")
		return
	}
	items := make([]tuiPickItem, 0, len(harnesses))
	for _, h := range harnesses {
		items = append(items, tuiPickItem{label: h, value: h})
	}
	m.openPicker("add an autopilot pick: harness", items, func(m *tuiModel, harness string) {
		m.openPrompt("model for "+harness+" (blank for its default)", "", func(m *tuiModel, model string) {
			model = strings.TrimSpace(model)
			st.setAutopilot("autopilot pick added", func(cfg *tuiAutopilotWire) {
				cfg.Models = append(cfg.Models, tuiAutopilotPick{Harness: harness, Model: model})
			})
		})
	})
}

// render lays out the sections; the cursor's row is highlighted.
func (st *tuiSettingsState) render(cols, rows int) []tuiRow {
	items := st.items()
	var lines []tuiRow
	sel := -1
	idx := 0
	add := func(r tuiRow) { lines = append(lines, r) }
	blank := func() { add(nil) }

	add(tuiHeading("Runtime"))
	add(tuiKV("  lead        ", tuiLeadLabel(st.cfg.Lead)))
	add(tuiKV("  workdir     ", usageDash(st.cfg.Workdir)))
	add(tuiKV("  stale after ", fmt.Sprintf("%d min", st.cfg.StaleAfterMinutes)))
	blank()
	add(tuiHeading("Modes"))
	for range 3 {
		if idx == st.cursor {
			sel = len(lines)
		}
		add(tuiSwitchRow(items[idx]))
		idx++
	}
	blank()
	add(tuiHeading("Roles"))
	for _, r := range st.cfg.Roles {
		if idx == st.cursor {
			sel = len(lines)
		}
		add(tuiRoleRow(r, items[idx].on))
		idx++
	}
	blank()
	add(tuiHeading("Harnesses"))
	for _, h := range st.harnesses() {
		if idx == st.cursor {
			sel = len(lines)
		}
		add(st.harnessRow(h, items[idx].on))
		idx++
	}
	if outdated := st.outdatedHarnesses(); len(outdated) > 0 {
		blank()
		add(tuiHeading("Updates"))
		for _, h := range outdated {
			add(tuiText("  ⬆ "+h, tuiInk{fg: tuiColWarn}).
				join(tuiText("  update available (U updates every harness)", tuiInk{fg: tuiColFaint})))
		}
	}
	blank()
	add(tuiHeading("Dependencies"))
	for _, tool := range st.deps {
		add(tuiDepRow(tool))
	}
	blank()
	add(tuiHeading("Autopilot"))
	ap := st.cfg.Autopilot
	add(tuiKV("  mode        ", usageDash(ap.Mode)+"  (A cycles off/shadow/on)"))
	serve := "off"
	if ap.Serve {
		serve = "on"
	}
	serveRow := tuiText("  serve       ", tuiInk{fg: tuiColDim}).
		join(tuiText(serve, tuiInk{fg: tuiColText}), tuiText("  (S toggles)", tuiInk{fg: tuiColFaint}))
	if ap.Serve {
		state := usageDash(st.cfg.AutopilotServe.State)
		serveRow = serveRow.join(tuiText("  daemon: "+state, tuiInk{fg: tuiColDim}))
		runtime := st.cfg.AutopilotServe.Runtime
		if runtime == "" {
			runtime = ap.Runtime
		}
		if runtime != "" {
			serveRow = serveRow.join(tuiText("  "+runtime, tuiInk{fg: tuiColDim}))
		}
		if st.cfg.AutopilotServe.Error != "" {
			serveRow = serveRow.join(tuiText("  — "+st.cfg.AutopilotServe.Error, tuiInk{fg: tuiColErr}))
		}
	}
	add(serveRow)
	add(tuiKV("  server      ", usageDash(ap.Endpoint)))
	add(tuiKV("  serve model ", usageDash(ap.ServeModel)))
	add(tuiKV("  model       ", usageDash(ap.DecisionModel)))
	rules := len(strings.Split(strings.TrimSpace(ap.Rules), "\n"))
	if strings.TrimSpace(ap.Rules) == "" {
		rules = 0
	}
	add(tuiKV("  rules       ", fmt.Sprintf("%d lines (g edits)", rules)))
	add(tuiFaint("  models it may pick (+ adds, e edits the note, x removes):"))
	for _, p := range ap.Models {
		if idx == st.cursor {
			sel = len(lines)
		}
		add(tuiAutopilotPickRow(p))
		idx++
	}
	status := st.status()
	if st.ed.on {
		status = st.ed.row()
	}
	return tuiViewFrame(cols, rows, "Settings", lines, sel, status)
}

// tuiDepRow is one required CLI: its name, the probe's verdict, and the
// version it found against the minimum the daemon relies on.
func tuiDepRow(tool deps.Tool) tuiRow {
	verdict := tuiText("missing", tuiInk{fg: tuiColErr})
	version := "install " + tool.Name
	switch tool.Status {
	case "ok":
		verdict = tuiText("ok", tuiInk{fg: tuiColOK})
		version = fmt.Sprintf("%s (needs %s)", usageDash(tool.Version), tool.MinVersion)
	case "outdated":
		verdict = tuiText("outdated", tuiInk{fg: tuiColWarn})
		version = fmt.Sprintf("%s (needs %s)", usageDash(tool.Version), tool.MinVersion)
	}
	return tuiText("  "+tool.Name, tuiInk{fg: tuiColText}).
		join(tuiText("  ", tuiInk{}), verdict, tuiText("  "+version, tuiInk{fg: tuiColDim}))
}

// outdatedHarnesses lists installed harnesses with an update available.
func (st *tuiSettingsState) outdatedHarnesses() []string {
	var out []string
	for _, u := range st.updates.Harnesses {
		if u.UpdateAvailable {
			out = append(out, string(u.Harness))
		}
	}
	return out
}

func tuiLeadLabel(l tuiLeadWire) string {
	if l.Harness == "" && l.Model == "" {
		return "inherits the orchestrator role"
	}
	label := usageDash(l.Harness) + " · " + usageDash(l.Model)
	if l.Variant != "" {
		label += " · " + l.Variant
	}
	return label
}

func tuiSwitchRow(it tuiSettingItem) tuiRow {
	label := "Auto mode"
	switch it.kind {
	case "experimental":
		label = "Experimental roles"
	case "workflows":
		label = "Workflows"
	}
	return tuiText("  "+label, tuiInk{fg: tuiColText}).join(tuiText("  ", tuiInk{}), settingOnOff(it.on))
}

func tuiRoleRow(r tuiRoleWire, on bool) tuiRow {
	runtime := usageDash(r.Harness) + "/" + usageDash(r.Model)
	if r.Variant != "" {
		runtime += " · " + r.Variant
	}
	name := r.Name
	if name == "" {
		name = r.ID
	}
	row := tuiText("  "+name, tuiInk{fg: tuiColText}).join(tuiText("  "+runtime, tuiInk{fg: tuiColDim}), tuiText("  ", tuiInk{}), settingOnOff(on))
	if r.Required {
		row = row.join(tuiText("  required", tuiInk{fg: tuiColFaint}))
	}
	return row
}

func (st *tuiSettingsState) harnessRow(h string, on bool) tuiRow {
	installed := tuiText("missing", tuiInk{fg: tuiColFaint})
	if slices.Contains(st.harn.Available, h) {
		installed = tuiText("installed", tuiInk{fg: tuiColOK})
	}
	models := fmt.Sprintf("%d models", len(st.harn.Models[h]))
	return tuiText("  "+h, tuiHarnessInk(h)).join(tuiText("  ", tuiInk{}), installed,
		tuiText("  "+models, tuiInk{fg: tuiColDim}), tuiText("  ", tuiInk{}), settingOnOff(on))
}

// tuiAutopilotPickRow is one model Autopilot may pick, with the user's note
// on what it is good for, and an off marker when it is switched off.
func tuiAutopilotPickRow(p tuiAutopilotPick) tuiRow {
	runtime := p.Harness
	if p.Model != "" {
		runtime += "/" + p.Model
	}
	row := tuiText("    "+runtime, tuiHarnessInk(p.Harness))
	if p.Disabled {
		row = row.join(tuiText("  off", tuiInk{fg: tuiColFaint}))
	}
	if strings.TrimSpace(p.Note) != "" {
		row = row.join(tuiText("  "+firstLine(p.Note), tuiInk{fg: tuiColFaint}))
	}
	return row
}

func settingOnOff(on bool) tuiRow {
	if on {
		return tuiText("on", tuiInk{fg: tuiColOK, bold: true})
	}
	return tuiText("off", tuiInk{fg: tuiColFaint})
}

func init() {
	registerTuiView(tuiView{
		ID:    tuiViewSettings,
		Title: "Settings",
		Order: 60,
		Load: func(ctx context.Context, c cliCaller, m *tuiModel) {
			st := tuiSettingsOf(m)
			st.bind(ctx, c)
			tuiLoadJob(m, &st.tuiBase, 10*time.Second, st.fetchJob())
		},
		Render: func(m *tuiModel, cols, rows int) []tuiRow {
			return tuiSettingsOf(m).render(cols, rows)
		},
		Key: func(m *tuiModel, k tuiKey) bool {
			return tuiSettingsOf(m).key(m, k)
		},
		Hints: []tuiHint{
			{"ctrl+t", "go to"}, {"enter", "toggle"}, {"m", "add model"}, {"R", "refresh models"},
			{"u", "update harness"}, {"U", "update all"}, {"A", "autopilot mode"}, {"S", "autopilot serve"},
			{"g", "autopilot rules"}, {"+", "add pick"}, {"e", "edit pick note"}, {"x", "remove pick"},
			{"r", "reload"}, {"←/→", "tabs"}, {"esc", "threads"},
		},
		Actions: []tuiAction{
			{Title: "Settings: toggle auto mode", Run: func(m *tuiModel) {
				st := tuiSettingsOf(m)
				st.toggle(tuiSettingItem{kind: "auto", on: st.cfg.AutoMode}, "")
			}},
		},
	})
}
