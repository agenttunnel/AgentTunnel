package transport

import (
	"context"
	"errors"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
)

// registerContextHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerContextHandlers(m map[string]handler) {
	addHandler(m, "context.inherited.get", d.rpcContextInheritedGet)
	addHandler(m, "context.inherited.save", d.rpcContextInheritedSave)
	addHandler(m, "context.inherited.rule.save", d.rpcContextInheritedRuleSave)
	addHandler(m, "context.inherited.rule.delete", d.rpcContextInheritedRuleDelete)
	addHandler(m, "thread.context.get", d.rpcThreadContextGet)
	addHandler(m, "thread.context.entry.save", d.rpcThreadContextEntrySave)
	addHandler(m, "thread.context.entry.delete", d.rpcThreadContextEntryDelete)
	addHandler(m, "thread.context.entry.insert", d.rpcThreadContextEntryInsert)
}

func (d *Dispatcher) rpcContextInheritedGet(ctx context.Context, req Request) (any, error) {
	inh := d.inherited()
	if inh == nil {
		return nil, errors.New("inherited context is unavailable")
	}
	guide, err := inh.Guide()
	if err != nil {
		return nil, err
	}
	logText, err := inh.Log()
	if err != nil {
		return nil, err
	}
	improvements, err := inh.Improvements()
	if err != nil {
		return nil, err
	}
	rules, err := inh.Rules()
	if err != nil {
		return nil, err
	}
	rendered, _ := inh.Render()
	return map[string]any{
		"dir": inh.Dir(), "guide": guide, "log": logText,
		"improvements": improvements, "rules": rules, "rendered": rendered,
	}, nil
}

func (d *Dispatcher) rpcContextInheritedSave(ctx context.Context, req Request) (any, error) {
	var p struct {
		Guide        *string `json:"guide"`
		Log          *string `json:"log"`
		Improvements *string `json:"improvements"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	inh := d.inherited()
	if inh == nil {
		return nil, errors.New("inherited context is unavailable")
	}
	if p.Guide != nil {
		if err := inh.SetGuide(*p.Guide); err != nil {
			return nil, err
		}
	}
	if p.Log != nil {
		if err := inh.SetLog(*p.Log); err != nil {
			return nil, err
		}
	}
	if p.Improvements != nil {
		if err := inh.SetImprovements(*p.Improvements); err != nil {
			return nil, err
		}
	}
	d.auditLog("context.save", map[string]any{
		"guideSet": p.Guide != nil, "logSet": p.Log != nil, "improvementsSet": p.Improvements != nil,
	})
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcContextInheritedRuleSave(ctx context.Context, req Request) (any, error) {
	var p struct {
		Name string `json:"name"`
		Body string `json:"body"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, errors.New("rule name is required")
	}
	inh := d.inherited()
	if inh == nil {
		return nil, errors.New("inherited context is unavailable")
	}
	if err := inh.SetRule(p.Name, p.Body); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcContextInheritedRuleDelete(ctx context.Context, req Request) (any, error) {
	var p struct {
		Name string `json:"name"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	inh := d.inherited()
	if inh == nil {
		return nil, errors.New("inherited context is unavailable")
	}
	if err := inh.DeleteRule(p.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadContextGet(ctx context.Context, req Request) (any, error) {
	var p threadParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	nb, err := d.notebook(p.ThreadID)
	if err != nil {
		return nil, err
	}
	st, err := d.engine.State(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"keys": notebookView(nb, st.Shared)}, nil
}

func (d *Dispatcher) rpcThreadContextEntrySave(ctx context.Context, req Request) (any, error) {
	var p notebookEntryParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Value) == "" {
		return nil, errors.New("an empty entry is a delete; use thread.context.entry.delete")
	}
	nb, err := d.notebook(p.ThreadID)
	if err != nil {
		return nil, err
	}
	if err := nb.Edit(p.Key, p.Index, p.Value, contextstore.UserAuthor); err != nil {
		return nil, err
	}
	if err := d.runner.SyncCard(ctx, p.ThreadID, p.Key); err != nil {
		return nil, err
	}
	d.auditLog("context.entry.save", map[string]any{"threadId": string(p.ThreadID), "key": p.Key})
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadContextEntryDelete(ctx context.Context, req Request) (any, error) {
	var p notebookEntryParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	nb, err := d.notebook(p.ThreadID)
	if err != nil {
		return nil, err
	}
	if err := nb.Remove(p.Key, p.Index); err != nil {
		return nil, err
	}
	if err := d.runner.SyncCard(ctx, p.ThreadID, p.Key); err != nil {
		return nil, err
	}
	d.auditLog("context.entry.delete", map[string]any{"threadId": string(p.ThreadID), "key": p.Key})
	return map[string]any{"ok": true}, nil
}

func (d *Dispatcher) rpcThreadContextEntryInsert(ctx context.Context, req Request) (any, error) {
	// Puts back an entry that thread.context.entry.delete removed, at its old index.
	var p notebookEntryParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Value) == "" {
		return nil, errors.New("an entry needs a value")
	}
	nb, err := d.notebook(p.ThreadID)
	if err != nil {
		return nil, err
	}
	author := p.Author
	if author == "" {
		author = contextstore.UserAuthor
	}
	if err := nb.Insert(p.Key, p.Index, p.Value, author); err != nil {
		return nil, err
	}
	if p.Card {
		if err := d.runner.RestoreCard(ctx, p.ThreadID, p.Key); err != nil {
			return nil, err
		}
	} else if err := d.runner.SyncCard(ctx, p.ThreadID, p.Key); err != nil {
		return nil, err
	}
	d.auditLog("context.entry.insert", map[string]any{"threadId": string(p.ThreadID), "key": p.Key})
	return map[string]any{"ok": true}, nil
}
