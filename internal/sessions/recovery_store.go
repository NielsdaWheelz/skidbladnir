package sessions

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

const maximumCheckpointBytes = 8 << 20

// CheckDrainedCheckpoint reads the same recipe recovery admits. The installer
// separately proves native absence or the exact empty lifetime immediately
// before stopping it. An empty file never proves a saved source process is gone.
func CheckDrainedCheckpoint(path string, machine machine.Handle, home string, observed tmuxclient.ServerObservation, present bool) error {
	if present && observed.SessionCount != 0 {
		return errors.New("tmux sessions remain; finish work, close sessions and pause new session creation")
	}
	directory, err := workdir.New(home, "")
	if err != nil {
		return err
	}
	manager := &Manager{workdir: directory, recovery: workspaceRecovery{path: path, machine: machine}}
	recipe, failure := manager.readCheckpoint()
	if failure != nil {
		return errors.New("workspace checkpoint is unreadable; repair it using the current installation")
	}
	if recipe == nil {
		return nil
	}
	if len(recipe.Sessions) != 0 {
		return errors.New("workspace checkpoint still contains tmux sessions; let the current gateway save the drained workspace")
	}
	gone, failure := sourceGone(recipe.Source)
	if failure != nil {
		return errors.New("workspace checkpoint source cannot be inspected; repair it using the current installation")
	}
	if !gone && (!present || observed.Identity != recipe.Source.Server) {
		return errors.New("workspace checkpoint source is still running without the inspected empty tmux server")
	}
	return nil
}

type checkpoint struct {
	Schema    int                           `json:"schema"`
	Machine   string                        `json:"machine"`
	SavedAt   time.Time                     `json:"savedAt"`
	Source    checkpointSource              `json:"source"`
	Attempted bool                          `json:"attempted"`
	Sessions  []tmuxclient.WorkspaceSession `json:"sessions"`
	Windows   []tmuxclient.WorkspaceWindow  `json:"windows"`
	Agents    map[string]checkpointAgent    `json:"agents"`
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

// Older schema-2 checkpoints stored the writer generation only with Claude's options.
func (target checkpointResume) writerGeneration() string {
	if target.LaunchID == "" && target.ClaudeOptions != nil {
		return target.ClaudeOptions.LegacyLaunchID
	}
	return target.LaunchID
}

type checkpointClaudeOptions struct {
	LegacyLaunchID string `json:"launchId,omitempty"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
}

func (options checkpointClaudeOptions) valid() bool {
	return validLaunchOption(options.Model, 255) && validLaunchOption(options.Effort, 64)
}

type checkpointSource struct {
	BootID               string                    `json:"bootId"`
	ProcessStartIdentity string                    `json:"processStartIdentity"`
	Server               tmuxclient.ServerIdentity `json:"server"`
}

func (recipe checkpoint) workspace() tmuxclient.Workspace {
	return tmuxclient.Workspace{Sessions: recipe.Sessions, Windows: recipe.Windows}
}

func (manager *Manager) acquireRecoveryLock(readOnly bool) (*os.File, *recoveryFailure) {
	directory := filepath.Dir(manager.recovery.path)
	path := filepath.Join(directory, "workspace.lock")
	var lock *os.File
	var err error
	if readOnly {
		lock, err = privatefile.Open(path)
	} else {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return nil, osFailure(api.RecoveryPhaseOwnership, "mkdir", err, api.RecoveryCauseIO)
		}
		if err := os.Chmod(directory, 0700); err != nil {
			return nil, osFailure(api.RecoveryPhaseOwnership, "chmod", err, api.RecoveryCauseIO)
		}
		lock, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	}
	if err != nil {
		return nil, osFailure(api.RecoveryPhaseOwnership, "open", err, api.RecoveryCauseIO)
	}
	if !readOnly {
		if err := lock.Chmod(0600); err != nil {
			_ = lock.Close() // justify-ignore-error: ownership was not acquired; that failure is authoritative.
			return nil, osFailure(api.RecoveryPhaseOwnership, "chmod", err, api.RecoveryCauseIO)
		}
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close() // justify-ignore-error: ownership was not acquired; that failure is authoritative.
		failure := osFailure(api.RecoveryPhaseOwnership, "lock", err, api.RecoveryCauseIO)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			failure.cause = api.RecoveryCauseBusy
		}
		return nil, failure
	}
	return lock, nil
}

// validSavedAt admits a non-zero instant inside the four-digit UTC years Go's
// RFC3339 JSON encoder writes, so the inventory can always publish it.
func validSavedAt(value time.Time) bool {
	if value.IsZero() {
		return false
	}
	_, err := value.UTC().MarshalJSON()
	return err == nil
}

// readCheckpoint admits the checkpoint file once; no file is a nil recipe. It
// refuses what restore could not rebuild and verify. A malformed boot or start
// identity is only compared and reads as a gone source; the restore preflight
// checks that each cwd exists and is canonical.
func (manager *Manager) readCheckpoint() (*checkpoint, *recoveryFailure) {
	file, err := os.Open(manager.recovery.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, osFailure(api.RecoveryPhaseCheckpointRead, "open", err, api.RecoveryCauseIO)
	}
	encoded, readErr := io.ReadAll(io.LimitReader(file, maximumCheckpointBytes+1))
	closeErr := file.Close()
	if readErr != nil {
		return nil, osFailure(api.RecoveryPhaseCheckpointRead, "read", readErr, api.RecoveryCauseIO)
	}
	if closeErr != nil {
		return nil, osFailure(api.RecoveryPhaseCheckpointRead, "close", closeErr, api.RecoveryCauseIO)
	}
	invalid := &recoveryFailure{phase: api.RecoveryPhaseCheckpointRead, cause: api.RecoveryCauseInvalid, operation: "validate"}
	if len(encoded) > maximumCheckpointBytes {
		invalid.cause = api.RecoveryCauseLimit
		return nil, invalid
	}
	var recipe checkpoint
	if strictjson.Decode(encoded, &recipe) != nil || recipe.Schema != 2 ||
		recipe.Machine != manager.recovery.machine.String() || !validSavedAt(recipe.SavedAt) || !validCheckpointAgents(recipe) {
		return nil, invalid
	}
	// sourceGone reads the pid as a number, so only the canonical grammar keeps
	// it naming the saved process.
	source, err := tmuxclient.ParseServerIdentity(recipe.Source.Server.Epoch, recipe.Source.Server.PID, recipe.Source.Server.StartTime)
	marker, markerErr := privatefile.Read(manager.branchFormatFile(), 2)
	if err != nil || source.Epoch == "" || markerErr != nil || string(marker) != "2\n" ||
		tmuxclient.ValidateWorkspace(recipe.workspace()) != nil || !manager.restorable(recipe.workspace()) {
		return nil, invalid
	}
	return &recipe, nil
}

func validCheckpointAgents(recipe checkpoint) bool {
	if recipe.Agents == nil {
		return false
	}
	panes := make(map[string]bool)
	for _, window := range recipe.Windows {
		for _, pane := range window.Panes {
			panes[pane.Key] = true
		}
	}
	profileKey := regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	for key, agent := range recipe.Agents {
		if !panes[key] || !agent.Managed || (agent.Provider != agentruntime.ProviderCodex && agent.Provider != agentruntime.ProviderClaude) {
			return false
		}
		if target := agent.Resume; target != nil {
			if agent.Reason != "" || !profileKey.MatchString(string(target.Profile)) || !api.ValidSHA256(target.AccountScope) {
				return false
			}
			if target.Source != agentruntime.ConversationWorkerThread || !api.ValidAgentThread(target.ID) ||
				!validAdditionalDirectories(target.AdditionalDirectories) ||
				target.LaunchID != "" && !api.ValidUUID(target.LaunchID) {
				return false
			}
			if options := target.ClaudeOptions; options != nil && (agent.Provider != agentruntime.ProviderClaude ||
				!options.valid() || !api.ValidUUID(target.writerGeneration()) ||
				options.LegacyLaunchID != "" && options.LegacyLaunchID != target.writerGeneration()) {
				return false
			}
		} else {
			switch agent.Reason {
			case agentruntime.ConversationProfileUnavailable, agentruntime.ConversationMetadataUnavailable, agentruntime.ConversationObservationChanged:
			default:
				return false
			}
		}
	}
	return true
}

// writeCheckpoint returns success only after the replacement is durable. The
// caller retains its last acknowledged fact when replacement is uncertain.
func (manager *Manager) writeCheckpoint(recipe checkpoint) *recoveryFailure {
	encoded, err := json.Marshal(recipe)
	if err != nil {
		return &recoveryFailure{phase: api.RecoveryPhaseCheckpointWrite, cause: api.RecoveryCauseIO, operation: "write"}
	}
	if len(encoded) > maximumCheckpointBytes {
		return &recoveryFailure{phase: api.RecoveryPhaseCheckpointWrite, cause: api.RecoveryCauseLimit, operation: "write"}
	}
	if err := privatefile.WriteFile(manager.recovery.path, encoded); err != nil {
		return osFailure(api.RecoveryPhaseCheckpointWrite, "write", err, api.RecoveryCauseIO)
	}
	return nil
}
