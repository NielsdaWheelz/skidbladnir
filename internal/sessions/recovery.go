package sessions

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/catalog"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

// RecoveryTimeout bounds one recovery preflight, durable claim and reconstruction.
const RecoveryTimeout = 30 * time.Second

// RecoveryChange carries only content-free evidence; the observer must not reenter Manager.
type RecoveryChange struct {
	At              time.Time
	Recovery        api.Recovery
	Operation       string
	Errno           syscall.Errno
	Protocol        *tmuxclient.ProtocolError
	DispatchUnknown bool
}

// recoveryFailure carries one failed step's wire classification and content-free evidence.
type recoveryFailure struct {
	phase           api.RecoveryPhase
	cause           api.RecoveryCause
	operation       string
	errno           syscall.Errno
	protocol        *tmuxclient.ProtocolError
	dispatchUnknown bool
}

// osFailure classifies by errno: EACCES/EPERM permission; ENOSPC/EDQUOT
// no_space where the phase admits it, else io; any other errno io. An error
// without errno takes fallback.
func osFailure(phase api.RecoveryPhase, operation string, err error, fallback api.RecoveryCause) *recoveryFailure {
	failure := &recoveryFailure{phase: phase, cause: fallback, operation: operation}
	if errors.As(err, &failure.errno) {
		failure.cause = api.RecoveryCauseIO
		switch failure.errno {
		case syscall.EACCES, syscall.EPERM:
			failure.cause = api.RecoveryCausePermission
		case syscall.ENOSPC, syscall.EDQUOT:
			if phase == api.RecoveryPhaseOwnership || phase == api.RecoveryPhaseCheckpointWrite || phase == api.RecoveryPhaseRestore {
				failure.cause = api.RecoveryCauseNoSpace
			}
		}
	}
	return failure
}

// tmuxFailure classifies a tmux client failure in the source, capture or
// restore phase. tmux's typed evidence names the cause; a lifetime
// contradiction during capture is a source failure. An errno is an OS failure.
// Otherwise an expired budget is timeout and anything else leaves tmux
// unavailable. Positive evidence outranks the deadline.
func tmuxFailure(ctx context.Context, phase api.RecoveryPhase, operation string, err error) *recoveryFailure {
	var errno syscall.Errno
	errors.As(err, &errno)
	failure := &recoveryFailure{phase: phase, cause: api.RecoveryCauseUnavailable, operation: operation, errno: errno}
	switch {
	case errors.Is(err, tmuxclient.WorkspaceSourceChanged):
		failure.cause = api.RecoveryCauseChanged
		if phase == api.RecoveryPhaseCapture {
			failure.phase = api.RecoveryPhaseSource
		}
	case errors.Is(err, tmuxclient.WorkspaceTopologyChanged):
		failure.cause = api.RecoveryCauseChanged
	case errors.Is(err, tmuxclient.WorkspaceUnsupported), errors.Is(err, tmuxclient.WorkspaceProtocolInvalid):
		failure.cause = api.RecoveryCauseInvalid
	case errors.Is(err, tmuxclient.WorkspaceLimit):
		failure.cause = api.RecoveryCauseLimit
	case errno != 0:
		failure = osFailure(phase, operation, err, api.RecoveryCauseIO)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		failure.cause = api.RecoveryCauseTimeout
	}
	errors.As(err, &failure.protocol)
	failure.dispatchUnknown = errors.Is(err, tmuxclient.ErrDispatchUnknown)
	return failure
}

type workspaceRecovery struct {
	lifecycle      LifecycleWorkspaceRecovery
	checkpointWake chan tmuxclient.ServerIdentity
	path           string
	machine        machine.Handle
	owner          context.Context
	lock           *os.File
	recipe         *checkpoint
	fact           api.Recovery
	observe        func(RecoveryChange)
	lastChange     RecoveryChange
}

// StartRecovery takes the checkpoint lock, reads the checkpoint and runs the
// first reconcile before returning. Call it once, after listening and before
// serving requests; call the returned cleanup once to cancel and join recovery
// before releasing this process's writer lock.
func (manager *Manager) StartRecovery(parent context.Context, observe func(RecoveryChange)) (func() error, error) {
	ctx, cancel := context.WithCancel(parent)
	if err := manager.acquire(ctx); err != nil {
		cancel()
		return func() error { return nil }, nil
	}
	manager.recovery.owner = ctx
	manager.recovery.checkpointWake = make(chan tmuxclient.ServerIdentity, 1)
	manager.recovery.observe = observe
	lock, failure := manager.acquireRecoveryLock(false)
	if failure == nil {
		manager.recovery.lock = lock
	}
	if failure == nil && manager.recovery.lifecycle == nil {
		if err := manager.ensureBranchFormat(ctx); err != nil {
			if errors.Is(err, errBranchUpgrade) {
				cancel()
				manager.recovery.lock = nil
				err = errors.Join(err, lock.Close())
				manager.release()
				return nil, err
			}
			failure = osFailure(api.RecoveryPhaseOwnership, "branch_cutover", err, api.RecoveryCauseIO)
		}
	}
	if failure == nil {
		var recipe *checkpoint
		recipe, failure = manager.readCheckpoint()
		if recipe != nil {
			manager.recovery.recipe = recipe
			savedAt := recipe.SavedAt.UTC() // the wire instant is UTC whatever offset the file spelled
			manager.recovery.fact.SavedAt = &savedAt
		}
		if failure == nil && manager.recovery.lifecycle == nil {
			failure = manager.confirmBranchStore()
		}
	}
	if failure != nil {
		manager.failRecovery(failure, api.RecoveryBroken)
	}
	manager.release()
	if failure == nil {
		manager.reconcileRecovery(ctx, nil)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		// justify-polling: capture native tmux changes without connected clients
		// every 30 seconds; gateway cancellation stops work, and a broken
		// recovery reconciles nothing.
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				manager.reconcileRecovery(ctx, nil)
			case expected := <-manager.recovery.checkpointWake:
				manager.reconcileRecovery(ctx, &expected)
			}
		}
	}()
	return func() error {
		cancel()
		<-done
		if lock == nil {
			return nil
		}
		// A mutation checkpoint may still be writing; the cancelled owner stops
		// later ones. A background context never fails acquire.
		manager.acquire(context.Background())
		defer manager.release()
		if lock.Close() != nil {
			return errors.New("workspace recovery ownership could not be released")
		}
		return nil
	}, nil
}

// Confirm the visible store after any previous gateway's last replacement,
// before removing a stage left just after v0.34.0 committed its format marker.
func (manager *Manager) confirmBranchStore() *recoveryFailure {
	path := manager.branchFile()
	if _, err := manager.readBranchStore(); err != nil {
		return osFailure(api.RecoveryPhaseOwnership, "branch_cutover", err, api.RecoveryCauseIO)
	}
	manager.branchDirty = true
	if err := manager.syncBranches(); err != nil {
		return osFailure(api.RecoveryPhaseOwnership, "branch_durability", err, api.RecoveryCauseIO)
	}
	stage := path + ".cutover"
	if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := privatefile.Remove(stage); err != nil {
		return osFailure(api.RecoveryPhaseOwnership, "branch_cutover", err, api.RecoveryCauseIO)
	}
	return nil
}

func (manager *Manager) publishRecovery(fact api.Recovery, failure *recoveryFailure) {
	previous := manager.recovery.lastChange
	change := RecoveryChange{At: time.Now().UTC(), Recovery: fact}
	if failure != nil {
		change.Operation, change.Errno = failure.operation, failure.errno
		change.Protocol, change.DispatchUnknown = failure.protocol, failure.dispatchUnknown
	}
	manager.recovery.fact = fact
	changed := previous.Recovery.State != fact.State || previous.Operation != change.Operation || previous.Errno != change.Errno || previous.DispatchUnknown != change.DispatchUnknown || (previous.Protocol == nil) != (change.Protocol == nil)
	if previous.Protocol != nil && change.Protocol != nil {
		changed = changed || *previous.Protocol != *change.Protocol
	}
	if previous.Recovery.Failure != nil && fact.Failure != nil {
		changed = changed || previous.Recovery.Failure.Phase != fact.Failure.Phase || previous.Recovery.Failure.Cause != fact.Failure.Cause
	}
	manager.recovery.lastChange = change
	if changed && !(previous.Recovery.State == "" && fact.State == api.RecoveryTracking) {
		manager.recovery.observe(change)
	}
}

// The lifecycle callsite chooses whether a failed step delays saving or fences recovery.
func (manager *Manager) failRecovery(failure *recoveryFailure, state api.RecoveryState) {
	if manager.recovery.owner.Err() != nil {
		return
	}
	manager.publishRecovery(api.Recovery{State: state, SavedAt: manager.recovery.fact.SavedAt, Failure: &api.RecoveryFailure{At: time.Now().UTC(), Phase: failure.phase, Cause: failure.cause}}, failure)
}

// Release the mutation gate on every return. Only a confirmed effect supplies
// its server for a checkpoint, whose outcome is independent of the mutation.
func (manager *Manager) finishMutation(mutation context.Context, confirmed *tmuxclient.ServerIdentity) {
	manager.release()
	if confirmed.Epoch == "" {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	if original, ok := mutation.Deadline(); ok && original.Before(deadline) {
		deadline = original
	}
	ctx, cancel := context.WithDeadline(manager.recovery.owner, deadline)
	defer cancel()
	manager.reconcileRecovery(ctx, confirmed)
}

// A lifecycle birth has its own durable dispatch and exact tmux witness.
// Schedule the latest confirmed lifetime on the recovery owner's joined loop.
// The mutation gate serializes producers, so replacing a pending request never
// blocks. The same lifetime captures all earlier changes when it runs.
func (manager *Manager) finishLaunchMutation(ctx context.Context, confirmed *tmuxclient.ServerIdentity, permit *LifecycleLaunchPermit) {
	if permit == nil {
		manager.finishMutation(ctx, confirmed)
		return
	}
	if wake := manager.recovery.checkpointWake; confirmed.Epoch != "" && wake != nil {
		select {
		case <-wake:
		default:
		}
		wake <- *confirmed
	}
	manager.release()
}

// Periodic reconciliation may restore a lost workspace. A confirmed mutation
// may only checkpoint its expected server. The gate stays held from admission
// through the opening snapshot, then releases for provider metadata.
func (manager *Manager) reconcileRecovery(parent context.Context, expected *tmuxclient.ServerIdentity) {
	if manager.acquire(parent) != nil {
		return
	}
	locked := true
	defer func() {
		if locked {
			manager.release()
		}
	}()
	if manager.recovery.lock == nil || manager.recovery.fact.State == api.RecoveryBroken || manager.recovery.owner.Err() != nil {
		return
	}
	if resumed, err := manager.resumeWorkspaceCommit(parent); err != nil {
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: api.RecoveryCauseUnavailable, operation: "lifecycle_finish: " + err.Error()}, api.RecoveryDelayed)
		return
	} else if resumed {
		return
	}
	recipe := manager.recovery.recipe
	if recipe != nil && recipe.Attempted {
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseCheckpointRead, cause: api.RecoveryCauseAlreadyAttempted, operation: "validate"}, api.RecoveryBroken)
		return
	}
	restore, cancelRestore := context.WithTimeout(parent, RecoveryTimeout)
	defer cancelRestore()
	// An ordinary save gets 10 seconds, so a hung tmux holds the lock briefly.
	ctx, cancel := context.WithTimeout(restore, 10*time.Second)
	defer cancel()
	gone := true
	if recipe != nil {
		var failure *recoveryFailure
		gone, failure = sourceGone(recipe.Source)
		if failure != nil {
			manager.failRecovery(failure, api.RecoveryDelayed)
			return
		}
	}
	server, present, err := manager.tmux.InspectServer(ctx)
	if err != nil {
		manager.failRecovery(tmuxFailure(ctx, api.RecoveryPhaseSource, "server_inspect", err), api.RecoveryDelayed)
		return
	}
	restoreNeeded := recipe != nil && gone && len(recipe.Sessions) != 0
	switch {
	case present && recipe != nil && !gone && server.Identity != recipe.Source.Server,
		present && expected != nil && restoreNeeded:
		// A different live source is a contradiction. A mutation cannot replace
		// a nonempty recipe even after the original source is proved gone.
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseSource, cause: api.RecoveryCauseChanged, operation: "server_identity"}, api.RecoveryBroken)
		return
	case expected != nil && (!present || server.Identity != *expected):
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseSource, cause: api.RecoveryCauseChanged, operation: "server_inspect"}, api.RecoveryDelayed)
		return
	case !gone && !present:
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseSource, cause: api.RecoveryCauseUnavailable, operation: "server_inspect"}, api.RecoveryDelayed)
		return
	}
	if failure := manager.recoveryManagement(ctx, server, present); failure != nil {
		manager.failRecovery(failure, managementFailureState(failure))
		return
	}
	if err := manager.sweepPaneWindows(ctx, server.Identity); err != nil {
		manager.failRecovery(osFailure(api.RecoveryPhaseCapture, "retained_window_cleanup", err, api.RecoveryCauseIO), api.RecoveryDelayed)
		return
	}
	if restoreNeeded {
		manager.restoreCheckpoint(restore, recipe, server, present)
		return
	}
	settings := manager.settings.Load()
	admitted, ids, failure := manager.prepareCheckpoint(ctx, server.Identity)
	if failure != nil {
		manager.failRecovery(failure, api.RecoveryDelayed)
		return
	}
	saved, failure := manager.captureCheckpoint(ctx, admitted, ids)
	if failure != nil {
		manager.failRecovery(failure, api.RecoveryDelayed)
		return
	}
	if recipe != nil && recipe.Source != saved.Source && (len(recipe.Sessions) != 0 || !gone) {
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseSource, cause: api.RecoveryCauseChanged, operation: "server_identity"}, api.RecoveryBroken)
		return
	}
	observations := manager.observeRecoveryAgents(ctx, saved.workspace(), settings)
	fresh := saved
	var results map[string]workerResume
	var current map[string]recoveryAgentObservation
	// Only provider reads cross an unlocked window and need a fresh bracket.
	if len(observations) != 0 {
		manager.release()
		locked = false
		discovery, cancel := context.WithTimeout(ctx, 2*time.Second)
		results = discoverRecoveryConversations(discovery, observations)
		cancel()
		if manager.acquire(ctx) != nil {
			return
		}
		locked = true
		if manager.recovery.recipe != recipe || manager.recovery.fact.State == api.RecoveryBroken || manager.recovery.owner.Err() != nil {
			return
		}
		if manager.settings.Load() != settings {
			manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseCapture, cause: api.RecoveryCauseChanged, operation: "capture"}, api.RecoveryDelayed)
			return
		}
		fresh, failure = manager.captureCheckpoint(ctx, saved.Source.Server, ids)
		if failure != nil {
			manager.failRecovery(failure, api.RecoveryDelayed)
			return
		}
		if fresh.Source != saved.Source || !saved.workspace().SameTopology(fresh.workspace()) {
			manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseCapture, cause: api.RecoveryCauseChanged, operation: "capture"}, api.RecoveryDelayed)
			return
		}
		current = manager.observeRecoveryAgents(ctx, fresh.workspace(), settings)
	}
	for key, observation := range observations {
		agent := checkpointAgent{Provider: observation.provider, Managed: true, Reason: observation.reason}
		after, found := current[key]
		resume, resolved := results[key]
		switch {
		case !found || after.reason == agentruntime.ConversationObservationChanged || observation.pane.PID != after.pane.PID || observation.pane.CWD != after.pane.CWD || observation.foreground != after.foreground || observation.profile != after.profile || observation.scope != after.scope || !maps.Equal(observation.environment, after.environment):
			agent.Reason = agentruntime.ConversationObservationChanged
		case agent.Reason != "":
		case !resolved || !validAdditionalDirectories(resume.additionalDirectories):
			agent.Reason = agentruntime.ConversationMetadataUnavailable
		default:
			held, verified := manager.checkpointWriter(ctx, fresh.Source, after, resume)
			if !verified {
				agent.Reason = agentruntime.ConversationObservationChanged
				break
			}
			agent.Resume = &checkpointResume{
				LaunchID: held.LaunchID, Profile: observation.profile, AccountScope: observation.scope, ID: resume.thread,
				Source: agentruntime.ConversationWorkerThread, AdditionalDirectories: resume.additionalDirectories,
			}
			if agent.Provider == agentruntime.ProviderClaude {
				agent.Resume.ClaudeOptions = manager.checkpointClaudeOptions(after, held, resume)
			}
		}
		fresh.Agents[key] = agent
	}
	for key, observation := range current {
		if _, found := observations[key]; !found {
			fresh.Agents[key] = checkpointAgent{Provider: observation.provider, Managed: true, Reason: agentruntime.ConversationObservationChanged}
		}
	}
	if recipe != nil && recipe.Source == fresh.Source {
		// A failed multi-pane installation can reopen the original gateway
		// after some workers already retired. Keep their proven targets for
		// the original, still-idle panes until replacement or explicit close.
		settled := manager.settledRetirements(recipe)
		for _, window := range fresh.Windows {
			for _, pane := range window.Panes {
				if _, ok := settled[pane.Key]; !ok {
					continue
				}
				fg, e := processinfo.ObserveForeground(processinfo.PID(pane.PID))
				if e == nil && processinfo.InteractiveRootShell(processinfo.PID(pane.PID), fg, settings.shellPath) {
					fresh.Agents[pane.Key] = recipe.Agents[pane.Key]
				}
			}
		}
	}
	if ctx.Err() != nil || manager.recovery.owner.Err() != nil {
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseCapture, cause: api.RecoveryCauseTimeout, operation: "capture"}, api.RecoveryDelayed)
		return
	}
	if manager.recovery.lifecycle == nil && recipe != nil && gone && len(recipe.Sessions) == 0 && recipe.Source.Server != fresh.Source.Server {
		// Consuming an empty workspace proves that none of its old session
		// lifetimes can be reconstructed, including children registered remotely.
		if err := manager.restoreBranches(ctx, *recipe, fresh.Source.Server, nil); err != nil {
			manager.failRecovery(osFailure(api.RecoveryPhaseCheckpointWrite, "branch_ownership", err, api.RecoveryCauseIO), api.RecoveryDelayed)
			return
		}
	}
	if failure := manager.writeCheckpoint(fresh); failure != nil {
		manager.failRecovery(failure, api.RecoveryDelayed)
		return
	}
	manager.commitCheckpoint(fresh, api.RecoveryTracking, nil)
}

// restoreCheckpoint runs under the gate after the prior source is proved lost.
func (manager *Manager) restoreCheckpoint(restore context.Context, recipe *checkpoint, server tmuxclient.ServerObservation, present bool) {
	// Preflight failures leave the file untouched, so a restart after repair retries.
	if server.SessionCount != 0 {
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: api.RecoveryCauseNotEmpty, operation: "restore_preflight"}, api.RecoveryBroken)
		return
	}
	var restoreID string
	var adjudicated map[string]api.InstanceID
	lifecycle := manager.recovery.lifecycle
	cancelPermit := false
	if lifecycle != nil {
		restoreID = api.NewUUID()
		var err error
		adjudicated, err = lifecycle.BeginWorkspaceRestore(restore, restoreID, workspacePaneSources(recipe))
		if err != nil {
			manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: api.RecoveryCauseUnavailable, operation: "lifecycle_restore: " + err.Error()}, api.RecoveryDelayed)
			return
		}
		cancelPermit = true
		defer func() {
			if cancelPermit {
				if err := lifecycle.CancelWorkspaceRestore(context.WithoutCancel(restore), restoreID); err != nil {
					manager.failRecovery(osFailure(api.RecoveryPhaseRestore, "lifecycle_release", err, api.RecoveryCauseIO), api.RecoveryBroken)
				}
			}
		}()
		recipe, err = filterLifecycleCheckpoint(recipe, adjudicated)
		if err != nil {
			manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: api.RecoveryCauseUnavailable, operation: "lifecycle_restore: " + err.Error()}, api.RecoveryDelayed)
			return
		}
		if len(recipe.Sessions) == 0 {
			data, e := api.EncodeJSON(recipe)
			if e == nil {
				e = lifecycle.PrepareWorkspaceCommit(restore, restoreID, nil, data)
			}
			if e != nil {
				manager.failRecovery(osFailure(api.RecoveryPhaseRestore, "lifecycle_witness", e, api.RecoveryCauseIO), api.RecoveryBroken)
				return
			}
			cancelPermit = false
			if f := manager.writeCheckpoint(*recipe); f != nil {
				manager.failRecovery(f, api.RecoveryBroken)
				return
			}
			if err := lifecycle.FinishWorkspaceRestore(restore, restoreID, nil); err != nil {
				manager.failRecovery(osFailure(api.RecoveryPhaseRestore, "lifecycle_finish", err, api.RecoveryCauseIO), api.RecoveryBroken)
				return
			}
			cancelPermit = false
			manager.commitCheckpoint(*recipe, api.RecoveryTracking, nil)
			return
		}
	}
	for _, agent := range recipe.Agents {
		if agent.Managed && agent.Resume != nil {
			if manager.InstalledSessionProtocol(restore) != api.ManagedSessionProtocol || manager.InstalledPassageProtocol(restore) != api.PassageProtocol {
				manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: api.RecoveryCauseUnavailable, operation: "worker_protocol"}, api.RecoveryDelayed)
				return
			}
			break
		}
	}
	for _, window := range recipe.Windows {
		for _, pane := range window.Panes {
			var cause api.RecoveryCause
			if parsed, err := manager.workdir.ParseStart(pane.CWD); err != nil || parsed != pane.CWD {
				cause = api.RecoveryCauseInvalid
			} else if workdir.CheckStart(parsed) != nil {
				cause = api.RecoveryCauseUnavailable
			}
			if cause != "" {
				manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: cause, operation: "restore_preflight"}, api.RecoveryBroken)
				return
			}
		}
	}
	destination, err := manager.admitServer(restore, server, present)
	if err != nil {
		failure := tmuxFailure(restore, api.RecoveryPhaseSource, "server_identity", err)
		manager.failRecovery(failure, managementFailureState(failure))
		return
	}
	shell, failure := manager.destinationShell(restore, destination)
	if failure != nil {
		manager.failRestorePreflight(restore, destination, failure)
		return
	}
	if restore.Err() != nil {
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: api.RecoveryCauseTimeout, operation: "restore_preflight"}, api.RecoveryBroken)
		return
	}
	settings := manager.settings.Load()
	startup, resumes, counts := manager.planRecoveryStartups(restore, recipe, settings)
	// Plan construction may outlive a native client change. Readiness and the
	// empty destination are proved again before the durable at-most-once claim.
	shell, failure = manager.destinationShell(restore, destination)
	if failure != nil {
		manager.failRestorePreflight(restore, destination, failure)
		return
	}
	if restore.Err() != nil {
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: api.RecoveryCauseTimeout, operation: "restore_preflight"}, api.RecoveryBroken)
		return
	}
	claimed := *recipe
	claimed.Attempted = true
	if failure := manager.writeCheckpoint(claimed); failure != nil {
		manager.failRecovery(failure, api.RecoveryBroken)
		return
	}
	manager.recovery.recipe = &claimed
	cancelPermit = false
	manager.startRecoveryWriters(restore, recipe.Source, resumes, startup, &counts)
	mapping, err := manager.tmux.WithShell(settings.shellPath).RestoreWorkspace(restore, destination, shell, recipe.workspace(), startup)
	if err != nil {
		manager.failRecovery(tmuxFailure(restore, api.RecoveryPhaseRestore, "restore_execute", err), api.RecoveryBroken)
		return
	}
	if lifecycle == nil {
		if err := manager.restoreBranches(restore, *recipe, destination, mapping.Sessions); err != nil {
			manager.failRecovery(tmuxFailure(restore, api.RecoveryPhaseRestore, "restore_ownership", err), api.RecoveryBroken)
			return
		}
	}
	capture, err := manager.tmux.ReadInventory(restore, destination)
	if err != nil {
		manager.failRecovery(tmuxFailure(restore, api.RecoveryPhaseCapture, "inventory_read", err), api.RecoveryBroken)
		return
	}
	ids := make([]string, len(capture.Rows))
	for index, row := range capture.Rows {
		ids[index] = row.ID
	}
	saved, failure := manager.captureCheckpoint(restore, destination, ids)
	if failure != nil {
		manager.failRecovery(failure, api.RecoveryBroken)
		return
	}
	if restore.Err() != nil {
		manager.failRecovery(&recoveryFailure{phase: api.RecoveryPhaseRestore, cause: api.RecoveryCauseTimeout, operation: "restore_execute"}, api.RecoveryBroken)
		return
	}
	var bindings map[string]api.SessionBinding
	if lifecycle != nil {
		bindings, err = manager.restoredBindings(restore, recipe, destination, mapping, adjudicated)
		var data []byte
		if err == nil {
			data, err = api.EncodeJSON(saved)
		}
		if err == nil {
			err = lifecycle.PrepareWorkspaceCommit(restore, restoreID, bindings, data)
		}
		if err != nil {
			manager.failRecovery(osFailure(api.RecoveryPhaseRestore, "lifecycle_witness", err, api.RecoveryCauseIO), api.RecoveryBroken)
			return
		}
	}
	if failure := manager.writeCheckpoint(saved); failure != nil {
		manager.failRecovery(failure, api.RecoveryBroken)
		return
	}
	if lifecycle != nil {
		if err := lifecycle.FinishWorkspaceRestore(restore, restoreID, bindings); err != nil {
			manager.failRecovery(osFailure(api.RecoveryPhaseRestore, "lifecycle_register", err, api.RecoveryCauseIO), api.RecoveryBroken)
			return
		}
	}
	manager.commitCheckpoint(saved, api.RecoveryRecovered, &counts)
}

// destinationShell admits an empty destination's configuration and returns its
// default shell; a missing shell is unavailable, not io.
func (manager *Manager) destinationShell(ctx context.Context, destination tmuxclient.ServerIdentity) (string, *recoveryFailure) {
	shell, err := manager.tmux.ValidateRecoveryServer(ctx, destination)
	if err != nil {
		failure := tmuxFailure(ctx, api.RecoveryPhaseRestore, "restore_preflight", err)
		if errors.Is(err, fs.ErrNotExist) {
			failure.cause = api.RecoveryCauseUnavailable
		}
		return "", failure
	}
	return shell, nil
}

// Before the claim, a lost or unreachable runtime remains retryable. Positive
// destination conflicts and unsupported restore configuration still fence it.
func (manager *Manager) failRestorePreflight(ctx context.Context, destination tmuxclient.ServerIdentity, failure *recoveryFailure) {
	observed, present, err := manager.tmux.InspectServer(ctx)
	switch {
	case err != nil:
		failure = tmuxFailure(ctx, api.RecoveryPhaseSource, "server_inspect", err)
	case !present:
		failure = &recoveryFailure{phase: api.RecoveryPhaseSource, cause: api.RecoveryCauseUnavailable, operation: "server_inspect"}
	case observed.Identity != destination:
		failure = &recoveryFailure{phase: api.RecoveryPhaseSource, cause: api.RecoveryCauseChanged, operation: "server_identity"}
	default:
		if management := manager.recoveryManagement(ctx, observed, present); management != nil {
			failure = management
		}
	}
	state := api.RecoveryBroken
	if failure.phase == api.RecoveryPhaseSource {
		state = managementFailureState(failure)
	}
	manager.failRecovery(failure, state)
}

func (manager *Manager) recoveryManagement(ctx context.Context, observed tmuxclient.ServerObservation, present bool) *recoveryFailure {
	state, err := manager.terminalState(ctx, observed, present)
	if err != nil {
		return tmuxFailure(ctx, api.RecoveryPhaseSource, "terminal_service", err)
	}
	if state == terminalservice.Managed {
		return nil
	}
	cause := api.RecoveryCauseUnavailable
	if state == terminalservice.Unmanaged {
		cause = api.RecoveryCauseChanged
	}
	return &recoveryFailure{phase: api.RecoveryPhaseSource, cause: cause, operation: "terminal_service"}
}

func managementFailureState(failure *recoveryFailure) api.RecoveryState {
	if failure.cause == api.RecoveryCauseChanged {
		return api.RecoveryBroken
	}
	return api.RecoveryDelayed
}

// sourceGone reports whether source's tmux server process no longer runs: the
// boot changed, or its pid is absent or names another process. The kernel
// reads ignore deadlines; the next tmux step reports an expired one.
func sourceGone(source checkpointSource) (bool, *recoveryFailure) {
	boot, err := processinfo.BootIdentity()
	if err != nil {
		return false, osFailure(api.RecoveryPhaseSource, "boot_identity", err, api.RecoveryCauseUnavailable)
	}
	if boot != source.BootID {
		return true, nil
	}
	pid, _ := strconv.Atoi(source.Server.PID)
	observed, err := processinfo.Observe(processinfo.PID(pid))
	if errors.Is(err, processinfo.ErrProcessAbsent) {
		return true, nil
	}
	if err != nil {
		return false, osFailure(api.RecoveryPhaseSource, "process_observe", err, api.RecoveryCauseUnavailable)
	}
	return string(observed.StartIdentity) != source.ProcessStartIdentity, nil
}

func (manager *Manager) commitCheckpoint(recipe checkpoint, state api.RecoveryState, resume *api.RecoveryResume) {
	manager.recovery.recipe = &recipe
	savedAt := recipe.SavedAt
	manager.publishRecovery(api.Recovery{State: state, SavedAt: &savedAt, Resume: resume}, nil)
}

func discoverRecoveryConversations(ctx context.Context, observations map[string]recoveryAgentObservation) map[string]workerResume {
	targets := make(map[string]workerResume)
	for key, worker := range observations {
		if worker.scope == "" || worker.reason != "" || managedworker.CheckSessionProtocol(ctx, worker.socket) != nil {
			continue
		}
		if target, err := observeWorkerResume(ctx, worker); err == nil {
			targets[key] = target
		}
	}
	return targets
}

// Codex restores its native thread settings when model and effort are omitted.
func observeWorkerResume(ctx context.Context, observation recoveryAgentObservation) (workerResume, error) {
	resume, err := liveWorkerResume(ctx, observation.socket)
	if err != nil || observation.provider != agentruntime.ProviderClaude {
		return resume, err
	}
	settings, err := managedworker.Call(ctx, observation.socket, managedworker.Request{Op: "review-destination", Thread: resume.thread})
	if err == nil && settings.State == "ready" && settings.Thread == resume.thread {
		resume.model, resume.effort, resume.workspace = settings.Model, settings.Effort, settings.Workspace
	}
	return resume, nil
}

func (manager *Manager) checkpointClaudeOptions(observation recoveryAgentObservation, held agentWriter, resume workerResume) *checkpointClaudeOptions {
	options := checkpointClaudeOptions{Model: resume.model, Effort: resume.effort}
	if resume.workspace != observation.pane.CWD || !options.valid() {
		return nil
	}
	if _, err := manager.checkpointBirth(held, observation.profile, resume.additionalDirectories); err != nil {
		return nil
	}
	return &options
}

func (manager *Manager) checkpointBirth(held agentWriter, profile agentruntime.ProfileKey, directories []string) (*agentLaunchSettings, error) {
	settings, err := manager.exactLaunchSettings(held.birthID(), held.Conversation)
	if err != nil || settings.Profile != string(profile) || !slices.Equal(settings.AdditionalDirectories, directories) {
		return nil, errors.New("the original launch is unverified")
	}
	return settings, nil
}

// prepareCheckpoint admits the epoch and repairs required character metadata once.
// Checkpointing preserves native names; inventory owns automatic naming.
func (manager *Manager) prepareCheckpoint(ctx context.Context, server tmuxclient.ServerIdentity) (tmuxclient.ServerIdentity, []string, *recoveryFailure) {
	server, err := manager.admitServer(ctx, tmuxclient.ServerObservation{Identity: server}, true)
	if err != nil {
		return tmuxclient.ServerIdentity{}, nil, tmuxFailure(ctx, api.RecoveryPhaseSource, "server_identity", err)
	}
	capture, err := manager.tmux.ReadInventory(ctx, server)
	if err != nil {
		return tmuxclient.ServerIdentity{}, nil, tmuxFailure(ctx, api.RecoveryPhaseCapture, "inventory_read", err)
	}
	rows, err := manager.normalizeCharacters(ctx, manager.scanCapture(capture), server)
	if err != nil {
		return tmuxclient.ServerIdentity{}, nil, tmuxFailure(ctx, api.RecoveryPhaseCapture, "character_assign", err)
	}
	ids := make([]string, len(rows))
	for index, row := range rows {
		ids[index] = row.ID
	}
	return server, ids, nil
}

// captureCheckpoint only reads. B == E == server proves one lifetime for the
// graph; that lifetime was observed live before its process identity was read.
func (manager *Manager) captureCheckpoint(ctx context.Context, server tmuxclient.ServerIdentity, ids []string) (checkpoint, *recoveryFailure) {
	pid, _ := strconv.Atoi(server.PID)
	process, err := processinfo.Observe(processinfo.PID(pid))
	if err != nil {
		return checkpoint{}, osFailure(api.RecoveryPhaseSource, "process_observe", err, api.RecoveryCauseUnavailable)
	}
	workspace, err := manager.tmux.CaptureWorkspace(ctx, server, ids)
	if err != nil {
		return checkpoint{}, tmuxFailure(ctx, api.RecoveryPhaseCapture, "graph_capture", err)
	}
	// A restored shell has a new generation. Record only proven ownership and
	// its actual cwd. Existing external panes retain the ordinary restore path.
	raw, err := manager.tmux.ReadRawPanes(ctx, server)
	if err != nil {
		return checkpoint{}, tmuxFailure(ctx, api.RecoveryPhaseCapture, "raw_owner", err)
	}
	owners := make(map[int]tmuxclient.RawOwner)
	for _, group := range raw {
		for _, owner := range group {
			owners[owner.OuterPID] = owner
		}
	}
	for wi := range workspace.Windows {
		for pi := range workspace.Windows[wi].Panes {
			pane := &workspace.Windows[wi].Panes[pi]
			if owner, ok := owners[pane.PID]; ok && owner.PaneID == pane.Key {
				pane.OwnedShell = true
				pane.CWD = owner.CWD
			}
		}
	}
	if !manager.restorable(workspace) {
		return checkpoint{}, &recoveryFailure{phase: api.RecoveryPhaseCapture, cause: api.RecoveryCauseInvalid, operation: "validate"}
	}
	boot, err := processinfo.BootIdentity()
	if err != nil {
		return checkpoint{}, osFailure(api.RecoveryPhaseSource, "boot_identity", err, api.RecoveryCauseUnavailable)
	}
	return checkpoint{
		Schema: 2, Machine: manager.recovery.machine.String(), SavedAt: time.Now().UTC(),
		Source:   checkpointSource{BootID: boot, ProcessStartIdentity: string(process.StartIdentity), Server: server},
		Sessions: workspace.Sessions, Windows: workspace.Windows, Agents: make(map[string]checkpointAgent),
	}, nil
}

// restorable is the manager's half of restore admission, beside
// tmux.ValidateWorkspace: catalogue characters, skid group labels and parseable
// local cwds. tmux reports any option text and the file holds any decodable
// value; restore must never build what verification will refuse.
func (manager *Manager) restorable(workspace tmuxclient.Workspace) bool {
	for _, session := range workspace.Sessions {
		if _, err := decodeFamily(session.Family); err != nil {
			return false
		}
		if _, found := catalog.Character(session.Character); !found {
			return false
		}
		if _, err := group.Parse(session.Group); err != nil {
			return false
		}
	}
	for _, window := range workspace.Windows {
		for _, pane := range window.Panes {
			if _, err := manager.workdir.ParseStart(pane.CWD); err != nil {
				return false
			}
		}
	}
	return true
}

// Recovery observations retain only enough evidence to close this checkpoint's
// process and profile bracket. Nothing here is persisted except the result.
type recoveryAgentObservation struct {
	pane        tmuxclient.WorkspacePane
	provider    agentruntime.Provider
	foreground  processinfo.Observation
	environment map[string]string
	profile     agentruntime.ProfileKey
	scope       string
	socket      string
	reason      agentruntime.ConversationReason
}

func (manager *Manager) observeRecoveryAgents(ctx context.Context, workspace tmuxclient.Workspace, settings *runtimeSettings) map[string]recoveryAgentObservation {
	observations := make(map[string]recoveryAgentObservation)
	for _, window := range workspace.Windows {
		for _, pane := range window.Panes {
			if ctx.Err() != nil {
				return observations
			}
			if _, found := observations[pane.Key]; found || pane.PID == 0 {
				continue
			}
			foreground, err := processinfo.ObserveForeground(processinfo.PID(pane.PID))
			if err != nil {
				continue
			}
			environment, err := processinfo.ObserveForegroundEnvironment(processinfo.PID(pane.PID), foreground)
			worker, ok := agentruntime.ManagedForeground(foreground, environment)
			if !ok {
				continue
			}
			if _, e := managedworker.SocketKey(filepath.Dir(manager.recovery.path), worker.WorkerSocket); e != nil {
				continue
			}
			observation := recoveryAgentObservation{pane: pane, foreground: foreground, environment: environment, socket: worker.WorkerSocket, provider: worker.Provider}
			if errors.Is(err, processinfo.ErrForegroundMismatch) {
				observation.reason = agentruntime.ConversationObservationChanged
			} else if err != nil {
				observation.reason = agentruntime.ConversationProfileUnavailable
			} else {
				observation.profile = agentruntime.MatchProfile(settings.profiles, observation.provider, observation.environment)
				if profile, found := settings.byKey[observation.profile]; found {
					observation.scope, err = agentruntime.AccountScope(profile)
					if err != nil {
						observation.reason = agentruntime.ConversationProfileUnavailable
					}
				} else {
					observation.reason = agentruntime.ConversationProfileUnavailable
				}
			}
			observations[pane.Key] = observation
		}
	}
	return observations
}

type managedRecovery struct {
	agent   checkpointAgent
	cwd     string
	command string
}

func (manager *Manager) planRecoveryStartups(ctx context.Context, recipe *checkpoint, settings *runtimeSettings) (map[string]tmuxclient.WorkspaceStartup, map[string]managedRecovery, api.RecoveryResume) {
	startup := make(map[string]tmuxclient.WorkspaceStartup)
	resumes := make(map[string]managedRecovery)
	var counts api.RecoveryResume
	directories := make(map[string]string)
	for _, window := range recipe.Windows {
		for _, pane := range window.Panes {
			directories[pane.Key] = pane.CWD
		}
	}
	keys := slices.SortedFunc(maps.Keys(recipe.Agents), api.CompareTerminalIDs)
	used := make(map[string]bool)
	for _, key := range keys {
		agent := recipe.Agents[key]
		target := agent.Resume
		reason, duplicate := "", false
		var profile agentruntime.Profile
		if target == nil {
			reason = "no id saved"
		} else {
			var found bool
			profile, found = settings.byKey[target.Profile]
			switch {
			case !found:
				reason = "profile removed"
			case profile.Provider != agent.Provider:
				reason = "provider/home changed"
			default:
				scope, err := agentruntime.AccountScope(profile)
				info, statErr := os.Stat(profile.Home)
				switch {
				case err != nil || statErr != nil || !info.IsDir() || syscall.Access(profile.Home, 5) != nil:
					reason = "home unavailable"
				case scope != target.AccountScope:
					reason = "provider/home changed"
				}
			}
			if reason == "" {
				identity := string(agent.Provider) + "\x00" + target.AccountScope + "\x00" + target.ID
				if used[identity] {
					reason, duplicate = "conversation assigned to another restored pane", true
				} else {
					used[identity] = true
				}
			}
		}
		var command string
		if reason == "" {
			conversation := api.AgentConversation{Provider: profile.Provider.String(), Account: target.AccountScope, Thread: target.ID}
			request := api.AgentLaunchRequest{Conversation: &conversation, AdditionalDirectories: target.AdditionalDirectories}
			birth, err := manager.applyCheckpointWriter(target, &request)
			if err == nil {
				command, err = manager.launchCommand(ctx, profile, directories[key], request, "")
				command = compactionCommand(birth.AutoCompactWindow, command)
			}
			if err != nil {
				reason = err.Error()
				if errors.Is(err, errAdditionalDirectoryTrust) {
					reason = "Claude needs a fresh trust decision for the saved additional directories"
				}
			}
		}
		if reason == "" {
			resumes[key] = managedRecovery{agent: agent, cwd: directories[key], command: command}
			counts.RequestedPanes++
			continue
		}
		startup[key] = skippedRecoveryStartup(reason, agent, duplicate)
		counts.SkippedAgentPanes++
	}
	return startup, resumes, counts
}

func (manager *Manager) applyCheckpointWriter(target *checkpointResume, request *api.AgentLaunchRequest) (*agentLaunchSettings, error) {
	if target.LaunchID == "" {
		return nil, errors.New("no verified writer generation saved")
	}
	held, err := manager.readWriter(*request.Conversation)
	if err != nil || held.LaunchID != target.LaunchID {
		return nil, errors.New("the checkpoint writer generation changed")
	}
	settings, err := manager.checkpointBirth(held, target.Profile, target.AdditionalDirectories)
	if err != nil {
		return nil, err
	}
	if request.Conversation.Provider == agentruntime.ProviderClaude.String() {
		if err := manager.claudeCompactionAccount(settings.Profile, target.AccountScope); err != nil {
			return nil, err
		}
		options := target.ClaudeOptions
		if options == nil {
			return nil, errors.New("no verified Claude model and effort saved")
		}
		request.Model, request.Effort = &options.Model, &options.Effort
	}
	return settings, nil
}

func skippedRecoveryStartup(reason string, agent checkpointAgent, duplicate bool) tmuxclient.WorkspaceStartup {
	message := "skidbladnir: conversation resume skipped: " + reason + "."
	if !duplicate {
		if target := agent.Resume; target != nil {
			message += "\nsaved conversation id: " + target.ID + "."
		}
		message += "\nreopen the conversation in skid after its previous writer has finished."
	}
	command := "printf '%s\\n' " + quoteLaunchArgument(message)
	return tmuxclient.WorkspaceStartup{Launch: base64.RawURLEncoding.EncodeToString([]byte(command))}
}

// A claimed legacy pane restores its terminal layout independently. Only the writer
// reservation authorizes a detached provider process against its original journal.
func (manager *Manager) startRecoveryWriters(ctx context.Context, source checkpointSource, resumes map[string]managedRecovery, startup map[string]tmuxclient.WorkspaceStartup, counts *api.RecoveryResume) {
	for _, key := range slices.Sorted(maps.Keys(resumes)) {
		resume := resumes[key]
		id := localLaunchID("recovery", source.Server.Epoch+"\x00"+key)
		if err := manager.startRecoveryWriter(ctx, id, resume); err != nil {
			startup[key] = skippedRecoveryStartup(err.Error(), resume.agent, false)
			counts.SkippedAgentPanes++
			counts.RequestedPanes--
		}
	}
}

func (manager *Manager) startRecoveryWriter(ctx context.Context, id string, resume managedRecovery) error {
	target := resume.agent.Resume
	c := api.AgentConversation{Provider: resume.agent.Provider.String(), Account: target.AccountScope, Thread: target.ID}
	held, err := manager.claimConversation(ctx, id, c, nil, nil, target.LaunchID)
	if err != nil {
		return err
	}
	if held.Target != nil {
		if held.Target.ConversationID == c.Thread {
			return nil
		}
		return errors.New("the conversation still has its original terminal writer")
	}
	launch := workerLaunch{LaunchID: id, ResumeThread: c.Thread, ProfileCommand: resume.command, CheckpointClaim: manager.writerPath(c)}
	launch.Key, err = managedworker.SocketKey(filepath.Dir(manager.recovery.path), held.Socket)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = manager.startManagedProcess(resume.cwd, target.Profile, &launch)
	}
	if err != nil {
		// startManagedProcess only fails before the child has started.
		held.NotStarted = true
		return errors.Join(err, manager.writeWriter(held))
	}
	return nil
}
