package sessions

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

func (manager *Manager) InstalledPassageProtocol(ctx context.Context) string {
	return manager.installedProtocol(ctx, "--passage-protocol", api.PassageProtocol)
}

func (manager *Manager) InstalledSessionProtocol(ctx context.Context) string {
	if manager.installedProtocol(ctx, "--managed-execution", managedworker.ExecutionBackend) == "" {
		return ""
	}
	return manager.installedProtocol(ctx, "--session-protocol", api.ManagedSessionProtocol)
}

func (manager *Manager) installedProtocol(ctx context.Context, flag, version string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, manager.workerExecutable, flag).Output()
	if err != nil || strings.TrimSpace(string(output)) != version {
		return ""
	}
	return version
}
