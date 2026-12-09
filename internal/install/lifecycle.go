package install

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// convertSessionLifecycle runs after the old gateway and its request executors
// have stopped. The boolean marks the point at which reopening it is unsafe.
func (i *installer) convertSessionLifecycle(ctx context.Context, config sessions.Config, expected terminalservice.Source, cutover cutoverGeneration) (publishing bool, result error) {
	return i.withOfflineLifecycle(ctx, func(ctx context.Context) (bool, error) {
		return i.stagePredecessor(ctx, config, expected, cutover)
	})
}

// The install lock is already held. Both conversions exclude a live service or
// workspace writer before taking a byte snapshot of either authority.
func (i *installer) withOfflineLifecycle(ctx context.Context, convert func(context.Context) (bool, error)) (publishing bool, result error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := gatewayAddressFree(); err != nil {
		return false, err
	}
	fleetLock, err := privatefile.Lock(ctx, filepath.Join(i.dirs.State, "authority.lock"))
	if err != nil {
		return false, err
	}
	defer func() { result = errors.Join(result, fleetLock.Close()) }()
	workspaceLock, err := privatefile.Lock(ctx, filepath.Join(i.dirs.State, "workspace.lock"))
	if err != nil {
		return false, err
	}
	defer func() { result = errors.Join(result, workspaceLock.Close()) }()
	if err := gatewayAddressFree(); err != nil {
		return false, err
	}
	return convert(ctx)
}

func (i *installer) stagePredecessor(ctx context.Context, config sessions.Config, expected terminalservice.Source, cutover cutoverGeneration) (publishing bool, result error) {
	old, err := fleet.ReadPredecessorAuthority(i.dirs.State, filepath.Join(i.dirs.Config, "machine-handle"))
	if err != nil {
		return false, err
	}
	if err := i.requireTerminalSource(ctx, expected); err != nil {
		return old.PendingGeneration != "", err
	}
	passage := review.New(i.dirs.State, old.Local.Machine, "")
	if err := passage.CheckLifecycleAsideBirths(); err != nil {
		return false, err
	}
	if config.Machine.String() != old.Local.Machine {
		return false, errors.New("the host identity changed during lifecycle preparation")
	}
	manager, err := sessions.New(config)
	if err != nil {
		return false, err
	}
	if err := manager.CheckPredecessorHandoffs(); err != nil {
		return false, err
	}
	manifest, err := sessions.ReadLegacyLaunchManifest(config.CheckpointPath)
	if err != nil {
		return false, err
	}
	writers, err := qualifyPredecessor(ctx, manager, manifest, cutover)
	if err != nil {
		return false, err
	}
	if err := manager.CheckRestoreRetirements(writers); err != nil {
		return false, err
	}
	panes, err := i.qualifyPredecessorPanes(ctx, manager, writers, expected)
	if err != nil {
		return false, err
	}
	adoption, err := runtimeAdoption(manifest, writers, panes.Panes)
	if err != nil {
		return false, err
	}
	family, err := sessions.ReadPredecessorFamily(i.dirs.State, config.Machine)
	if err != nil {
		return false, err
	}
	generation := old.PendingGeneration
	if generation == "" {
		generation = api.NewUUID()
	}
	backup := filepath.Join(i.dirs.State, "lifecycle-before-"+generation)
	if err = old.Backup(backup); err != nil {
		return false, err
	}
	var store *lifecycle.Store
	var targets map[api.SessionBinding]api.LiveTarget
	defer func() {
		if store != nil {
			result = errors.Join(result, store.Close())
		}
	}()
	if old.PendingGeneration == "" {
		store, err = lifecycle.Create(ctx, i.dirs.State, old.Local.Machine, old.Local.DeviceID, generation)
		if err == nil {
			targets, err = store.StageAdoption(ctx, adoption)
		}
	} else {
		store, err = lifecycle.Open(ctx, i.dirs.State, old.Local.Machine, old.Local.DeviceID, generation)
		if err == nil {
			err = store.SetGate(ctx, true)
		}
		if err == nil {
			targets, err = store.VerifyStagedAdoption(ctx, adoption)
		}
	}
	if err != nil {
		return false, err
	}
	if err = store.Verify(ctx); err != nil {
		return false, err
	}
	if err = store.Seal(ctx, i.dirs.State); err != nil {
		return false, err
	}
	if err = store.Close(); err != nil {
		return false, err
	}
	store = nil
	store, err = lifecycle.Open(ctx, i.dirs.State, old.Local.Machine, old.Local.DeviceID, generation)
	if err != nil {
		return false, err
	}
	if err = store.Verify(ctx); err != nil {
		return false, err
	}
	qualified, err := qualifyPredecessor(ctx, manager, manifest, cutover)
	if err != nil || !reflect.DeepEqual(qualified, writers) {
		return false, errors.Join(err, errors.New("writer evidence changed before publication"))
	}
	if err := manager.CheckRestoreRetirements(qualified); err != nil {
		return false, err
	}
	finalFamily, err := sessions.ReadPredecessorFamily(i.dirs.State, config.Machine)
	if err != nil || finalFamily.SHA256 != family.SHA256 {
		return false, errors.Join(err, errors.New("family evidence changed before publication"))
	}
	if err := store.StageRecoveryCensus(ctx, manager, &expected); err != nil {
		return false, err
	}
	snapshot, err := frozenFamily(ctx, old, store, generation, targets, family, manager)
	if err != nil {
		return false, err
	}
	snapshot.Roster = old.Local.ComputerRoster()
	if err := old.CheckParentGrants(ctx); err != nil {
		return false, err
	}
	if err := store.StagePredecessorSnapshot(ctx, snapshot, family); err != nil {
		return false, err
	}
	if err = store.Verify(ctx); err != nil {
		return false, err
	}
	if err = store.Seal(ctx, i.dirs.State); err != nil {
		return false, err
	}
	var work review.FrozenPredecessorWork
	var workerIDs []string
	if cutover == cutoverStoppedManagedThree {
		work, workerIDs, err = i.archiveStoppedManagedWork(ctx, backup, qualified)
		if err != nil {
			return false, err
		}
	}
	resampled, err := i.qualifyPredecessorPanes(ctx, manager, qualified, expected)
	if err != nil || !reflect.DeepEqual(resampled, panes) {
		return false, errors.Join(err, errors.New("terminal evidence changed before publication"))
	}
	if err := i.requireTerminalSource(ctx, expected); err != nil {
		return old.PendingGeneration != "", err
	}
	return true, old.Publish(generation, func() error {
		if cutover == cutoverStoppedManagedThree {
			if err := passage.FreezeStoppedManagedThreeWork(work, workerIDs); err != nil {
				return err
			}
			if err := manager.MarkStoppedPredecessorWriters(qualified); err != nil {
				return err
			}
			fmt.Fprintln(i.stdout, "preserved stopped managed work in", filepath.Join(backup, stoppedWorkArchive))
		}
		if err := manager.ConvertRecoveryLayout(); err != nil {
			return err
		}
		return i.requireTerminalSource(ctx, expected)
	})
}

func (i *installer) qualifyPredecessorPanes(ctx context.Context, manager *sessions.Manager, writers sessions.LegacyLaunchQualification, expected terminalservice.Source) (sessions.LegacyPaneCensus, error) {
	panes, err := manager.QualifyLegacyPanes(ctx, writers)
	if !errors.Is(err, tmux.WorkspaceSourceChanged) {
		return panes, err
	}
	select {
	case <-ctx.Done():
		return sessions.LegacyPaneCensus{}, ctx.Err()
	case <-time.After(100 * time.Millisecond):
	}
	if err := i.requireTerminalSource(ctx, expected); err != nil {
		return sessions.LegacyPaneCensus{}, err
	}
	return manager.QualifyLegacyPanes(ctx, writers)
}

func runtimeAdoption(manifest sessions.LegacyLaunchManifest, writers sessions.LegacyLaunchQualification, panes []sessions.LegacyPaneProof) (lifecycle.Adoption, error) {
	adoption := lifecycle.Adoption{Manifest: manifest, Qualification: writers}
	for _, pane := range panes {
		if pane.Blocker != "" {
			return lifecycle.Adoption{}, errors.New(pane.Blocker)
		}
		adoption.Instances = append(adoption.Instances, lifecycle.AdoptedInstance{
			Binding: pane.Binding, Name: pane.Name, Group: pane.Group, Workspace: pane.Workspace, Profile: pane.Profile,
			Conversation: pane.Conversation, NativeThread: pane.NativeThread,
		})
	}
	for _, writer := range manifest.Writers {
		proof := writers.Writers[writer.Generation]
		if proof.Phase != "active" {
			continue
		}
		if _, ok := proof.Binding.(api.ManagedBinding); !ok {
			continue
		}
		conversation := writer.Conversation
		adoption.Instances = append(adoption.Instances, lifecycle.AdoptedInstance{
			Binding: proof.Binding, Name: conversation.Provider, Conversation: &conversation, NativeThread: proof.NativeThread,
		})
	}

	return adoption, nil
}
