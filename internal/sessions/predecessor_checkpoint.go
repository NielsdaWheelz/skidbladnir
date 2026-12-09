package sessions

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// The predecessor decoder exists only for an offline format conversion. Its
// provider hints can never enter the current runtime or authorize a launch.
type predecessorLayout struct {
	checkpoint
	Agents map[string]checkpointAgent `json:"agents"`
}
type checkpointAgent struct {
	Provider agentruntime.Provider           `json:"provider"`
	Managed  bool                            `json:"managed,omitempty"`
	Resume   *checkpointResume               `json:"resume,omitempty"`
	Reason   agentruntime.ConversationReason `json:"reason,omitempty"`
}

type checkpointResume struct {
	LaunchID     string                          `json:"launchId,omitempty"`
	Profile      agentruntime.ProfileKey         `json:"profile"`
	AccountScope string                          `json:"accountScope"`
	ID           string                          `json:"id"`
	Source       agentruntime.ConversationSource `json:"source"`

	AdditionalDirectories []string                 `json:"additionalDirectories,omitempty"`
	ClaudeOptions         *checkpointClaudeOptions `json:"claudeOptions,omitempty"`
}

type checkpointClaudeOptions struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

func (m *Manager) readPredecessorLayout() (*predecessorLayout, error) {
	data, err := privatefile.Read(m.recovery.path, maximumCheckpointBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var old predecessorLayout
	var header struct {
		Schema int `json:"schema"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, err
	}
	switch header.Schema {
	case 3:
		if err := strictjson.Decode(data, &old.checkpoint); err != nil {
			return nil, err
		}
	case 2:
		var fields map[string]json.RawMessage
		if err := strictjson.Decode(data, &fields); err != nil {
			return nil, err
		}
		if err := strictjson.Decode(fields["agents"], &old.Agents); err != nil {
			return nil, err
		}
		if old.Agents == nil {
			return nil, errors.New("invalid predecessor agent table")
		}
		delete(fields, "agents")
		layout, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		if err := strictjson.Decode(layout, &old.checkpoint); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("unknown workspace checkpoint schema")
	}
	if old.Attempted || !m.validLayout(old.checkpoint) {
		return nil, errors.New("settle the workspace checkpoint with its original gateway")
	}
	return &old, nil
}

func (manager *Manager) predecessorCheckpoint(retainedNative []RetirementEntry) (*checkpoint, error) {
	// This read is for the installed predecessor's admission check only. Native
	// hints from its checkpoint never become instructions for the new runtime.
	old, err := manager.readPredecessorLayout()
	if err != nil || old == nil {
		return nil, err
	}
	recipe := &old.checkpoint
	if len(old.Agents) == 0 {
		return recipe, nil
	}
	gone, failure := sourceGone(recipe.Source)
	if failure != nil || gone {
		return nil, errors.New("settle the predecessor checkpoint with its original terminal server")
	}
	for pane, agent := range old.Agents {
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

// CheckPredecessorCheckpoint admits surviving native writers under the
// predecessor's existing rules without converting files or taking the gate.
func (manager *Manager) CheckPredecessorCheckpoint(retained []RetirementEntry) error {
	_, err := manager.predecessorCheckpoint(retained)
	return err
}

// CheckRecoveryLayout admits the old layout before the installer fences it.
func (manager *Manager) CheckRecoveryLayout() error {
	_, err := manager.readPredecessorLayout()
	return err
}

// CheckPublishedRecoveryLayout accepts only the current runtime format after
// publication. Missing means there is no previously captured workspace.
func (manager *Manager) CheckPublishedRecoveryLayout() error {
	if _, f := manager.readCheckpoint(); f != nil {
		return fmt.Errorf("published workspace: %s", f.operation)
	}
	return nil
}

// ConvertRecoveryLayout requires the caller's offline workspace writer lock.
// Seal and reread the exact source archive before replacing the layout.
func (manager *Manager) ConvertRecoveryLayout() error {
	old, err := manager.readPredecessorLayout()
	if err != nil || old == nil {
		return err
	}
	if old.Schema == 3 {
		return privatefile.SealAuthority(manager.recovery.path)
	}
	source, err := privatefile.Read(manager.recovery.path, maximumCheckpointBytes)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(source)
	archive := manager.recovery.path + ".predecessor-" + hex.EncodeToString(sum[:])
	if err := privatefile.WriteAuthority(archive, source); err != nil {
		return err
	}
	saved, err := privatefile.Read(archive, maximumCheckpointBytes)
	if err != nil {
		return err
	}
	if !bytes.Equal(saved, source) {
		return errors.New("predecessor workspace archive changed")
	}
	old.Schema = 3
	layout, err := json.Marshal(old.checkpoint)
	if err != nil {
		return err
	}
	if err := privatefile.WriteAuthority(manager.recovery.path, layout); err != nil {
		return err
	}
	reopened, err := privatefile.Read(manager.recovery.path, maximumCheckpointBytes)
	if err != nil {
		return err
	}
	if !bytes.Equal(reopened, layout) {
		return errors.New("converted workspace changed before publication")
	}
	return nil
}
