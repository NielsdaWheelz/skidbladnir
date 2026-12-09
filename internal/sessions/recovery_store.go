package sessions

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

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
}

type checkpointSource = RecoverySource

type RecoverySource struct {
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

// A layout checkpoint contains no provider identity or executable startup.
func (manager *Manager) readCheckpoint() (*checkpoint, *recoveryFailure) {
	data, err := privatefile.Read(manager.recovery.path, maximumCheckpointBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, osFailure(api.RecoveryPhaseCheckpointRead, "read", err, api.RecoveryCauseIO)
	}
	var c checkpoint
	if strictjson.Decode(data, &c) != nil || c.Schema != 3 || !manager.validLayout(c) {
		return nil, &recoveryFailure{phase: api.RecoveryPhaseCheckpointRead, cause: api.RecoveryCauseInvalid, operation: "validate"}
	}
	return &c, nil
}

func (manager *Manager) validLayout(c checkpoint) bool {
	return c.Machine == manager.recovery.machine.String() && validSavedAt(c.SavedAt) && c.Source.Valid() &&
		tmuxclient.ValidateWorkspace(c.workspace()) == nil && manager.restorable(c.workspace())
}

func (s RecoverySource) Valid() bool {
	_, err := tmuxclient.ParseServerIdentity(s.Server.Epoch, s.Server.PID, s.Server.StartTime)
	start, startErr := strconv.ParseUint(s.ProcessStartIdentity, 10, 64)
	return err == nil && s.Server.Epoch != "" && api.ValidUUID(strings.ToLower(s.BootID)) &&
		startErr == nil && start > 0 && strconv.FormatUint(start, 10) == s.ProcessStartIdentity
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
		// The rename may have happened. The prior layout is no longer a readiness proof.
		manager.recovery.publishCoverage(nil)
		return osFailure(api.RecoveryPhaseCheckpointWrite, "write", err, api.RecoveryCauseIO)
	}
	return nil
}
