package agentruntime

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

type ConversationSource string

const ConversationWorkerThread ConversationSource = "worker_thread"

type ConversationReason string

const (
	ConversationProfileUnavailable  ConversationReason = "profile_unavailable"
	ConversationMetadataUnavailable ConversationReason = "metadata_unavailable"
	ConversationObservationChanged  ConversationReason = "observation_changed"
)

// NativeProcessThread consults only a process-bound native registry entry.
// The caller brackets the process and repeats this observation before allowing
// a different writer. A missing or changing entry leaves the account in doubt.
func NativeProcessThread(ctx context.Context, provider Provider, environment map[string]string, pid processinfo.PID) string {
	if ctx.Err() != nil || provider != ProviderClaude || pid <= 0 {
		return ""
	}
	home := environmentHome(provider, environment)
	if home == "" {
		return ""
	}
	path := filepath.Join(home, "sessions", strconv.Itoa(int(pid))+".json")
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > 64<<10 {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil || int64(len(data)) != before.Size() {
		return ""
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return ""
	}
	var record struct {
		PID processinfo.PID `json:"pid"`
		ID  string          `json:"sessionId"`
	}
	if json.Unmarshal(data, &record) != nil || record.PID != pid {
		return ""
	}
	id := strings.ToLower(record.ID)
	if !api.ValidUUID(id) {
		return ""
	}
	return id
}
