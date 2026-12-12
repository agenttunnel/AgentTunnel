package transport

import (
	"context"
	"errors"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

// registerProjectHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerProjectHandlers(m map[string]handler) {
	addHandler(m, "project.list", d.rpcProjectList)
	addHandler(m, "project.create", d.rpcProjectCreate)
	addHandler(m, "project.delete", d.rpcProjectDelete)
}

func (d *Dispatcher) rpcProjectList(ctx context.Context, req Request) (any, error) {
	return d.projectList(ctx), nil
}

func (d *Dispatcher) rpcProjectCreate(ctx context.Context, req Request) (any, error) {
	var p struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, errors.New("project name is required")
	}
	if d.settings == nil {
		return nil, errors.New("settings are not available")
	}
	project := settings.Project{ID: d.newProjectID(), Name: p.Name, Path: p.Path}
	d.settings.AddProject(project)
	return map[string]any{
		"project":  ProjectView{ID: project.ID, Name: project.Name, Path: project.Path},
		"projects": d.projectList(ctx),
	}, nil
}

func (d *Dispatcher) rpcProjectDelete(ctx context.Context, req Request) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if d.settings == nil {
		return nil, errors.New("settings are not available")
	}
	d.settings.RemoveProject(p.ID)
	return d.projectList(ctx), nil
}
