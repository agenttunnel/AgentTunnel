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
	// loopback port, as a llama-server child or, with Runtime docker, as a
	// container.
	Serve bool `json:"serve"`
	// Runtime is how the served model runs: AutopilotRuntimeLocal (the default)
	// or AutopilotRuntimeDocker.
	Runtime       string           `json:"runtime,omitempty"`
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
)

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
