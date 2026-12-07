package sessions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (manager *Manager) predecessorCheckpoint(retainedNative []RetirementEntry) (*checkpoint, error) {
	// This read is for the installed predecessor's admission check only. Native
	// hints from its checkpoint never become instructions for the new runtime.
	recipe, failure := manager.readCheckpointWith(func(recipe checkpoint) bool { return recipe.Agents != nil })
	if failure != nil || recipe != nil && recipe.Attempted {
		return nil, errors.New("let the original gateway save a valid, settled workspace checkpoint")
	}
	if recipe == nil || len(recipe.Agents) == 0 {
		return recipe, nil
	}
	gone, failure := sourceGone(recipe.Source)
	if failure != nil || gone {
		return nil, errors.New("settle the predecessor checkpoint with its original terminal server")
	}
	for pane, agent := range recipe.Agents {
		hasPane := slices.ContainsFunc(recipe.Windows, func(window tmux.WorkspaceWindow) bool {
			return slices.ContainsFunc(window.Panes, func(value tmux.WorkspacePane) bool { return value.Key == pane })
		})
		if agent.Managed || !hasPane || !slices.ContainsFunc(retainedNative, func(row RetirementEntry) bool {
			if row.Server != recipe.Source.Server || row.PaneID != pane ||
				!row.Native || row.Managed || row.Detached || row.ForegroundUnknown ||
				row.NativeProcess.PID == 0 || row.Provider != agent.Provider.String() {
				return false
			}
			if resume := agent.Resume; resume != nil &&
				(row.Profile != string(resume.Profile) || !api.ValidUUID(resume.ID) || !api.ValidSHA256(resume.AccountScope)) {
				return false
			}
			observed, err := process.ObserveForeground(row.NativeProcess.SessionID)
			return err == nil && observed == row.NativeProcess
		}) {
			return nil, fmt.Errorf("settle predecessor checkpoint pane %s on its original release", pane)
		}
	}
	return recipe, nil
}

// PreparePredecessorCheckpoint runs with the old gateway stopped. The native
// panes are still owned by tmux. Archive the original bytes before removing
// their resume hints from the checkpoint consumed by the replacement gateway.
func (manager *Manager) PreparePredecessorCheckpoint(retainedNative []RetirementEntry) (result error) {
	recipe, err := manager.predecessorCheckpoint(retainedNative)
	if err != nil || recipe == nil {
		return err
	}
	lock, failure := manager.acquireRecoveryLock(true)
	if failure != nil {
		return errors.New("the workspace checkpoint writer is still active")
	}
	defer func() { result = errors.Join(result, lock.Close()) }()
	recipe, err = manager.predecessorCheckpoint(retainedNative)
	if err != nil || recipe == nil {
		return err
	}
	if len(recipe.Agents) == 0 {
		// A previous conversion can have renamed the checkpoint before its
		// directory sync failed. Make the visible recipe durable before publish.
		return privatefile.Sync(manager.recovery.path)
	}
	source, err := privatefile.Read(manager.recovery.path, maximumCheckpointBytes)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(source)
	if err := privatefile.WriteFile(manager.recovery.path+".predecessor-"+hex.EncodeToString(sum[:]), source); err != nil {
		return err
	}
	clear(recipe.Agents)
	if failure := manager.writeCheckpoint(*recipe); failure != nil {
		return errors.New("could not commit the replacement workspace checkpoint")
	}
	return nil
}
