package transport

import (
	"context"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/fileedit"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// registerFileHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerFileHandlers(m map[string]handler) {
	addHandler(m, "files.tree", d.rpcFilesTree)
	addHandler(m, "files.search", d.rpcFilesSearch)
	addHandler(m, "files.read", d.rpcFilesRead)
	addHandler(m, "markdown.read", d.rpcMarkdownRead)
	addHandler(m, "fs.list", d.fileEdit)
	addHandler(m, "fs.read", d.fileEdit)
	addHandler(m, "fs.write", d.fileEdit)
	addHandler(m, "fs.browse", d.rpcFsBrowse)
}

func (d *Dispatcher) rpcFilesTree(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Workdir  string             `json:"workdir"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	wd := p.Workdir
	if wd == "" {
		// A General thread's home folder is too large to walk.
		if d.isGeneral(ctx, p.ThreadID) {
			return map[string]any{"root": d.threadWorkdir(ctx, p.ThreadID), "entries": []files.Entry{}, "status": map[string]gitdiff.StatusCode{}}, nil
		}
		wd = d.threadWorkdir(ctx, p.ThreadID)
	}
	entries, err := files.Tree(ctx, wd)
	if err != nil {
		return nil, err
	}
	status, _ := gitdiff.Status(ctx, wd)
	byPath := make(map[string]gitdiff.StatusCode, len(status))
	for _, s := range status {
		byPath[s.Path] = s.Status
	}
	return map[string]any{"root": wd, "entries": entries, "status": byPath}, nil
}

func (d *Dispatcher) rpcFilesSearch(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Workdir  string             `json:"workdir"`
		Query    string             `json:"query"`
		Limit    int                `json:"limit"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	wd := p.Workdir
	if wd == "" {
		// A General thread's home folder is too large to search.
		if d.isGeneral(ctx, p.ThreadID) {
			return map[string]any{"matches": []files.Match{}}, nil
		}
		wd = d.threadWorkdir(ctx, p.ThreadID)
	}
	matches, err := files.Search(ctx, wd, p.Query, p.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"matches": matches}, nil
}

func (d *Dispatcher) rpcFilesRead(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Workdir  string             `json:"workdir"`
		Path     string             `json:"path"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	wd := p.Workdir
	if wd == "" {
		wd = d.threadWorkdir(ctx, p.ThreadID)
	}
	return files.Read(wd, p.Path)
}

func (d *Dispatcher) rpcMarkdownRead(ctx context.Context, req Request) (any, error) {
	// Takes only a threadId, never a workdir: the viewer reads the thread's
	// own worktree or project and nothing a client names.
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Path     string             `json:"path"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return files.ReadMarkdown(d.threadWorkdir(ctx, p.ThreadID), p.Path)
}

func (d *Dispatcher) rpcFsBrowse(ctx context.Context, req Request) (any, error) {
	var p struct {
		Path   string `json:"path"`
		Hidden bool   `json:"hidden"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return browseDirs(p.Path, p.Hidden)
}

// fileEdit serves the desktop file editor. The root is always the thread's own
// working directory: clients name a path inside it, never a directory. An
// unknown thread fails instead of falling back to the daemon default.
func (d *Dispatcher) fileEdit(ctx context.Context, req Request) (any, error) {
	var p struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		Path     string             `json:"path"`
		Text     string             `json:"text"`
		Hash     string             `json:"hash"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	root, err := d.threadRoot(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	switch req.Method {
	case "fs.list":
		return fileedit.List(root, p.Path)
	case "fs.read":
		return fileedit.Read(root, p.Path)
	default:
		return fileedit.Write(root, p.Path, p.Text, p.Hash)
	}
}
