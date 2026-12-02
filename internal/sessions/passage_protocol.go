package sessions

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (manager *Manager) InstalledPassageProtocol(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, manager.workerExecutable, "--passage-protocol").Output()
	if err != nil || strings.TrimSpace(string(output)) != api.PassageProtocol {
		return ""
	}
	return api.PassageProtocol
}
