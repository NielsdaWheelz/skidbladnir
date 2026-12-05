package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

// Both the file viewer and the editor confirm the provider's current checkout and selected Git path.
// Provider history can describe files that no longer exist or belonged to a different workspace.
func (g *Gateway) selectedWorkspaceFile(ctx context.Context, socket string, target api.ReviewTarget, epoch, workspace, worktree, path string) (string, error) {
	pin, err := managedworker.ReviewCompositionTarget(ctx, socket, target.Thread, epoch)
	if err != nil || pin.Workspace != workspace || !validDiffWorkspace(workspace) {
		return "", review.ErrStale
	}
	if worktree == "" {
		return workdir.WorkspaceFile(workspace, path)
	}
	if !validDiffWorkspace(worktree) || path == "." || !filepath.IsLocal(path) {
		return "", review.ErrInvalid
	}
	changed, err := g.checkout.HasCurrentFile(ctx, workspace, worktree, path)
	if err != nil {
		return "", err
	}
	if !changed {
		return "", review.ErrStale
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", workdir.Unavailable
	}
	relative, err := filepath.Rel(root, filepath.Join(worktree, path))
	if err != nil || !filepath.IsLocal(relative) {
		return "", workdir.Unavailable
	}
	return workdir.WorkspaceFile(root, relative)
}

func (g *Gateway) hostEditor() string {
	if g.fleet == nil {
		return ""
	}
	local, _ := g.fleet.Watch()
	return local.Settings.Editor
}

func (g *Gateway) openWorkspaceEditor(ctx context.Context, socket string, input api.ReviewInput, receipt api.ReviewReceipt) (api.ReviewReceipt, error) {
	action := input.Action
	var args struct {
		Workspace string `json:"workspace"`
		Worktree  string `json:"worktree,omitempty"`
		Path      string `json:"path"`
	}
	raw, _ := json.Marshal(action.Arguments)
	decode := json.NewDecoder(bytes.NewReader(raw))
	decode.DisallowUnknownFields()
	if action.TargetID != "" || decode.Decode(&args) != nil || args.Path == "" {
		receipt.State, receipt.Reason = "invalid", "invalid workspace file"
		return g.reviews.FinishInput(receipt)
	}
	path, err := g.selectedWorkspaceFile(ctx, socket, receipt.Target, input.Epoch, args.Workspace, args.Worktree, args.Path)
	current, scopeErr := g.managedActor(ctx, receipt.Target)
	if err != nil || scopeErr != nil || current != socket {
		receipt.State, receipt.Reason = "conflict", "workspace or file changed"
		return g.reviews.FinishInput(receipt)
	}
	pin, err := managedworker.ReviewCompositionTarget(ctx, socket, receipt.Target.Thread, input.Epoch)
	if err != nil || pin.Workspace != args.Workspace {
		receipt.State, receipt.Reason = "conflict", "workspace changed"
		return g.reviews.FinishInput(receipt)
	}
	editor := g.hostEditor()
	if editor == "" {
		receipt.State, receipt.Reason = "refused", "host editor is not configured"
		return g.reviews.FinishInput(receipt)
	}
	// The host owns the configured command. The client supplies a checked positional value.
	command := hostconfig.EditorCommand(editor, args.Workspace, path)
	if err := command.Start(); err != nil {
		receipt.State, receipt.Reason = "failed", "host editor command could not start"
		return g.reviews.FinishInput(receipt)
	}
	receipt.NativeID = "process:" + strconv.Itoa(command.Process.Pid)
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		receipt.State, receipt.Reason = "applied", "host editor command completed"
		if err != nil {
			receipt.State, receipt.Reason = "failed", "host editor command failed"
		}
	case <-time.After(350 * time.Millisecond):
		// A GUI editor may live until its window closes. Preserve custody and report the
		// actual command outcome when available without holding the client request open.
		receipt.State, receipt.Reason = "unknown", "host editor command is still running"
		saved, err := g.reviews.FinishInput(receipt)
		go func() {
			outcome := receipt
			if <-done == nil {
				outcome.State, outcome.Reason = "applied", "host editor command completed"
			} else {
				outcome.State, outcome.Reason = "failed", "host editor command failed"
			}
			_, _ = g.reviews.FinishInput(outcome)
		}()
		return saved, err
	}
	return g.reviews.FinishInput(receipt)
}
