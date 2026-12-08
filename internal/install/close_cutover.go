package install

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (i *installer) migrateCloseReceipts(ctx context.Context, config sessions.Config) (result error) {
	for _, name := range []string{"authority.lock", "workspace.lock"} {
		lock, err := privatefile.Lock(ctx, filepath.Join(i.dirs.State, name))
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, lock.Close()) }()
	}
	if err := gatewayAddressFree(); err != nil {
		return err
	}
	local, err := fleet.ReadLocal(i.dirs.State)
	if err != nil {
		return err
	}
	store, err := lifecycle.Open(ctx, i.dirs.State, local.Machine, local.DeviceID, local.LifecycleGeneration)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, store.Close()) }()
	needed, err := store.CloseCutoverRequired(ctx)
	if err != nil || !needed {
		return err
	}
	runtime, err := sessions.New(config)
	if err != nil {
		return err
	}
	rows, err := runtime.RetirementInventory(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ForegroundUnknown || row.Native && !row.NativeCloseOwned {
			return fmt.Errorf("verify per-session exit for pane %s (%s) before installing", row.PaneID, row.Profile)
		}
	}
	return store.MigrateCloseReceipts(ctx, i.dirs.State)
}
