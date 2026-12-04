package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
)

// Workflow authors can address a selected project by its workspace or by a
// saved app thread in that workspace. gh never runs in an unselected folder.
func (g *Gateway) workflowForgeProject(ctx context.Context, project string) (string, error) {
	settings, err := g.workflows.Settings()
	if err != nil {
		return "", err
	}
	if !settings.Enabled {
		return "", automation.ErrWorkflowsOff
	}
	if !filepath.IsAbs(project) {
		current, e := g.sessions.CurrentConversation(ctx, project)
		if e != nil {
			return "", errors.New("unknown workflow project")
		}
		project = current.CWD
	}
	scope, ok := settings.Projects[project]
	if !ok || scope.CWD != project {
		return "", errors.New("no workflow project has been selected at this folder")
	}
	if g.checkout == nil {
		return "", errors.New("this host has no project checkout service")
	}
	return scope.CWD, nil
}

func (g *Gateway) listWorkflowItems(ctx context.Context, op string, data json.RawMessage) (any, error) {
	var q checkout.WorkflowQuery
	if json.Unmarshal(data, &q) != nil || q.Project == "" {
		return nil, errors.New("invalid workflow project query")
	}
	folder, err := g.workflowForgeProject(ctx, q.Project)
	if err != nil {
		return nil, err
	}
	kind := "issue"
	if op == "forge.pullRequests.list" {
		kind = "pr"
	}
	return g.checkout.WorkflowList(ctx, folder, kind, q)
}

// As in T3, a temporarily unavailable tracker does not lose the agent turn.
func (g *Gateway) linkWorkflowIssue(ctx context.Context, thread string, address *checkout.WorkflowIssueAddress) {
	project := address.ProjectID
	if address.Project != "" {
		project = address.Project
	}
	folder, err := g.workflowForgeProject(ctx, project)
	if err == nil {
		link, e := g.checkout.WorkflowIssue(ctx, folder, *address)
		err = e
		if err == nil {
			err = g.sessions.LinkWorkflowIssue(ctx, thread, link)
		}
	}
	if err != nil {
		g.logger.Warn("could not link a workflow agent to its issue", "thread", thread, "error", err)
	}
}
