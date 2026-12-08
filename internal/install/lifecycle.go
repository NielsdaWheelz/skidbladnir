package install

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// convertSessionLifecycle runs after the old gateway and its request executors
// have stopped. The boolean marks the point at which reopening it is unsafe.
func (i *installer) convertSessionLifecycle(ctx context.Context, config sessions.Config) (publishing bool, result error) {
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
	old, err := fleet.ReadPredecessorAuthority(i.dirs.State, filepath.Join(i.dirs.Config, "machine-handle"))
	if err != nil {
		return false, err
	}
	if err := errors.Join(old.CheckParentGrants(ctx), review.New(i.dirs.State, old.Local.Machine, "").CheckLifecycleAsideBirths()); err != nil {
		return false, err
	}
	if config.Machine.String() != old.Local.Machine {
		return false, errors.New("the host identity changed during lifecycle preparation")
	}
	manager, err := sessions.New(config)
	if err != nil {
		return false, err
	}
	manifest, err := sessions.ReadLegacyLaunchManifest(config.CheckpointPath)
	if err != nil {
		return false, err
	}
	writers, err := manager.QualifyLegacyWriters(ctx, manifest)
	if err != nil {
		return false, err
	}
	if len(writers.Blockers) > 0 {
		return false, errors.New(strings.Join(writers.Blockers, "; "))
	}
	panes, err := manager.QualifyLegacyPanes(ctx, writers)
	if err != nil {
		return false, err
	}
	adoption := lifecycle.Adoption{Manifest: manifest, Qualification: writers}
	for _, pane := range panes {
		if pane.Blocker != "" {
			return false, errors.New(pane.Blocker)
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
	resolve := func(ref api.SessionRef) (api.LiveTarget, error) {
		var found api.LiveTarget
		for binding, target := range targets {
			if ref.Machine != target.Address.Host {
				continue
			}
			if native, ok := target.BindingTarget(); ok && native.SessionRef(ref.Machine) == ref ||
				ref.ConversationID != "" && matchesManagedBinding(binding, ref.ConversationID) {
				if found.Valid() && found != target {
					return api.LiveTarget{}, fmt.Errorf("predecessor session %s has multiple pane bindings", ref.Address())
				}
				found = target
			}
		}
		if !found.Valid() {
			return api.LiveTarget{}, fmt.Errorf("qualify the exact predecessor target %s/%s", ref.Machine, ref.Address())
		}
		return found, nil
	}
	inspect := func(ref api.SessionRef) (api.BranchNode, error) {
		if ref.Machine != old.Local.Machine {
			return api.BranchNode{}, fmt.Errorf("remote family proof for %s/%s is unavailable", ref.Machine, ref.Address())
		}
		return manager.InspectBranch(ctx, ref.Address(), ref.IdentityToken)
	}
	if err = store.StageFamily(ctx, family, resolve, inspect); err != nil {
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
	qualified, err := manager.QualifyLegacyWriters(ctx, manifest)
	if err != nil || !reflect.DeepEqual(qualified, writers) {
		return false, errors.Join(err, errors.New("writer evidence changed before publication"))
	}
	resampled, err := manager.QualifyLegacyPanes(ctx, qualified)
	if err != nil || !reflect.DeepEqual(resampled, panes) {
		return false, errors.Join(err, errors.New("terminal evidence changed before publication"))
	}
	finalFamily, err := sessions.ReadPredecessorFamily(i.dirs.State, config.Machine)
	if err != nil || finalFamily.SHA256 != family.SHA256 {
		return false, errors.Join(err, errors.New("family evidence changed before publication"))
	}
	if err = store.SetGate(ctx, false); err != nil {
		return false, err
	}
	if err = store.Seal(ctx, i.dirs.State); err != nil {
		return false, err
	}
	return true, old.Publish(generation)
}

func matchesManagedBinding(binding api.SessionBinding, thread string) bool {
	managed, ok := binding.(api.ManagedBinding)
	return ok && managed.Conversation == thread
}
