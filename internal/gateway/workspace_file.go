package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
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

// The native dialog owns the source list. This host also needs an ordinary
// terminal to offer opening a source; the managed conversation may be headless.
func (g *Gateway) memoryEditorActions(ctx context.Context, actions []api.ReviewAvailableAction) ([]api.ReviewAvailableAction, bool) {
	isEditor := func(a api.ReviewAvailableAction) bool { return a.Operation == "claude.memory.open" }
	if !slices.ContainsFunc(actions, isEditor) {
		return actions, false
	}
	if g.sessions.TerminalAvailable(ctx) {
		return actions, true
	}
	return slices.DeleteFunc(actions, isEditor), false
}

// Only a live Claude memory dialog can name a source outside its working directory.
func (g *Gateway) openClaudeMemoryEditor(ctx context.Context, socket string, input api.ReviewInput, receipt api.ReviewReceipt) (api.ReviewReceipt, error) {
	target := receipt.Target
	action := input.Action
	if target.Foreground.Provider != "Claude" || action == nil || action.TargetID != target.Thread {
		receipt.State, receipt.Reason = "conflict", "the selected Claude visit changed"
		return g.reviews.FinishInput(receipt)
	}
	if !g.sessions.TerminalAvailable(ctx) {
		receipt.State, receipt.Reason = "refused", "the host editor needs an available ordinary terminal"
		return g.reviews.FinishInput(receipt)
	}
	selection := managedworker.Request{Operation: "inspect",
		Op: "claude-memory-source", SessionProtocol: api.ManagedSessionProtocol, Thread: target.Thread, Epoch: input.Epoch,
		Account: target.Account, TargetID: action.TargetID, Arguments: action.Arguments,
	}
	source, err := managedworker.Call(ctx, socket, selection)
	if err != nil {
		receipt.State, receipt.Reason = "refused", "the worker did not confirm the selected memory source"
		return g.reviews.FinishInput(receipt)
	}
	if source.State != "ready" || source.Thread != target.Thread || source.Epoch != input.Epoch || !api.ValidUUID(source.NativeID) ||
		source.ClaudeMemorySource == nil || !filepath.IsAbs(source.ClaudeMemorySource.Path) || !validDiffWorkspace(source.Workspace) {
		receipt.State, receipt.Reason = "conflict", "inspect the current memory sources again"
		return g.reviews.FinishInput(receipt)
	}
	receipt.NativeID = source.NativeID
	editor := g.hostEditor()
	if editor == "" {
		// Like the host editor setting, VISUAL and EDITOR are operator-owned commands.
		program := os.Getenv("VISUAL")
		if program == "" {
			program = os.Getenv("EDITOR")
		}
		if program == "" {
			program = "vi"
		}
		editor = program + ` "$1"`
	}
	confirm := func(effect context.Context, prepare bool) error {
		current, err := g.managedActor(effect, target)
		if err != nil || current != socket {
			return review.ErrStale
		}
		check := selection
		if prepare {
			check.Operation = "prepare"
		}
		checked, err := managedworker.Call(effect, socket, check)
		if err != nil {
			return err
		}
		if checked.State != "ready" || checked.Thread != target.Thread || checked.Epoch != input.Epoch ||
			!api.ValidUUID(checked.NativeID) || checked.Workspace != source.Workspace || checked.ClaudeMemorySource == nil || checked.ClaudeMemorySource.Path != source.ClaudeMemorySource.Path {
			return review.ErrStale
		}
		if prepare {
			receipt.NativeID = checked.NativeID
			source.ClaudeMemorySource.Created = source.ClaudeMemorySource.Created || checked.ClaudeMemorySource.Created
		}
		return nil
	}
	key, err := g.launches.BackgroundKey(ctx, api.WorkflowID("claude memory editor", receipt.ActionID))
	if err != nil || key.Incarnation != g.lifecycle.Incarnation() {
		receipt.State, receipt.Reason = "unknown", "the original editor launch authority is unavailable"
		return g.reviews.FinishInput(receipt)
	}
	birth, err := g.launches.OpenBackgroundCommandShell(ctx, key, source.Workspace, func(effect context.Context) error {
		if err := confirm(effect, false); errors.Is(err, review.ErrStale) {
			return lifecycle.ErrShellOfferChanged
		} else {
			return err
		}
	})
	if errors.Is(err, lifecycle.ErrShellOfferChanged) || birth.Phase == api.LaunchRefused {
		receipt.State, receipt.Reason = "conflict", "the verified memory source or editor terminal changed"
		return g.reviews.FinishInput(receipt)
	}
	if err != nil || birth.Target == nil {
		receipt.State, receipt.Reason = "unknown", "editor terminal unconfirmed · check the original launch "+key.String()
		return g.reviews.FinishInput(receipt)
	}
	if target, ok := birth.Target.Binding.(api.OwnedBinding); ok {
		err = g.sessions.RunMemoryEditor(ctx, key.Incarnation, target, source.Workspace, editor, source.ClaudeMemorySource.Path, func() error { return confirm(ctx, true) })
		if err == nil {
			receipt.State, receipt.Reason = "applied", "editor command sent to the confirmed terminal"
		} else {
			receipt.State, receipt.Reason = "unknown", "editor terminal opened · command dispatch could not be confirmed"
		}
	}
	if source.ClaudeMemorySource.Created {
		receipt.Reason += " · memory source created"
	}
	return g.reviews.FinishInput(receipt)
}
