package contracts

// Autopilot is the experimental mode that asks a decision model which flow and
// which model should take a piece of work. These are its wire types.

// AutopilotMode says what Autopilot does with a decision.
type AutopilotMode string

const (
	// AutopilotOff asks nothing. It is the default.
	AutopilotOff AutopilotMode = "off"
	// AutopilotShadow records what it would have picked and changes nothing.
	AutopilotShadow AutopilotMode = "shadow"
	// AutopilotOn applies its picks.
	AutopilotOn AutopilotMode = "on"
)

// AutopilotModel is one runtime Autopilot may pick, with the user's note on
// what it is good for. An empty Model is the harness default. Disabled turns
// a model off without deleting it, so its note survives being switched back
// on; the zero value is enabled, so setups older than the field stay on.
type AutopilotModel struct {
	Harness  Harness `json:"harness"`
	Model    string  `json:"model,omitempty"`
	Note     string  `json:"note,omitempty"`
	Disabled bool    `json:"disabled,omitempty"`
}

// AutopilotConfig is the user's Autopilot setup. Rules is free text, one rule
// per line, handed to the decision model as written. Endpoint is the base URL
// of a server that answers POST /v1/systemone, and DecisionModel the model name
// sent to it.
type AutopilotConfig struct {
	Mode AutopilotMode `json:"mode"`
	// Serve asks the daemon to run the decision model itself on the endpoint's
	// loopback port, as a llama-server child or, with Runtime docker or podman,
	// as a container.
	Serve bool `json:"serve"`
	// Runtime is how the served model runs: AutopilotRuntimeLocal (the default),
	// AutopilotRuntimeDocker or AutopilotRuntimePodman.
	Runtime string `json:"runtime,omitempty"`
	// ServeModel is the Hugging Face spec the daemon serves, such as
	// LiquidAI/d1-2B-GGUF:Q4_K_M. Empty is the default model.
	ServeModel    string           `json:"serveModel,omitempty"`
	Endpoint      string           `json:"endpoint"`
	DecisionModel string           `json:"decisionModel"`
	Rules         string           `json:"rules"`
	Models        []AutopilotModel `json:"models"`
}

// How a served decision model runs.
const (
	// AutopilotRuntimeLocal runs llama-server from PATH. It is the default.
	AutopilotRuntimeLocal = "local"
	// AutopilotRuntimeDocker runs llama.cpp's server image under Docker.
	AutopilotRuntimeDocker = "docker"
	// AutopilotRuntimePodman runs llama.cpp's server image under Podman.
	AutopilotRuntimePodman = "podman"
)

// AutopilotDecisionModel is one decision model the daemon can serve for
// Autopilot. All are open-weight LiquidAI d1 models that answer /v1/systemone
// and run comfortably on a 24 GB Mac.
type AutopilotDecisionModel struct {
	// Spec is the Hugging Face model spec passed to llama-server's -hf flag.
	Spec string `json:"spec"`
	// Model is the model name sent to the decision server.
	Model string `json:"model"`
	// Label is the short name the settings card shows.
	Label string `json:"label"`
	// Size is the approximate total download, including the projector
	// llama-server fetches alongside the weights.
	Size string `json:"size"`
	// Note says what the model is good for.
	Note string `json:"note"`
}

// The decision model served when ServeModel is empty, and the name sent to it.
const (
	DefaultAutopilotServeModel    = "LiquidAI/d1-2B-GGUF:Q4_K_M"
	DefaultAutopilotDecisionModel = "LiquidAI/d1-2B"
)

// AutopilotDecisionModels are the models the settings offer for serving. The
// first is the default. d1-2B Q4_K_M is the smallest of the 2B family; Q8_0
// tightens its numeric and box answers; Omni adds audio and video; 600M is the
// fastest.
var AutopilotDecisionModels = []AutopilotDecisionModel{
	{Spec: DefaultAutopilotServeModel, Model: DefaultAutopilotDecisionModel, Label: "d1 2B · Q4_K_M", Size: "1.3 GB", Note: "Default: compact and fast for routing decisions"},
	{Spec: "LiquidAI/d1-2B-GGUF:Q8_0", Model: DefaultAutopilotDecisionModel, Label: "d1 2B · Q8_0", Size: "2.05 GB", Note: "The same 2B model at higher precision"},
	{Spec: "LiquidAI/d1-Omni-2B-GGUF:Q8_0", Model: "LiquidAI/d1-Omni-2B", Label: "d1 Omni 2B · Q8_0", Size: "2.17 GB", Note: "2B model with image, audio and video input"},
	{Spec: "LiquidAI/d1-omni-600M-GGUF:Q8_0", Model: "LiquidAI/d1-omni-600M", Label: "d1 Omni 600M · Q8_0", Size: "670 MB", Note: "Smallest and fastest, for quick routing decisions"},
}

// AutopilotDecisionModelFor returns the servable preset named by spec.
func AutopilotDecisionModelFor(spec string) (AutopilotDecisionModel, bool) {
	for _, m := range AutopilotDecisionModels {
		if m.Spec == spec {
			return m, true
		}
	}
	return AutopilotDecisionModel{}, false
}

// Autopilot flows: who takes a new thread's first turn.
const (
	FlowSolo = "solo"
	FlowTeam = "team"
	FlowPlan = "plan"
)

// Autopilot decision kinds.
const (
	// DecisionRoute picks the flow and model of a user turn, whether to split it
	// into subthreads, and whether a saved workflow should take it.
	DecisionRoute = "route"
	// DecisionTask picks the model of one dispatched task.
	DecisionTask = "task"
	// DecisionRecovery says what to do about a failed run.
	DecisionRecovery = "recovery"
	// DecisionCompact says whether this turn resumes the thread's harness
	// session or runs from the bounded history digest instead.
	DecisionCompact = "compact"
	// DecisionReview says whether what a turn changed gets a review thread.
	DecisionReview = "review"
	// DecisionDesign elects the designers of a collaborative design turn.
	DecisionDesign = "design"
)

// Autopilot compact actions: what a compact decision did with the session.
const (
	CompactKeep   = "keep"
	CompactDigest = "digest"
)

// Autopilot review actions.
const (
	ReviewStart = "review"
	ReviewSkip  = "skip"
)

// Autopilot recovery actions.
const (
	RecoverResume = "resume"
	RecoverSwitch = "switch"
	RecoverStop   = "stop"
)

// AuthorAutopilot marks Autopilot's notes in a transcript. It is not a user
// message, so recording one never opens a turn, and it is left out of the
// history agents are shown.
const AuthorAutopilot = "autopilot"

// AutopilotDecision is the structured side of an Autopilot note. Applied is
// false for a shadow decision and for one that changed nothing.
type AutopilotDecision struct {
	Kind       string  `json:"kind"`
	Applied    bool    `json:"applied,omitempty"`
	Flow       string  `json:"flow,omitempty"`
	Harness    Harness `json:"harness,omitempty"`
	Model      string  `json:"model,omitempty"`
	Action     string  `json:"action,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	// Subthreads is set when Autopilot decided whether to split the request.
	Subthreads *bool `json:"subthreads,omitempty"`
	// Workflow names the saved workflow Autopilot picked for the request.
	Workflow string  `json:"workflow,omitempty"`
	AgentID  AgentID `json:"agentId,omitempty"`
	// Models is the elected panel of a design decision; Harness and Model
	// name a single pick and cannot carry one.
	Models []AutopilotModel `json:"models,omitempty"`
}
