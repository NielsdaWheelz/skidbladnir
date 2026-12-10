package agentcontrol

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type claudeEntry struct {
	Kind       string
	PID        process.PID
	SessionID  string `json:"sessionId"`
	Status     string
	WaitingFor string `json:"waitingFor"`
}

type claudeOutput []byte

func (out *claudeOutput) Write(p []byte) (int, error) {
	if len(*out)+len(p) > 1<<20 {
		return 0, io.ErrShortBuffer
	}
	*out = append(*out, p...)
	return len(p), nil
}

func readClaudeList(ctx context.Context, profile agentruntime.Profile) []claudeEntry {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	executable := agentruntime.NativeClaudeExecutable(home)
	if executable == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "agents", "--json")
	cmd.Dir = "/"
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "DISABLE_AUTOUPDATER=1"}
	if profile.ClaudeConfigDir == "" {
		defaultHome, err := filepath.EvalSymlinks(filepath.Join(home, ".claude"))
		if err != nil || defaultHome != profile.Home {
			return nil
		}
	} else {
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+profile.ClaudeConfigDir)
	}
	var out claudeOutput
	cmd.Stdout = &out
	startErr, waitErr := process.RunGroup(cmd)
	if startErr != nil || waitErr != nil {
		return nil
	}
	var entries []claudeEntry
	if json.Unmarshal(out, &entries) != nil {
		return nil
	}
	return entries
}

// Concurrent inventory and inspection share only an in-flight read of this account.
func (s *Service) claudeList(ctx context.Context, profile agentruntime.Profile) []claudeEntry {
	result := s.claudeLists.DoChan(profile.Home+"\x00"+profile.ClaudeConfigDir, func() (any, error) {
		return readClaudeList(context.WithoutCancel(ctx), profile), nil
	})
	select {
	case r := <-result:
		return r.Val.([]claudeEntry)
	case <-ctx.Done():
		return nil
	}
}

type claudeTarget struct {
	profile agentruntime.Profile
	thread  string
}

func (s *Service) claudeTarget(ctx context.Context, row sessions.Session) claudeTarget {
	a := row.Agent
	if a == nil || a.Provider != agentruntime.ProviderClaude || a.WorkerSocket != "" || row.Connection != nil || row.ActiveProcessFailed() {
		return claudeTarget{}
	}
	profile, ok := s.sessions.Profile(a.Profile)
	if !ok || profile.Provider != agentruntime.ProviderClaude {
		return claudeTarget{}
	}
	thread, _ := agentruntime.ClaudeProcessSelection(ctx, map[string]string{"CLAUDE_CONFIG_DIR": profile.Home}, a.PID)
	return claudeTarget{profile, thread}
}

// ClaudeThread reads the conversation currently selected by this foreground.
func (s *Service) ClaudeThread(ctx context.Context, row sessions.Session) string {
	return s.claudeTarget(ctx, row).thread
}

// A PID with two entries is ambiguous, even if just one names the selected conversation.
func claudeSession(entries []claudeEntry, pid process.PID, thread string) claudeEntry {
	if thread == "" {
		return claudeEntry{}
	}
	var entry claudeEntry
	for _, e := range entries {
		if e.PID != pid {
			continue
		}
		if entry.PID != 0 || e.Kind != "interactive" || e.SessionID != thread {
			return claudeEntry{}
		}
		entry = e
	}
	return entry
}

func (read *reading) applyClaude(entry claudeEntry) {
	read.source = api.SourceClaude
	var request api.Interaction
	switch entry.Status {
	case "busy":
		read.activity = api.ActivityWorking
	case "idle":
		read.activity = api.ActivityIdle
	case "waiting":
		switch entry.WaitingFor {
		case "permission prompt", "sandbox request":
			request = api.InteractionPermission
		case "input needed", "worker request":
			request = api.InteractionInput
		default:
			if !read.interaction.Request() && read.interaction != api.InteractionMenu {
				read.interaction = api.InteractionUnknown
			}
		}
	default:
		read.reason = api.ReasonProviderStatusFailed
		read.rules = append(read.rules, "claude.provider.unavailable")
		return
	}
	read.rules = append(read.rules, "claude.provider."+entry.Status)
	if request == "" {
		return
	}
	read.rules = append(read.rules, "claude.provider."+string(request))
	if !read.interaction.Request() {
		read.interaction = request
		return
	}
	if request == read.interaction || request == api.InteractionInput && (read.interaction == api.InteractionQuestion || entry.WaitingFor == "worker request") {
		return
	}
	read.interaction = api.InteractionInput
	read.reason = api.ReasonProviderConflict
	read.rules = append(read.rules, "claude.provider.screen_conflict")
}
