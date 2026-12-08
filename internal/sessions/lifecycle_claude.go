package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// The predecessor is fenced and its worker has exited. The generation and
// identity tie the lease to this thread. Claude's account roster separately
// checks for a surviving foreground or background native writer.
func (m *Manager) releasedLegacyClaude(ctx context.Context, w agentWriter) string {
	if w.Target.ConversationID != w.Conversation.Thread {
		return ""
	}
	state := filepath.Dir(m.recovery.path)
	if _, err := managedworker.SocketKey(state, w.Socket); err != nil {
		return ""
	}
	marker := filepath.Join(managedworker.ResultDirectory(state), "managed-"+filepath.Base(w.Socket)+".retired.json")
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	generation, err := m.releasedWorkerGeneration(w.Socket)
	if err != nil || generation != w.LaunchID {
		return ""
	}
	native, err := m.legacyWorkerNativeThread(w)
	if err != nil {
		return ""
	}
	birth, err := m.readBirth(w.birthID())
	if err != nil || birth.Settings == nil || birth.Receipt.Interface != api.LaunchManaged || !birth.matchesConversation(w.Conversation) {
		return ""
	}
	profile, ok := m.Profile(agentruntime.ProfileKey(birth.Settings.Profile))
	if !ok || profile.Provider != agentruntime.ProviderClaude {
		return ""
	}
	account, err := agentruntime.AccountScope(profile)
	if err != nil || account != w.Conversation.Account {
		return ""
	}
	executables, err := m.qualifiedProfile(ctx, profile, false, nil)
	if err != nil {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	command := exec.CommandContext(ctx, executables[0], "agents", "--json", "--all")
	command.Dir = profile.Home
	command.Env = []string{"HOME=" + home, "LC_ALL=C", "PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir()}
	if profile.Home != filepath.Join(home, ".claude") {
		command.Env = append(command.Env, "CLAUDE_CONFIG_DIR="+profile.Home)
	}
	output, err := command.Output()
	if err != nil || !claudeRosterConfirmsIdle(output, native) {
		return ""
	}
	last, threadErr := m.legacyWorkerNativeThread(w)
	generation, leaseErr := m.releasedWorkerGeneration(w.Socket)
	if threadErr != nil || leaseErr != nil || last != native || generation != w.LaunchID {
		return ""
	}
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return native
}

func claudeRosterConfirmsIdle(output []byte, native string) bool {
	var framed json.RawMessage
	if len(output) > 65536 || strictjson.Decode(output, &framed) != nil {
		return false
	}
	var rows []struct {
		Kind      string `json:"kind"`
		ID        string `json:"id"`
		SessionID string `json:"sessionId"`
		State     string `json:"state"`
		Status    string `json:"status"`
		PID       *int   `json:"pid"`
	}
	if json.Unmarshal(framed, &rows) != nil || rows == nil {
		return false
	}
	for _, row := range rows {
		if (row.Kind != "interactive" && row.Kind != "background") || (row.Kind == "background" && row.ID == "") ||
			(row.PID != nil && *row.PID <= 0) || (row.SessionID != "" && !api.ValidUUID(row.SessionID)) {
			return false
		}
		if row.SessionID != "" && row.SessionID != native {
			continue
		}
		if row.PID != nil || row.Status != "" || (row.State != "done" && row.State != "failed" && row.State != "stopped") {
			return false
		}
	}
	return true
}
