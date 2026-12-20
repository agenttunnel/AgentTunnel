package orchestrator

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// staticFingerprint names a static prompt half. A session records the
// fingerprint of the static text it was given, so a resumed run can tell
// whether that text is still the one it would send.
func staticFingerprint(static string) string {
	sum := sha256.Sum256([]byte(static))
	return hex.EncodeToString(sum[:8])
}

// passSpec shapes one run of an agent on base's harness and model. When prior
// is a session on that same harness and model, the run resumes it, and Prompt
// carries only the dynamic delta. The static text rides claude's system channel
// on every run. Other harnesses hold it in the session, so it is sent again only
// when it changed since the session recorded it: a tool section appeared, or
// this is the closing pass. Otherwise the run starts fresh with the full prompt.
// Claude gets a chosen session id, so the session is known from its first frame.
func passSpec(base providers.SessionSpec, prior *contracts.AgentSession, p SplitPrompt) providers.SessionSpec {
	spec := base
	if prior != nil && prior.ID != "" && prior.Harness == base.Harness && prior.Model == base.Model {
		spec.SessionID = prior.ID
		spec.Resume = true
		p.Dynamic = cmp.Or(p.Resumed, p.Dynamic)
		spec.Prompt = p.Dynamic
		switch {
		case base.Harness == contracts.HarnessClaude:
			spec.SystemPrompt = p.Static
		case prior.StaticHash != staticFingerprint(p.Static):
			spec.Prompt = p.Static + "\n\n" + p.Dynamic
		}
		return spec
	}
	spec.Prompt = p.Dynamic
	spec.SystemPrompt = p.Static
	if base.Harness == contracts.HarnessClaude {
		spec.SessionID = newSessionID()
	}
	return spec
}

// newSessionID returns a random RFC 4122 version 4 UUID, the only form claude
// accepts for a session id it is told to use. Empty means no id could be read,
// and the run then starts without one.
func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// priorSession is the harness session an agent's recorded runs left, if any.
// A turn Autopilot compacted resumes none of it.
func (r *Runner) priorSession(ctx context.Context, threadID contracts.ThreadID, agent contracts.AgentID) *contracts.AgentSession {
	if r.compacted(threadID) {
		return nil
	}
	st, err := r.engine.State(ctx, threadID)
	if err != nil || st == nil {
		return nil
	}
	return sessionOf(st.Agents[agent])
}

// sessionOf is the session an agent's latest run left, or nil when it left none.
func sessionOf(a contracts.Agent) *contracts.AgentSession {
	if a.HarnessSession == "" {
		return nil
	}
	return &contracts.AgentSession{ID: a.HarnessSession, Harness: a.SessionHarness, Model: a.SessionModel, StaticHash: a.SessionStaticHash, Covers: a.SessionCovers}
}

// captureSession is the one place a run's harness session is recorded. It
// records the session a frame names, with the harness, model and static
// fingerprint the run started on. Every frame repeats the id, so last holds the
// session already recorded for this run; the decider drops repeats across runs.
func (r *Runner) captureSession(ctx context.Context, threadID contracts.ThreadID, agent contracts.AgentID, spec providers.SessionSpec, ev providers.Event, fp string, last *string) {
	key := ev.HarnessSession + "|" + fp
	if ev.HarnessSession == "" || key == *last {
		return
	}
	*last = key
	r.observeSession(ctx, threadID, agent, contracts.AgentSession{ID: ev.HarnessSession, Harness: spec.Harness, Model: spec.Model, StaticHash: fp})
}

// observeSession records an agent's harness session on the thread.
func (r *Runner) observeSession(ctx context.Context, threadID contracts.ThreadID, agent contracts.AgentID, s contracts.AgentSession) {
	_ = r.engine.Dispatch(ctx, contracts.Command{
		ID:       r.nextID(),
		Type:     contracts.CmdAgentSessionObserve,
		ThreadID: threadID,
		SessionObserved: &contracts.AgentSessionObserved{
			AgentID:    agent,
			Session:    s.ID,
			Harness:    s.Harness,
			Model:      s.Model,
			StaticHash: s.StaticHash,
			Covers:     s.Covers,
		},
	})
}
