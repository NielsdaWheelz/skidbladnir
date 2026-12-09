package install

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (i *installer) convertRecoverySessions(ctx context.Context, releaseRouter string, expected terminalservice.Source) (bool, error) {
	return i.withOfflineLifecycle(ctx, func(ctx context.Context) (bool, error) {
		old, err := fleet.ReadRecoveryAuthority(i.dirs.State, filepath.Join(i.dirs.Config, "machine-handle"))
		if err != nil {
			return false, err
		}
		settings, err := i.restartConfiguration()
		if err != nil {
			return old.Fenced, err
		}
		if old.Local.Machine != settings.config.Machine.String() {
			return old.Fenced, errors.New("the published host changed before recovery conversion")
		}
		// Current still names the outgoing release while this read-only
		// census builds the new authority.
		settings.config.LaunchRouter = releaseRouter
		manager, err := sessions.New(settings.config)
		if err != nil {
			return old.Fenced, err
		}
		if !old.Upgrade {
			if !old.Fenced {
				return false, errors.New("the published host changed before recovery conversion")
			}
			// The fleet rename committed, then the installer died before the
			// new release started. Verify the published generation in place.
			s, err := lifecycle.Open(ctx, i.dirs.State, old.Local.Machine, old.Local.DeviceID, old.Local.LifecycleGeneration)
			if err != nil {
				return true, err
			}
			return true, errors.Join(s.Verify(ctx), s.Close(), manager.CheckPublishedRecoveryLayout())
		}
		if err := manager.CheckRecoveryLayout(); err != nil {
			return old.Fenced, err
		}
		next := api.NewUUID()
		if err := lifecycle.StageRecoveryUpgrade(ctx, i.dirs.State, old.Local.Machine, old.Local.DeviceID,
			old.Local.LifecycleGeneration, next, func(s *lifecycle.Store) error {
				return s.StageRecoveryCensus(ctx, manager, &expected)
			}); err != nil {
			return old.Fenced, err
		}
		if err := old.BackupForRecovery(filepath.Join(i.dirs.State, "lifecycle-before-"+next)); err != nil {
			return old.Fenced, err
		}
		return publishStagedRecovery(old, next, manager.ConvertRecoveryLayout, func() error {
			_, observed, err := i.inspectTerminal(ctx, false)
			if err == nil && observed != expected {
				return tmux.WorkspaceSourceChanged
			}
			return err
		})
	})
}

func publishStagedRecovery(old fleet.RecoveryAuthority, generation string, convertLayout, requireSource func() error) (bool, error) {
	if err := requireSource(); err != nil {
		return old.Fenced, err
	}
	return true, old.Publish(generation, func() error {
		if err := convertLayout(); err != nil {
			return err
		}
		return requireSource()
	})
}
