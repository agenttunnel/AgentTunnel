package orchestrator

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

// specRecorder keeps every spawn's spec in order, so a test asserts on what a
// run was given rather than on what its script printed.
type specRecorder struct {
	mu    sync.Mutex
	specs []providers.SessionSpec
}

func (rec *specRecorder) add(spec providers.SessionSpec) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rec.specs = append(rec.specs, spec)
}

// all returns a snapshot of every spec recorded so far. Detached title
// generation can still spawn after a turn returns, so reads must take the lock.
func (rec *specRecorder) all() []providers.SessionSpec {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return slices.Clone(rec.specs)
}

// leads returns the lead's pass runs in order. Title sessions also run as the
// orchestrator role under the lead's id, so they are filtered out by their prompt.
func (rec *specRecorder) leads() []providers.SessionSpec {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []providers.SessionSpec
	for _, s := range rec.specs {
		if s.Role == contracts.RoleOrchestrator && !strings.Contains(s.Prompt, "Name this coding session") {
			out = append(out, s)
		}
	}
	return out
}

func shRun(script string) providers.CommandSpec {
	return providers.CommandSpec{Binary: "sh", Args: []string{"-c", script}, PromptVia: "stdin"}
}

// leadDispatchPass is a lead pass that dispatches one executor task and names
// the lead's harness session on every frame, as opencode does.
func leadDispatchPass(n int) string {
	return fmt.Sprintf(`printf '%%s\n' "__AGENTTUNNEL_TOOL__ {\"name\":\"dispatch_task\",\"taskId\":\"impl%d\",\"task\":\"work %d\",\"role\":\"executor\"}"
printf '{"type":"text","sessionID":"ses_lead","text":"report-%d"}\n'`, n, n, n)
}

const doneScript = `printf '{"type":"text","text":"done"}\n'`

// A lead's pass 2 of a turn resumes the session pass 1 named, and the resumed
// run carries only the dynamic delta. The first pass starts fresh with the
// static text in front.
func TestLeadResumesItsSessionAcrossPasses(t *testing.T) {
	rec := &specRecorder{}
	var mu sync.Mutex
	leadRuns := 0
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		rec.add(spec)
		if spec.Role != contracts.RoleOrchestrator {
			return shRun(doneScript), nil
		}
		mu.Lock()
		n := leadRuns
		leadRuns++
		mu.Unlock()
		return shRun(leadDispatchPass(n)), nil
	})
	if err := New(r).RunTurn(ctx, "t1", "please build the feature"); err != nil {
		t.Fatalf("run turn: %v", err)
	}

	leads := rec.leads()
	if len(leads) < 2 {
		t.Fatalf("want at least two lead passes, got %d", len(leads))
	}
	first, second := leads[0], leads[1]
	if first.Resume || first.SessionID != "" {
		t.Fatalf("first pass should start fresh: resume=%v id=%q", first.Resume, first.SessionID)
	}
	if !strings.Contains(first.SystemPrompt, "Dispatching work") || strings.Contains(first.Prompt, "Dispatching work") {
		t.Fatalf("static text must ride the system prompt on the first pass, not the prompt")
	}

	if !second.Resume || second.SessionID != "ses_lead" {
		t.Fatalf("pass 2 should resume ses_lead: resume=%v id=%q", second.Resume, second.SessionID)
	}
	// Once the first dispatch exists, the static text gains its subagent
	// tool sections. The session holds the old text, so the resumed prompt
	// sends the current static text, then the dynamic delta.
	if second.SystemPrompt != "" {
		t.Fatalf("opencode has no system channel; SystemPrompt = %d bytes", len(second.SystemPrompt))
	}
	if !strings.Contains(second.Prompt, "Dispatching work") || !strings.Contains(second.Prompt, "please build the feature") {
		t.Fatalf("resumed prompt must carry the changed static text and the delta:\n%s", second.Prompt)
	}

	state, _ := eng.State(ctx, "t1")
	got := sessionOf(state.Agents[first.AgentID])
	if got == nil || got.ID != "ses_lead" || got.Harness != first.Harness || got.Model != first.Model || got.StaticHash == "" {
		t.Fatalf("recorded session = %+v, want ses_lead on %s with a static fingerprint", got, first.Harness)
	}
}

// A new turn on an unchanged lead runtime resumes the session; changing the
// lead's model starts a fresh one, and the new session records the new model.
func TestLeadSessionFollowsTurnsAndInvalidatesOnModelSwitch(t *testing.T) {
	rec := &specRecorder{}
	r, eng, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		rec.add(spec)
		if spec.Role != contracts.RoleOrchestrator {
			return shRun(doneScript), nil
		}
		return shRun(`printf '{"type":"text","sessionID":"ses_lead","text":"report"}\n'`), nil
	})
	o := New(r)
	if err := o.RunTurn(ctx, "t1", "first request"); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	afterFirst := len(rec.leads())

	if err := o.RunTurn(ctx, "t1", "second request"); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	second := rec.leads()[afterFirst]
	if !second.Resume || second.SessionID != "ses_lead" {
		t.Fatalf("turn 2 on the same runtime should resume: resume=%v id=%q", second.Resume, second.SessionID)
	}

	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "lr", Type: contracts.CmdLeadRuntimeSet, ThreadID: "t1",
		LeadRuntime: &contracts.LeadRuntimeSet{Index: 0, Runtime: contracts.LeadRuntime{Harness: second.Harness, Model: "model-b"}},
	}); err != nil {
		t.Fatal(err)
	}
	afterSecond := len(rec.leads())
	if err := o.RunTurn(ctx, "t1", "third request"); err != nil {
		t.Fatalf("turn 3: %v", err)
	}
	switched := rec.leads()[afterSecond]
	if switched.Model != "model-b" {
		t.Fatalf("turn 3 ran on model %q, want model-b", switched.Model)
	}
	if switched.Resume || switched.SessionID != "" {
		t.Fatalf("a model switch must start fresh: resume=%v id=%q", switched.Resume, switched.SessionID)
	}
	if !strings.Contains(switched.SystemPrompt, "Dispatching work") {
		t.Fatalf("a fresh run carries the static text again")
	}
	state, _ := eng.State(ctx, "t1")
	if got := sessionOf(state.Agents[switched.AgentID]); got == nil || got.Model != "model-b" {
		t.Fatalf("the fresh session should record model-b, got %+v", got)
	}
}

// leadResumeTurn runs a turn whose lead pass 2 resumes the session and runs
// resumeScript instead of answering. It returns the lead's passes in order and
// the turn's error.
func leadResumeTurn(t *testing.T, resumeScript string) ([]providers.SessionSpec, error) {
	t.Helper()
	rec := &specRecorder{}
	var mu sync.Mutex
	leadRuns := 0
	failed := false
	r, _, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		rec.add(spec)
		if spec.Role != contracts.RoleOrchestrator {
			return shRun(doneScript), nil
		}
		mu.Lock()
		defer mu.Unlock()
		if spec.Resume && !failed {
			failed = true
			return shRun(resumeScript), nil
		}
		n := leadRuns
		leadRuns++
		return shRun(leadDispatchPass(n)), nil
	})
	err := New(r).RunTurn(ctx, "t1", "please build the feature")
	return rec.leads(), err
}

// assertLeadFallsBackFresh checks a turn whose resumed lead pass failed: a
// resumed pass, then a fresh retry carrying the full prompt.
func assertLeadFallsBackFresh(t *testing.T, leads []providers.SessionSpec, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("a failed resume should fall back, got: %v", err)
	}
	var resumed, fallback *providers.SessionSpec
	for i := range leads {
		if leads[i].Resume && resumed == nil {
			resumed = &leads[i]
		} else if resumed != nil && !leads[i].Resume && fallback == nil {
			fallback = &leads[i]
		}
	}
	if resumed == nil || fallback == nil {
		t.Fatalf("want a resumed pass then a fresh retry, got %d passes", len(leads))
	}
	if !strings.Contains(fallback.SystemPrompt, "Dispatching work") || !strings.Contains(fallback.Prompt, "please build the feature") {
		t.Fatalf("the fresh retry must carry the full prompt")
	}
}

// A lead resume that fails before saying anything is retried once fresh, with
// the full prompt, and the turn still completes.
func TestFailedLeadResumeFallsBackFresh(t *testing.T) {
	leads, err := leadResumeTurn(t, `exit 3`)
	assertLeadFallsBackFresh(t, leads, err)
}

// A resumed lead that exits 0 having printed nothing is a stale or swallowed
// session, not a finished pass: it is retried fresh.
func TestSilentLeadResumeFallsBackFresh(t *testing.T) {
	leads, err := leadResumeTurn(t, `exit 0`)
	assertLeadFallsBackFresh(t, leads, err)
}

// A resumed lead that prints a diagnostic on stderr and exits non-zero has
// produced nothing on stdout, so it is retried fresh.
func TestStderrOnlyLeadResumeFallsBackFresh(t *testing.T) {
	leads, err := leadResumeTurn(t, `printf 'session not found\n' >&2; exit 3`)
	assertLeadFallsBackFresh(t, leads, err)
}

// reviveTurn runs one turn in which the lead revives a finished hub with a
// follow-up. hubNamesSession makes the hub's first run report a harness session.
// resumeScript, when set, is what a resumed revive runs instead of answering.
// It returns the revived hub's specs in spawn order.
func reviveTurn(t *testing.T, hubNamesSession bool, resumeScript string) []providers.SessionSpec {
	t.Helper()
	const question = "which file did you touch?"
	rec := &specRecorder{}
	var r *Runner
	var ctx context.Context
	r, _, ctx = newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		rec.add(spec)
		if spec.Role == contracts.RoleOrchestrator {
			if passOf(spec) == 0 {
				return shRun(`printf '%s\n' "__AGENTTUNNEL_TOOL__ {\"name\":\"dispatch_task\",\"taskId\":\"hub\",\"task\":\"write the config loader\",\"role\":\"tester\"}"
printf '{"type":"text","text":"report-0"}\n'`), nil
			}
			if passOf(spec) == 1 {
				// The follow-up arrives mid-pass, like a tool call posted while it runs.
				r.tools.Post("t1", toolbox.Call{Kind: toolbox.KindRevive, AgentID: "agent-orchestrator", To: "hub", Text: question})
			}
			return shRun(`printf '{"type":"text","text":"report"}\n'`), nil
		}
		if strings.Contains(spec.Prompt, question) {
			if spec.Resume && resumeScript != "" {
				return shRun(resumeScript), nil
			}
			return shRun(`printf '{"type":"text","text":"REVIVED-ANSWER"}\n'`), nil
		}
		if hubNamesSession {
			return shRun(`printf '{"type":"text","sessionID":"ses_hub","text":"hub first run done"}\n'`), nil
		}
		return shRun(`printf '{"type":"text","text":"hub first run done"}\n'`), nil
	})
	if err := New(r).RunTurn(ctx, "t1", "please build the feature"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	var revived []providers.SessionSpec
	for _, s := range rec.all() {
		if s.Role != contracts.RoleOrchestrator && strings.Contains(s.Prompt, question) {
			revived = append(revived, s)
		}
	}
	return revived
}

// A revive of a hub that recorded its session resumes it: the revived run gets
// only the lead's question, not the pasted log.
func TestReviveResumesTheTargetSession(t *testing.T) {
	revived := reviveTurn(t, true, "")
	if len(revived) != 1 {
		t.Fatalf("want one revived run, got %d", len(revived))
	}
	got := revived[0]
	if !got.Resume || got.SessionID != "ses_hub" {
		t.Fatalf("revive should resume ses_hub: resume=%v id=%q", got.Resume, got.SessionID)
	}
	if got.Prompt != reviveResumePrompt("hub", "which file did you touch?") {
		t.Fatalf("resumed revive prompt is not the question alone:\n%s", got.Prompt)
	}
	if strings.Contains(got.Prompt, "hub first run done") {
		t.Fatal("resumed revive pasted the previous log")
	}
}

// A hub with no recorded session revives the old way, pasting its log.
func TestReviveFallsBackToLogPasteWithoutSession(t *testing.T) {
	revived := reviveTurn(t, false, "")
	if len(revived) != 1 {
		t.Fatalf("want one revived run, got %d", len(revived))
	}
	if revived[0].Resume || revived[0].SessionID != "" {
		t.Fatalf("no recorded session: revive must start fresh, got resume=%v id=%q", revived[0].Resume, revived[0].SessionID)
	}
	if !strings.Contains(revived[0].Prompt, "hub first run done") {
		t.Fatalf("log-paste revive lost the previous output:\n%s", revived[0].Prompt)
	}
}

// A revive whose resumed run fails before answering is retried once fresh with
// the log-paste prompt, and the turn still completes.
func TestFailedReviveResumeFallsBackFresh(t *testing.T) {
	assertReviveFallsBackFresh(t, reviveTurn(t, true, `exit 3`))
}

// A resumed revive that exits 0 having printed nothing is retried fresh with
// the log-paste prompt.
func TestSilentReviveResumeFallsBackFresh(t *testing.T) {
	assertReviveFallsBackFresh(t, reviveTurn(t, true, `exit 0`))
}

// A resumed revive whose only output is a stderr diagnostic, then a non-zero
// exit, is retried fresh: stderr is no answer.
func TestStderrOnlyReviveResumeFallsBackFresh(t *testing.T) {
	assertReviveFallsBackFresh(t, reviveTurn(t, true, `printf 'session not found\n' >&2; exit 3`))
}

// A resumed revive that exits 0 with only a stderr line is also retried fresh:
// the run emitted something, so only the stdout check catches it.
func TestStderrOnlyCleanReviveResumeFallsBackFresh(t *testing.T) {
	assertReviveFallsBackFresh(t, reviveTurn(t, true, `printf 'warning: stale session\n' >&2`))
}

func assertReviveFallsBackFresh(t *testing.T, revived []providers.SessionSpec) {
	t.Helper()
	if len(revived) != 2 {
		t.Fatalf("want a resumed revive then a fresh retry, got %d runs", len(revived))
	}
	if !revived[0].Resume || revived[1].Resume {
		t.Fatalf("first run must resume and the retry must be fresh: %v then %v", revived[0].Resume, revived[1].Resume)
	}
	if !strings.Contains(revived[1].Prompt, "hub first run done") {
		t.Fatalf("the retry must carry the full log-paste prompt:\n%s", revived[1].Prompt)
	}
}

var sessionUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// passSpec's rules, without a harness: a resume needs the same harness and
// model, claude's fresh run gets a UUID it can be resumed by, and the static
// text rides the system channel only where the harness has one.
func TestPassSpecResumesOnlyOnSameHarnessAndModel(t *testing.T) {
	split := SplitPrompt{Static: "STATIC", Dynamic: "DYNAMIC"}
	base := providers.SessionSpec{Harness: contracts.HarnessClaude, Model: "m1"}
	same := &contracts.AgentSession{ID: "11111111-2222-4333-8444-555555555555", Harness: contracts.HarnessClaude, Model: "m1"}

	resumed := passSpec(base, same, split)
	if !resumed.Resume || resumed.SessionID != same.ID || resumed.Prompt != "DYNAMIC" || resumed.SystemPrompt != "STATIC" {
		t.Fatalf("same harness and model should resume with the delta: %+v", resumed)
	}

	cases := map[string]*contracts.AgentSession{
		"no session":    nil,
		"empty id":      {Harness: contracts.HarnessClaude, Model: "m1"},
		"other model":   {ID: same.ID, Harness: contracts.HarnessClaude, Model: "m2"},
		"other harness": {ID: same.ID, Harness: contracts.HarnessCodex, Model: "m1"},
		"default model": {ID: same.ID, Harness: contracts.HarnessClaude},
	}
	for name, prior := range cases {
		spec := passSpec(base, prior, split)
		if spec.Resume {
			t.Fatalf("%s: must start fresh, got resume=%v", name, spec.Resume)
		}
		if !sessionUUID.MatchString(spec.SessionID) {
			t.Fatalf("%s: claude's fresh run needs a UUID, got %q", name, spec.SessionID)
		}
		if spec.Prompt != "DYNAMIC" || spec.SystemPrompt != "STATIC" {
			t.Fatalf("%s: fresh run should carry both halves: %+v", name, spec)
		}
	}

	// Other harnesses take no chosen id. A resume whose session already holds
	// the current static text sends only the delta; a changed static text is
	// sent again in the prompt.
	open := providers.SessionSpec{Harness: contracts.HarnessOpenCode, Model: "m1"}
	fresh := passSpec(open, nil, split)
	if fresh.SessionID != "" || fresh.Resume || fresh.SystemPrompt != "STATIC" {
		t.Fatalf("opencode fresh = %+v", fresh)
	}
	holds := &contracts.AgentSession{ID: "ses_x", Harness: contracts.HarnessOpenCode, Model: "m1", StaticHash: staticFingerprint("STATIC")}
	delta := passSpec(open, holds, split)
	if !delta.Resume || delta.SessionID != "ses_x" || delta.SystemPrompt != "" || delta.Prompt != "DYNAMIC" {
		t.Fatalf("opencode resume with current static = %+v", delta)
	}
	stale := &contracts.AgentSession{ID: "ses_x", Harness: contracts.HarnessOpenCode, Model: "m1", StaticHash: staticFingerprint("OLD")}
	changed := passSpec(open, stale, split)
	if !changed.Resume || changed.Prompt != "STATIC\n\nDYNAMIC" || changed.SystemPrompt != "" {
		t.Fatalf("opencode resume with changed static = %+v", changed)
	}
}

// The closing pass runs on the resumed session with the final-report text,
// which differs from the regular static text, so it reaches the lead.
func TestClosingPassOnResumedSessionCarriesFinalReport(t *testing.T) {
	rec := &specRecorder{}
	var mu sync.Mutex
	leadRuns := 0
	r, _, ctx := newHarnessInvoking(t, func(spec providers.SessionSpec) (providers.CommandSpec, error) {
		rec.add(spec)
		if spec.Role != contracts.RoleOrchestrator {
			return shRun(doneScript), nil
		}
		mu.Lock()
		n := leadRuns
		leadRuns++
		mu.Unlock()
		return shRun(leadDispatchPass(n)), nil
	})
	if err := New(r).RunTurn(ctx, "t1", "please build the feature"); err != nil {
		t.Fatalf("run turn: %v", err)
	}
	leads := rec.leads()
	closing := leads[len(leads)-1]
	if !closing.Resume {
		t.Fatalf("closing pass should resume the lead's session")
	}
	if !strings.Contains(fullPrompt(closing), "## Final report") {
		t.Fatalf("closing pass on a resumed session lost the final-report text:\n%s", fullPrompt(closing))
	}
}

// newSessionID yields a UUID that claude accepts as --session-id.
func TestNewSessionIDIsAUUID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		id := newSessionID()
		if !sessionUUID.MatchString(id) {
			t.Fatalf("not a v4 UUID: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}
