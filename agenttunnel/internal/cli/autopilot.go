package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// The autopilot command is the headless face of the desktop's Autopilot
// settings section: it shows the decision-model setup, changes the mode,
// serving, endpoint, model and rules, and edits the list of models Autopilot
// may pick. Every write is one settings.set carrying the whole config,
// read first so untouched fields survive.

func init() {
	Register(Command{
		Name:    "autopilot",
		Summary: "Show and change the experimental Autopilot decision-model setup",
		Usage:   "agenttunnel autopilot",
		Subcommands: []Command{
			{Name: "status", Summary: "Show the Autopilot setup and whether the decision model is serving", Usage: "agenttunnel autopilot status", Run: runAutopilotStatus},
			{Name: "set", Summary: "Change the mode, serving, runtime, model, endpoint, or rules", Usage: autopilotSetUsage, Run: runAutopilotSet},
			{Name: "models", Summary: "List the models Autopilot may pick", Usage: "agenttunnel autopilot models", Run: runAutopilotModels},
			{Name: "model", Summary: "Add or remove one model Autopilot may pick", Usage: "agenttunnel autopilot model <add|rm> <harness> [model] [--note <text>]", Run: runAutopilotModel},
		},
	})
}

const autopilotSetUsage = "agenttunnel autopilot set [--mode off|shadow|on] [--serve|--no-serve] [--runtime local|docker|podman] [--endpoint <url>] [--decision-model <name>] [--serve-model <spec>] [--rules <text>|--rules-file <path>]"

// autopilotView is what `autopilot status` prints: the saved config plus the
// daemon's serving state.
type autopilotView struct {
	Mode          string                     `json:"mode"`
	Serve         bool                       `json:"serve"`
	Runtime       string                     `json:"runtime,omitempty"`
	ServeModel    string                     `json:"serveModel,omitempty"`
	Endpoint      string                     `json:"endpoint"`
	DecisionModel string                     `json:"decisionModel"`
	Rules         string                     `json:"rules"`
	Models        []contracts.AutopilotModel `json:"models"`
	ServeState    string                     `json:"serveState,omitempty"`
	ServeError    string                     `json:"serveError,omitempty"`
}

// fetchAutopilot reads the current Autopilot config over settings.get.
func fetchAutopilot(ctx context.Context, c cliCaller) (tuiAutopilotWire, tuiAutopilotServe, error) {
	var cfg tuiSettingsWire
	if err := c.Call(ctx, "settings.get", nil, &cfg); err != nil {
		return tuiAutopilotWire{}, tuiAutopilotServe{}, err
	}
	return cfg.Autopilot, cfg.AutopilotServe, nil
}

// saveAutopilot writes the whole config back through settings.set.
func saveAutopilot(ctx context.Context, c cliCaller, cfg tuiAutopilotWire) error {
	if cfg.Models == nil {
		cfg.Models = []tuiAutopilotPick{}
	}
	return c.Call(ctx, "settings.set", map[string]any{"autopilot": cfg}, nil)
}

// runAutopilotStatus prints the setup.
func runAutopilotStatus(ctx context.Context, env *Env, args []string) error {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			return usageError("unknown flag %q (usage: agenttunnel autopilot status)", arg)
		}
	}
	if len(args) > 0 {
		return usageError("usage: agenttunnel autopilot status")
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	cfg, serve, err := fetchAutopilot(ctx, c)
	if err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(autopilotStatusView(cfg, serve))
	}
	printAutopilotStatus(env.Out, cfg, serve)
	return nil
}

func autopilotStatusView(cfg tuiAutopilotWire, serve tuiAutopilotServe) autopilotView {
	view := autopilotView{
		Mode: cfg.Mode, Serve: cfg.Serve, Runtime: cfg.Runtime, ServeModel: cfg.ServeModel, Endpoint: cfg.Endpoint,
		DecisionModel: cfg.DecisionModel, Rules: cfg.Rules,
		Models: make([]contracts.AutopilotModel, 0, len(cfg.Models)),
	}
	for _, p := range cfg.Models {
		view.Models = append(view.Models, contracts.AutopilotModel{
			Harness: contracts.Harness(p.Harness), Model: p.Model, Note: p.Note, Disabled: p.Disabled,
		})
	}
	if cfg.Serve {
		view.ServeState = serve.State
		view.ServeError = serve.Error
	}
	return view
}

func printAutopilotStatus(w io.Writer, cfg tuiAutopilotWire, serve tuiAutopilotServe) {
	fmt.Fprintf(w, "mode             %s\n", usageDash(cfg.Mode))
	serveWord := "off"
	if cfg.Serve {
		runtime := serve.Runtime
		if runtime == "" {
			runtime = usageDash(cfg.Runtime)
		}
		if runtime != "" {
			runtime = ", " + runtime
		}
		serveWord = "on (" + usageDash(serve.State) + runtime + ")"
		if serve.Error != "" {
			serveWord += " — " + serve.Error
		}
	}
	fmt.Fprintf(w, "serve            %s\n", serveWord)
	fmt.Fprintf(w, "server           %s\n", usageDash(cfg.Endpoint))
	fmt.Fprintf(w, "serve model      %s\n", usageDash(cfg.ServeModel))
	fmt.Fprintf(w, "decision model   %s\n", usageDash(cfg.DecisionModel))
	fmt.Fprintf(w, "rules            %d lines\n", autopilotRuleLines(cfg.Rules))
	fmt.Fprintf(w, "models it may pick (%d):\n", len(cfg.Models))
	for _, p := range cfg.Models {
		line := "  " + p.Harness
		if p.Model != "" {
			line += "/" + p.Model
		}
		if p.Disabled {
			line += "  (off)"
		}
		if strings.TrimSpace(p.Note) != "" {
			line += "  " + firstLine(p.Note)
		}
		fmt.Fprintln(w, line)
	}
}

func autopilotRuleLines(rules string) int {
	if strings.TrimSpace(rules) == "" {
		return 0
	}
	return len(strings.Split(strings.TrimSpace(rules), "\n"))
}

// autopilotSetOptions is the parsed `autopilot set` invocation. The *Set
// flags say which fields the caller named, so only those change.
type autopilotSetOptions struct {
	mode          string
	modeSet       bool
	serve         bool
	serveSet      bool
	runtime       string
	runtimeSet    bool
	endpoint      string
	endpointSet   bool
	decisionModel string
	decisionSet   bool
	serveModel    string
	serveModelSet bool
	rules         string
	rulesSet      bool
}

func parseAutopilotSetArgs(args []string) (autopilotSetOptions, error) {
	var opts autopilotSetOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, _, _ := strings.Cut(arg, "=")
		switch {
		case arg == "--serve":
			if opts.serveSet {
				return opts, usageError("--serve/--no-serve is given twice (usage: %s)", autopilotSetUsage)
			}
			opts.serve, opts.serveSet = true, true
		case arg == "--no-serve":
			if opts.serveSet {
				return opts, usageError("--serve/--no-serve is given twice (usage: %s)", autopilotSetUsage)
			}
			opts.serve, opts.serveSet = false, true
		case flag == "--mode":
			value, next, err := usageFlagValue(args, i, "--mode")
			if err != nil {
				return opts, err
			}
			if opts.modeSet {
				return opts, usageError("--mode is given twice (usage: %s)", autopilotSetUsage)
			}
			opts.mode, opts.modeSet, i = strings.TrimSpace(value), true, next
			switch contracts.AutopilotMode(opts.mode) {
			case contracts.AutopilotOff, contracts.AutopilotShadow, contracts.AutopilotOn:
			default:
				return opts, usageError("unknown autopilot mode %q; want off, shadow or on", opts.mode)
			}
		case flag == "--runtime":
			value, next, err := usageFlagValue(args, i, "--runtime")
			if err != nil {
				return opts, err
			}
			if opts.runtimeSet {
				return opts, usageError("--runtime is given twice (usage: %s)", autopilotSetUsage)
			}
			opts.runtime, opts.runtimeSet, i = strings.TrimSpace(value), true, next
			switch opts.runtime {
			case contracts.AutopilotRuntimeLocal, contracts.AutopilotRuntimeDocker, contracts.AutopilotRuntimePodman:
			default:
				return opts, usageError("unknown autopilot runtime %q; want local, docker or podman", opts.runtime)
			}
		case flag == "--endpoint":
			value, next, err := usageFlagValue(args, i, "--endpoint")
			if err != nil {
				return opts, err
			}
			if opts.endpointSet {
				return opts, usageError("--endpoint is given twice (usage: %s)", autopilotSetUsage)
			}
			opts.endpoint, opts.endpointSet, i = strings.TrimSpace(value), true, next
		case flag == "--decision-model":
			value, next, err := usageFlagValue(args, i, "--decision-model")
			if err != nil {
				return opts, err
			}
			if opts.decisionSet {
				return opts, usageError("--decision-model is given twice (usage: %s)", autopilotSetUsage)
			}
			opts.decisionModel, opts.decisionSet, i = strings.TrimSpace(value), true, next
		case flag == "--serve-model":
			value, next, err := usageFlagValue(args, i, "--serve-model")
			if err != nil {
				return opts, err
			}
			if opts.serveModelSet {
				return opts, usageError("--serve-model is given twice (usage: %s)", autopilotSetUsage)
			}
			opts.serveModel, opts.serveModelSet, i = strings.TrimSpace(value), true, next
			if opts.serveModel == "" {
				return opts, usageError("--serve-model needs a model spec, such as %s", contracts.DefaultAutopilotServeModel)
			}
		case flag == "--rules":
			value, next, err := usageFlagValue(args, i, "--rules")
			if err != nil {
				return opts, err
			}
			if opts.rulesSet {
				return opts, usageError("--rules/--rules-file is given twice (usage: %s)", autopilotSetUsage)
			}
			opts.rules, opts.rulesSet, i = value, true, next
		case flag == "--rules-file":
			value, next, err := usageFlagValue(args, i, "--rules-file")
			if err != nil {
				return opts, err
			}
			if opts.rulesSet {
				return opts, usageError("--rules/--rules-file is given twice (usage: %s)", autopilotSetUsage)
			}
			data, err := os.ReadFile(value)
			if err != nil {
				return opts, err
			}
			opts.rules, opts.rulesSet, i = string(data), true, next
		default:
			return opts, usageError("unknown flag %q (usage: %s)", arg, autopilotSetUsage)
		}
	}
	if !opts.modeSet && !opts.serveSet && !opts.runtimeSet && !opts.endpointSet && !opts.decisionSet && !opts.serveModelSet && !opts.rulesSet {
		return opts, usageError("nothing to change (usage: %s)", autopilotSetUsage)
	}
	return opts, nil
}

// runAutopilotSet applies the named fields to the current config and saves
// the whole thing back.
func runAutopilotSet(ctx context.Context, env *Env, args []string) error {
	opts, err := parseAutopilotSetArgs(args)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	cfg, _, err := fetchAutopilot(ctx, c)
	if err != nil {
		return err
	}
	if opts.modeSet {
		cfg.Mode = opts.mode
	}
	if opts.serveSet {
		cfg.Serve = opts.serve
	}
	if opts.runtimeSet {
		cfg.Runtime = opts.runtime
	}
	if opts.endpointSet {
		cfg.Endpoint = opts.endpoint
	}
	if opts.decisionSet {
		cfg.DecisionModel = opts.decisionModel
	}
	if opts.serveModelSet {
		cfg.ServeModel = opts.serveModel
		if !opts.decisionSet {
			if m, ok := contracts.AutopilotDecisionModelFor(opts.serveModel); ok {
				cfg.DecisionModel = m.Model
			}
		}
	}
	if opts.rulesSet {
		cfg.Rules = opts.rules
	}
	if err := saveAutopilot(ctx, c, cfg); err != nil {
		return err
	}
	saved, serve, err := fetchAutopilot(ctx, c)
	if err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(autopilotStatusView(saved, serve))
	}
	printAutopilotStatus(env.Out, saved, serve)
	return nil
}

// runAutopilotModels lists the models Autopilot may pick.
func runAutopilotModels(ctx context.Context, env *Env, args []string) error {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			return usageError("unknown flag %q (usage: agenttunnel autopilot models)", arg)
		}
	}
	if len(args) > 0 {
		return usageError("usage: agenttunnel autopilot models")
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	cfg, _, err := fetchAutopilot(ctx, c)
	if err != nil {
		return err
	}
	if env.JSON {
		models := make([]contracts.AutopilotModel, 0, len(cfg.Models))
		for _, p := range cfg.Models {
			models = append(models, contracts.AutopilotModel{
				Harness: contracts.Harness(p.Harness), Model: p.Model, Note: p.Note,
			})
		}
		return env.PrintJSON(models)
	}
	if len(cfg.Models) == 0 {
		fmt.Fprintln(env.Out, "no models listed; add one with `agenttunnel autopilot model add <harness> [model]`")
		return nil
	}
	rows := make([][]string, 0, len(cfg.Models))
	for _, p := range cfg.Models {
		state := "yes"
		if p.Disabled {
			state = "no"
		}
		rows = append(rows, []string{p.Harness, usageDash(p.Model), state, firstLine(p.Note)})
	}
	renderDockerTable(env.Out, []string{"HARNESS", "MODEL", "ON", "GOOD FOR"}, rows)
	return nil
}

// runAutopilotModel adds or removes one pick: `model add <harness> [model]
// [--note <text>]`, `model rm <harness> [model]`.
func runAutopilotModel(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel autopilot model <add|rm> <harness> [model] [--note <text>]"
	if len(args) < 2 {
		return usageError("usage: %s", usage)
	}
	verb := args[0]
	if verb != "add" && verb != "rm" && verb != "remove" {
		return usageError("usage: %s", usage)
	}
	var rest []string
	var note string
	noteSet := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		flag, _, _ := strings.Cut(arg, "=")
		switch {
		case flag == "--note":
			if verb != "add" {
				return usageError("--note is only for add (usage: %s)", usage)
			}
			value, next, err := usageFlagValue(args, i, "--note")
			if err != nil {
				return err
			}
			if noteSet {
				return usageError("--note is given twice (usage: %s)", usage)
			}
			note, noteSet, i = value, true, next
		case strings.HasPrefix(arg, "-"):
			return usageError("unknown flag %q (usage: %s)", arg, usage)
		default:
			rest = append(rest, arg)
		}
	}
	if len(rest) < 1 || len(rest) > 2 {
		return usageError("usage: %s", usage)
	}
	harness := contracts.Harness(rest[0])
	if !harness.Valid() {
		return usageError("unknown harness %q; want one of %s", rest[0], strings.Join(harnessNames(), ", "))
	}
	model := ""
	if len(rest) == 2 {
		model = rest[1]
	}

	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	cfg, _, err := fetchAutopilot(ctx, c)
	if err != nil {
		return err
	}
	if verb == "add" {
		cfg.Models = append(cfg.Models, tuiAutopilotPick{
			Harness: string(harness), Model: model, Note: note,
		})
	} else {
		idx := indexAutopilotPick(cfg.Models, string(harness), model)
		if idx < 0 {
			return fmt.Errorf("no autopilot pick matches %s %s; run `agenttunnel autopilot models` to see them", harness, usageDash(model))
		}
		cfg.Models = append(cfg.Models[:idx:idx], cfg.Models[idx+1:]...)
	}
	if err := saveAutopilot(ctx, c, cfg); err != nil {
		return err
	}
	if env.JSON {
		saved, serve, err := fetchAutopilot(ctx, c)
		if err != nil {
			return err
		}
		return env.PrintJSON(autopilotStatusView(saved, serve))
	}
	if verb == "add" {
		label := string(harness)
		if model != "" {
			label += "/" + model
		}
		fmt.Fprintf(env.Out, "added autopilot pick %s\n", label)
	} else {
		fmt.Fprintf(env.Out, "removed autopilot pick %s %s\n", harness, usageDash(model))
	}
	return nil
}

// indexAutopilotPick is the first pick matching harness and model, or -1.
func indexAutopilotPick(models []tuiAutopilotPick, harness, model string) int {
	for i, p := range models {
		if p.Harness == harness && p.Model == model {
			return i
		}
	}
	return -1
}

// harnessNames lists the valid harness names, for an error message.
func harnessNames() []string {
	names := make([]string, 0, len(contracts.AllHarnesses()))
	for _, h := range contracts.AllHarnesses() {
		names = append(names, string(h))
	}
	sort.Strings(names)
	return names
}
