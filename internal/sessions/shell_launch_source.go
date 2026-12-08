package sessions

import (
	"context"
	"errors"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (m *Manager) RunMemoryEditor(ctx context.Context, incarnation api.StoreIncarnation, binding api.OwnedBinding, cwd, editor, path string, confirm func() error) error {
	if editor == "" || !validWorkspacePath(path) {
		return errors.New("invalid editor selection")
	}
	command := "/bin/sh -c " + quoteLaunchArgument(editor) + " sh " + quoteLaunchArgument(path)
	return m.RunReviewedShell(ctx, incarnation, binding, cwd, command, confirm)
}

// shellLaunchSource is captured under the create queue. The new shell uses
// this local directory and group only if tmux still has the same outer pane.
func (m *Manager) shellLaunchSource(ctx context.Context, source api.LiveTarget, expected tmux.ServerIdentity) (tmux.LaunchSource, tmux.InventoryRow, error) {
	var selected tmux.LaunchSource
	target, ok := source.BindingTarget()
	if !ok {
		return selected, tmux.InventoryRow{}, ErrTerminalTargetChanged
	}
	server, row, err := m.resolve(ctx, target.TmuxID, target.IdentityToken)
	if err != nil {
		return selected, row, err
	}
	if server != expected {
		return selected, row, ErrTerminalTargetChanged
	}
	pane := tmux.PaneTarget{Server: server, SessionID: target.TmuxID, PaneID: target.PaneID, Root: target.Root, ProcessID: row.PanePID}
	switch binding := source.Binding.(type) {
	case api.OwnedBinding:
		owner, err := m.tmux.ReadRawPane(ctx, server, pane.SessionID, pane.PaneID, binding.Generation)
		if err != nil {
			return selected, row, err
		}
		root, err := processinfo.Observe(processinfo.PID(owner.OuterPID))
		if err != nil {
			return selected, row, err
		}
		pane.ProcessID = owner.OuterPID
		pane.Root = strconv.Itoa(owner.OuterPID) + "." + string(root.StartIdentity)
		selected, err = m.tmux.PinLaunchSource(ctx, pane)
		if err != nil {
			return selected, row, err
		}
		// A reused PID sampled after the first read cannot adopt a successor
		// raw terminal. Its immutable generation must still own the outer pane.
		current, err := m.tmux.ReadRawPane(ctx, server, pane.SessionID, pane.PaneID, binding.Generation)
		if err != nil {
			return selected, row, err
		}
		if current.OuterPID != pane.ProcessID {
			return selected, row, ErrTerminalTargetChanged
		}
		row.CWD, row.PanePID = current.CWD, current.ShellPID
	case api.ImportedBinding:
		if row.PaneID != pane.PaneID {
			return selected, row, ErrTerminalTargetChanged
		}
		selected, err = m.tmux.PinLaunchSource(ctx, pane)
		if err != nil {
			return selected, row, err
		}
	default:
		return selected, row, ErrTerminalTargetChanged
	}
	return selected, row, requireLocalShellSource(row)
}
