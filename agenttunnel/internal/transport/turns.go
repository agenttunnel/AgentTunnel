package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
)

// registerTurnHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerTurnHandlers(m map[string]handler) {
	addHandler(m, "thread.turn.start", d.rpcThreadTurnStart)
	addHandler(m, "thread.runCommand", d.rpcThreadRunCommand)
	addHandler(m, "thread.council.start", d.rpcThreadCouncilStart)
	addHandler(m, "thread.turn.stop", d.rpcThreadTurnStop)
	addHandler(m, "thread.steer", d.rpcThreadSteer)
	addHandler(m, "thread.btw", d.rpcThreadBtw)
}

func (d *Dispatcher) rpcThreadTurnStart(ctx context.Context, req Request) (any, error) {
	var p turnParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		return nil, fmt.Errorf("thread %q does not exist", p.ThreadID)
	}
	// A draft's first turn may omit the text: its title and description are
	// the prompt, so every client starts a draft the same way.
	text := p.Text
	if strings.TrimSpace(text) == "" && st.Draft {
		text = draftPrompt(st)
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("turn text is required")
	}
	prompt, err := d.promptWithAttachments(ctx, p.ThreadID, text, p.Attachments)
	if err != nil {
		return nil, err
	}
	refs, err := d.resolveImages(p.ThreadID, p.Images)
	if err != nil {
		return nil, err
	}
	cmd := contracts.Command{
		ID: d.nextID(), Type: contracts.CmdTurnStart, ThreadID: p.ThreadID, Text: text, Images: refs,
	}
	if p.Detach {
		return d.startDetachedTurn(ctx, p.ThreadID, prompt, cmd)
	}
	return d.runTurn(ctx, p.ThreadID, prompt, cmd)
}

func (d *Dispatcher) rpcThreadRunCommand(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Command  string             `json:"command"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	command := strings.TrimSpace(p.Command)
	if command == "" {
		return nil, errors.New("command is required")
	}
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		return nil, fmt.Errorf("thread %q does not exist", p.ThreadID)
	}
	// The command takes the turn slot: it cannot interleave with agent work,
	// and the Stop button cancels it through the same context.
	turnCtx, done, err := d.beginTurn(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	defer done()
	res, err := runShell(turnCtx, shellRun{
		Dir: d.threadWorkdir(ctx, p.ThreadID), Command: command,
		MaxBytes: shellOutputCap, Timeout: shellTimeout,
		Started: d.shellStarted,
	})
	if err != nil {
		return nil, err
	}
	if err := d.recordShell(ctx, p.ThreadID, command, res); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok": true, "exitCode": res.ExitCode, "truncated": res.Truncated,
		"timedOut": res.TimedOut, "stopped": res.Stopped,
	}, nil
}

func (d *Dispatcher) rpcThreadCouncilStart(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID           `json:"threadId"`
		Topic    string                       `json:"topic"`
		Rounds   int                          `json:"rounds"`
		Members  []orchestrator.CouncilMember `json:"members"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Topic) == "" {
		return nil, errors.New("council topic is required")
	}
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		return nil, fmt.Errorf("thread %q does not exist", p.ThreadID)
	}
	if d.orch == nil {
		return nil, errors.New("orchestrator is unavailable")
	}
	// A council runs agents: master conversations are not work threads.
	if err := d.refuseMasterTurn(ctx, p.ThreadID); err != nil {
		return nil, err
	}
	// The debate is a turn: the topic lands in the transcript and the turn
	// gate applies, so a council cannot race a normal turn.
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdTurnStart, ThreadID: p.ThreadID, Text: p.Topic,
	}); err != nil {
		return nil, err
	}
	turnCtx, done, err := d.beginTurn(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	defer done()
	stopReports := d.startStatusReports(turnCtx, p.ThreadID)
	defer stopReports()
	spec := orchestrator.CouncilSpec{Topic: p.Topic, Rounds: p.Rounds, Members: p.Members}
	consensus, err := d.orch.RunCouncil(turnCtx, p.ThreadID, spec)
	if err != nil {
		if turnCtx.Err() != nil {
			return map[string]any{"ok": true, "stopped": true}, nil
		}
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID:       d.nextID(),
		Type:     contracts.CmdMessageAppend,
		ThreadID: p.ThreadID,
		Message:  &contracts.MessageSent{MessageID: d.nextID(), Author: "council", Text: consensus},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "consensus": consensus}, nil
}

func (d *Dispatcher) rpcThreadTurnStop(ctx context.Context, req Request) (any, error) {
	var p threadParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if p.ThreadID == "" {
		return nil, errors.New("threadId is required")
	}
	return map[string]any{"ok": true, "stopped": d.stopTurn(p.ThreadID)}, nil
}

func (d *Dispatcher) rpcThreadSteer(ctx context.Context, req Request) (any, error) {
	var p turnParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Text) == "" {
		return nil, errors.New("steering text is required")
	}
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		return nil, fmt.Errorf("thread %q does not exist", p.ThreadID)
	}
	// Steering steers a running turn; a master conversation has none.
	if err := refuseMasterConversation(st, p.ThreadID); err != nil {
		return nil, err
	}
	if d.steering == nil {
		return nil, errors.New("steering is unavailable")
	}
	prompt, err := d.promptWithAttachments(ctx, p.ThreadID, p.Text, p.Attachments)
	if err != nil {
		return nil, err
	}
	// Images must resolve before the steering message is recorded: a
	// refused ref leaves no transcript entry.
	refs, err := d.resolveImages(p.ThreadID, p.Images)
	if err != nil {
		return nil, err
	}
	inputs, err := d.imageInputs(p.ThreadID, refs)
	if err != nil {
		return nil, err
	}
	if err := d.steerThread(ctx, p.ThreadID, p.Text, prompt, refs, inputs); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadBtw(ctx context.Context, req Request) (any, error) {
	// A side question is answered from a snapshot and recorded nowhere: it
	// takes no turn slot, so it works while a turn runs without steering it.
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Question string             `json:"question"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Question) == "" {
		return nil, errors.New("question is required")
	}
	if d.runner == nil {
		return nil, errors.New("side questions are unavailable")
	}
	// A side question runs an agent session on the thread; a master
	// conversation is chat history, not a work directory.
	if err := d.refuseMasterTurn(ctx, p.ThreadID); err != nil {
		return nil, err
	}
	answer, err := d.runner.Btw(ctx, p.ThreadID, p.Question)
	if err != nil {
		return nil, err
	}
	return map[string]any{"answer": answer}, nil
}
