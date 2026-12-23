package orchestrator

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// A thread's conversation outlives the harness that ran it. The daemon's own
// record — messages, tool calls, and what an unfinished run had said — is
// written out as a session in the next harness's format, which then resumes it
// as if it had run those turns itself.

const (
	// recordOutputClip bounds one tool result in a written session, and
	// recordOutputBudget all of them: the newest turns keep theirs.
	recordOutputClip   = 8000
	recordOutputBudget = 400_000
	droppedOutput      = "(output left out to save context)"
)

// convertSession writes the thread's messages as a session of harness. Nil
// means none could be written, and the run takes the history as prompt text.
func (r *Runner) convertSession(ctx context.Context, state *domain.ThreadState, harness contracts.Harness, model string, messages []domain.Message) *contracts.AgentSession {
	if r.registry == nil || len(messages) == 0 {
		return nil
	}
	image := func(ref contracts.ImageRef) providers.ImageInput {
		in := providers.ImageInput{Mime: ref.Mime, Name: ref.Name}
		if r.imagePath != nil {
			in.Path = r.imagePath(state.ID, ref.ID)
		}
		return in
	}
	// Lead zero and the solo agent share one id, so a thread that moved between
	// solo and team mode keeps its tool calls.
	turns := recordTurns(messages, r.logs.AllAgentEntries(state.ID, leadAgentID(0)), image)
	id, err := r.registry.WriteSession(ctx, harness, r.workdirFor(ctx, state.ID), turns)
	if err != nil {
		r.auditLog("session.convert.error", map[string]any{"thread": string(state.ID), "harness": string(harness), "error": err.Error()})
		return nil
	}
	r.auditLog("session.convert", map[string]any{"thread": string(state.ID), "harness": string(harness), "turns": len(turns), "session": id})
	return &contracts.AgentSession{ID: id, Harness: harness, Model: model}
}

// conversation drops Autopilot's notes, which are about the run: no session
// holds them, and one arriving late does not make a session stale.
func conversation(messages []domain.Message) []domain.Message {
	return slices.DeleteFunc(slices.Clone(messages), func(m domain.Message) bool { return m.Author == contracts.AuthorAutopilot })
}

// soloSession is the session a solo turn continues: the agent's own while it
// holds everything said so far on this harness, else the thread written out as
// a new one. A turn Autopilot compacted gets neither — nil means the
// conversation enters the turn as prompt text, within the digest's budget.
func (r *Runner) soloSession(ctx context.Context, state *domain.ThreadState, agent contracts.AgentID, rt contracts.LeadRuntime, current string) *contracts.AgentSession {
	if r.compacted(state.ID) {
		return nil
	}
	prior := conversation(priorMessages(state, current))
	if len(prior) == 0 {
		return nil
	}
	if own := sessionOf(state.Agents[agent]); own != nil && own.Harness == rt.Harness && own.Covers == prior[len(prior)-1].ID {
		return own
	}
	return r.convertSession(ctx, state, rt.Harness, rt.Model, prior)
}

// seedLeadSession gives a lead that moved to another harness or model the
// thread's turns as a session of its own, which its pass then resumes. A turn
// Autopilot compacted seeds nothing: the lead reads the digest instead.
func (r *Runner) seedLeadSession(ctx context.Context, state *domain.ThreadState, agent contracts.AgentID, harness contracts.Harness, model, current string) {
	if r.compacted(state.ID) {
		return
	}
	if own := r.priorSession(ctx, state.ID, agent); own != nil && own.Harness == harness && own.Model == model {
		return
	}
	prior := conversation(priorMessages(state, current))
	if s := r.convertSession(ctx, state, harness, model, prior); s != nil {
		s.Covers = leadCovers + prior[len(prior)-1].ID
		r.observeSession(ctx, state.ID, agent, *s)
	}
}

// leadCovers marks, in a session's Covers, one a team lead ran. It was told it
// leads a team, so a solo turn does not continue it.
const leadCovers = "lead:"

// leadHoldsHistory reports whether the session a lead would resume already
// holds the conversation in prior, its own or one a solo turn left.
func leadHoldsHistory(a contracts.Agent, prior []domain.Message) bool {
	prior = conversation(prior)
	return len(prior) > 0 && a.HarnessSession != "" && strings.TrimPrefix(a.SessionCovers, leadCovers) == prior[len(prior)-1].ID
}

// coverSession records that the agent's session holds the thread up to its last
// message, so the next turn can resume it. author is the name the agent's own
// messages carry. A message from anyone else during the turn never reached the
// session, which is then left to be rewritten.
func (r *Runner) coverSession(ctx context.Context, threadID contracts.ThreadID, agent contracts.AgentID, author string) {
	ctx = context.WithoutCancel(ctx)
	state, err := r.engine.State(ctx, threadID)
	if err != nil {
		return
	}
	messages := conversation(state.Messages)
	own := sessionOf(state.Agents[agent])
	if own == nil || len(messages) == 0 {
		return
	}
	for _, m := range messages {
		if m.Turn == state.Turn && agentAuthor(m.Author) && m.Author != author && m.Author != string(state.ControlledBy) {
			return
		}
	}
	own.Covers = messages[len(messages)-1].ID
	if author != soloName {
		own.Covers = leadCovers + own.Covers
	}
	r.observeSession(ctx, threadID, agent, *own)
}

// agentAuthor reports whether a message is an agent answering, as opposed to
// something said to it.
func agentAuthor(author string) bool {
	switch author {
	case "user", "steering", "shell", contracts.AuthorStatus:
		return false
	}
	return true
}

// recordTurns is a thread's conversation as its agent lived it: what was said
// to it each turn, then its words and tool calls in order.
func recordTurns(messages []domain.Message, entries []contracts.LogEntry, image func(contracts.ImageRef) providers.ImageInput) []providers.Turn {
	messages = conversation(messages)
	var turns []providers.Turn
	for i := 0; i < len(messages); {
		number := messages[i].Turn
		end := i
		for end < len(messages) && messages[end].Turn == number {
			end++
		}
		group := messages[i:end]
		t := providers.Turn{At: group[0].At}
		var said []string
		var replies []string
		var closed time.Time
		for _, m := range group {
			// A controller's relaunch opens a turn the way the user does.
			if agentAuthor(m.Author) && m.ID != group[0].ID {
				replies = append(replies, m.Text)
				closed = m.At
				continue
			}
			text := strings.TrimSpace(m.Text)
			if m.Author == "steering" || m.Author == "shell" || m.Author == contracts.AuthorStatus {
				text = "[" + m.Author + "] " + text
			}
			said = append(said, text)
			for _, ref := range m.Images {
				if img := image(ref); img.Path != "" {
					t.Images = append(t.Images, img)
				}
			}
		}
		// A turn's log lines run to its reply, or else to the next turn. Lines
		// after a reply belong to turns a rewind removed.
		if closed.IsZero() && end < len(messages) {
			closed = messages[end].At
		}
		t.Prompt = strings.Join(said, "\n\n")
		if number > 0 {
			t.Steps = turnSteps(entries, group[0].At, closed)
		}
		for _, reply := range replies {
			if !covered(t.Steps, reply) {
				t.Steps = append(t.Steps, providers.Step{Text: reply})
			}
		}
		turns = append(turns, t)
		i = end
	}
	budget := recordOutputBudget
	for i := len(turns) - 1; i >= 0; i-- {
		for _, s := range slices.Backward(turns[i].Steps) {
			for j := len(s.Calls) - 1; j >= 0; j-- {
				if budget -= len(s.Calls[j].Output); budget < 0 {
					s.Calls[j].Output = droppedOutput
				}
			}
		}
	}
	return turns
}

// covered reports whether the logged words already hold a reply.
func covered(steps []providers.Step, reply string) bool {
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return true
	}
	for _, s := range slices.Backward(steps) {
		if last := strings.TrimSpace(s.Text); last != "" {
			return strings.Contains(reply, last) || strings.Contains(last, reply)
		}
	}
	return false
}

// turnSteps folds the agent's log lines in [from, to] into steps. A zero to has
// no upper bound. A call's start and result share an id; a harness that reports
// no id logs one line per call.
func turnSteps(entries []contracts.LogEntry, from, to time.Time) []providers.Step {
	var steps []providers.Step
	var text strings.Builder
	var calls []providers.Call
	byID := map[string][2]int{}
	status := map[[2]int]*contracts.ToolCall{}
	outputs := map[[2]int]string{}
	flush := func() {
		if s := strings.TrimSpace(text.String()); s != "" || len(calls) > 0 {
			steps = append(steps, providers.Step{Text: s, Calls: calls})
		}
		text.Reset()
		calls = nil
	}
	for _, e := range entries {
		if e.At.Before(from) || (!to.IsZero() && e.At.After(to)) {
			continue
		}
		switch {
		case e.Kind == contracts.LogTool:
			c := providers.Call{Tool: "tool", Detail: strings.TrimSpace(e.Text)}
			if t := e.Tool; t != nil {
				c.Tool, c.Command, c.Path, c.Output = t.Name, t.Command, t.Path, t.Diff
				byID[t.ID] = [2]int{len(steps), len(calls)}
			}
			calls = append(calls, c)
		case e.Tool != nil:
			at, ok := byID[e.Tool.ID]
			if !ok {
				continue
			}
			outputs[at], status[at] = e.Text, e.Tool
		case e.Kind == contracts.LogText:
			// Words after a call start the next step.
			if len(calls) > 0 && strings.TrimSpace(e.Text) != "" {
				flush()
			}
			text.WriteString(e.Text)
		}
	}
	flush()
	for at, output := range outputs {
		c := &steps[at[0]].Calls[at[1]]
		t := status[at]
		if t.ExitCode != nil && *t.ExitCode != 0 {
			output = "exit " + strconv.Itoa(*t.ExitCode) + "\n" + output
		}
		c.Failed = t.Status == contracts.ToolFailed
		c.Output = strings.TrimSpace(contextstore.ClipMiddle(strings.TrimSpace(c.Output+"\n"+output), recordOutputClip))
	}
	return steps
}
