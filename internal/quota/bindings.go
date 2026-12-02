package quota

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

func LoadBindings(stateDir string) (map[string]api.QuotaSnapshot, error) {
	path := filepath.Join(stateDir, "quota", "profile-bindings-v2.json")
	snapshots := make(map[string]api.QuotaSnapshot)
	data, err := privatefile.ReadAll(path)
	if errors.Is(err, os.ErrNotExist) {
		return snapshots, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &snapshots); err != nil {
		return nil, err
	}
	return snapshots, nil
}

func SaveBindings(ctx context.Context, stateDir string, snapshots map[string]api.QuotaSnapshot) (result error) {
	path := filepath.Join(stateDir, "quota", "profile-bindings-v2.json")
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, lock.Close()) }()
	data, err := json.Marshal(snapshots)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path, data)
}

// CurrentBindings admits only declarations from current computer enrollments.
func CurrentBindings(local fleet.Local, snapshots map[string]api.QuotaSnapshot) []api.QuotaBinding {
	var bindings []api.QuotaBinding
	for _, member := range local.Members {
		if member.Kind != "computer" {
			continue
		}
		snapshot := snapshots[member.Machine]
		if IsCurrentSnapshot(local, member.DeviceID, snapshot) {
			bindings = append(bindings, snapshot.Bindings...)
		}
	}
	return bindings
}

func IsCurrentSnapshot(local fleet.Local, device string, snapshot api.QuotaSnapshot) bool {
	return device != "" && snapshot.DeviceID == device &&
		snapshot.FleetID == local.FleetID && snapshot.ConfigRevision == local.ConfigRevision
}
