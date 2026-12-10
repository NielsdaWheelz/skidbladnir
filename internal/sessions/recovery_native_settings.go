package sessions

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// A fresh wrapper can witness its own invocation. Older wrappers did not
// publish those fields, but the kernel can still supply the actual invocation
// on the enrolled foreground, including the original explicit permission.
func (m *Manager) recoveryNativeSettings(server tmux.ServerIdentity, p tmux.PaneProcess, profile agentruntime.Profile, s *RecoverySelection, env map[string]string, born bool) {
	fg := s.Foreground
	var birth agentBirth
	if born {
		birth, _ = m.readBirth(p.Generation)
		r := birth.Receipt
		if r.Interface != api.LaunchNative || r.State != "created" || r.Target == nil || r.Target.PaneID != p.PaneID ||
			r.Target.IdentityToken != server.SessionToken(r.Target.TmuxID) || r.Open == nil || r.Open.Generation != p.Generation ||
			birth.Account != s.Account || birth.Settings == nil || birth.Settings.Profile != string(s.Profile) {
			born = false
		} else if _, ok := birth.codexBirthBinding(); ok && birth.Settings.NativeCodexExplicitBypass {
			held, err := m.readWriter(*birth.Conversation)
			dispatch, _ := m.nativeCodexRoute(p.Generation)
			if err == nil && held.NativeGeneration == p.Generation && held.PID == fg.PID && held.Start == fg.StartIdentity &&
				dispatch.PID == fg.PID && dispatch.ExplicitBypass {
				s.SettingsLaunch = p.Generation
				return
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	switch s.Provider {
	case agentruntime.ProviderCodex:
		if _, ok := installedCodexRoute(home, profile.Command, profile.Home); !ok {
			return
		}
	case agentruntime.ProviderClaude:
		if !installedClaudeRecoveryRoute(home, profile, fg) {
			return
		}
	default:
		return
	}
	cwd := env["SKID_NATIVE_CWD"]
	if env["SKID_NATIVE_RECEIVER_PID"] == strconv.Itoa(int(fg.PID)) && env["SKID_NATIVE_PROFILE"] == profile.Command && validWorkspacePath(cwd) {
		if born && birth.Conversation == nil && birth.Settings.CWD == cwd &&
			env["SKID_NATIVE_ARGV_SHA256"] == nativeArgvDigest(nativeProfileArguments(profile, birth.Settings.Model, birth.Settings.Effort)) {
			s.SettingsLaunch = p.Generation
			return
		}
		if env["SKID_NATIVE_ACCESS"] == "explicit-bypass" {
			s.ManualCWD = cwd
			return
		}
	}

	// PWD survives exec. A current cwd alone could be the result of a later
	// chdir. Accept its physical path only while the kernel still agrees.
	if !validWorkspacePath(env["PWD"]) {
		return
	}
	cwd, err = filepath.EvalSymlinks(env["PWD"])
	if err != nil || !validWorkspacePath(cwd) {
		return
	}
	if actual, err := process.ObserveCurrentDirectory(fg.PID, fg); err != nil || actual != cwd {
		return
	}
	image, err := os.Stat(filepath.Join(home, ".local/bin", strings.ToLower(s.Provider.String())))
	if err != nil || !process.SameMappedImage(fg.PID, image) {
		return
	}
	args, err := process.ObserveForegroundArguments(process.PID(p.PID), fg)
	if err != nil || len(args) == 0 {
		return
	}
	invocation, ok := observedRecoveryArguments(s.Provider, args[1:], env["SKID_REPLY_TO"])
	if !ok {
		return
	}
	if born && birth.Conversation == nil && birth.Settings.CWD == cwd && invocation.resume == "" &&
		slices.Equal(nativeProfileArguments(profile, birth.Settings.Model, birth.Settings.Effort), nativeProfileArguments(profile, invocation.model, invocation.effort)) {
		s.SettingsLaunch = p.Generation
		return
	}
	s.ManualCWD, s.ManualModel, s.ManualEffort = cwd, invocation.model, invocation.effort
}

// Both deployed Claude wrappers select the named home and exec the local
// binary. A mutable alias or arbitrary forwarding program cannot attest it.
func installedClaudeRecoveryRoute(home string, profile agentruntime.Profile, fg process.Observation) bool {
	if profile.Command != "claude-work" && profile.Command != "claude-work2" || profile.AuthHome != filepath.Join(home, "."+profile.Command) {
		return false
	}
	wrapper, err := os.ReadFile(filepath.Join(home, "bin", profile.Command))
	if err != nil {
		return false
	}
	pin := sha256.Sum256(wrapper)
	switch hex.EncodeToString(pin[:]) {
	case "bece9b9d0eadc099bb61751699647dc8684020f9e0c2517e251f6d05cdb1a127", "aeb09738ef300055ea1558de8cf29dce487a8cb25f52a473f0e1a2b6d0bbafce":
		image, err := os.Stat(filepath.Join(home, ".local/bin/claude"))
		return err == nil && process.SameMappedImage(fg.PID, image)
	}
	return false
}

type nativeRecoveryInvocation struct {
	model, effort *string
	resume        string
}

// Read only the grammar emitted by the native launch and resume commands.
// Unrepresented options, prompts and inherited permissions cannot be replayed.
func observedRecoveryArguments(provider agentruntime.Provider, args []string, reply string) (nativeRecoveryInvocation, bool) {
	var parsed nativeRecoveryInvocation
	var resume string
	switch provider {
	case agentruntime.ProviderCodex:
		if len(args) >= 3 && args[0] == "--no-daemon" && args[1] == "-c" && reply != "" &&
			!strings.ContainsAny(reply, "\\\"\r\n") && args[2] == "shell_environment_policy.set.SKID_REPLY_TO="+strconv.Quote(reply) {
			args = args[3:]
		}
		if len(args) == 0 || args[0] != "--yolo" && args[0] != "--dangerously-bypass-approvals-and-sandbox" {
			return parsed, false
		}
		resume = "resume"
	case agentruntime.ProviderClaude:
		if len(args) == 0 || args[0] != "--dangerously-skip-permissions" {
			return parsed, false
		}
		resume = "--resume"
	default:
		return parsed, false
	}
	args = args[1:]
	if len(args) >= 2 && args[0] == "--model" && validLaunchOption(args[1], 255) && !strings.HasPrefix(args[1], "-") {
		parsed.model, args = &args[1], args[2:]
	}
	if len(args) >= 2 {
		var effort string
		switch {
		case provider == agentruntime.ProviderCodex && args[0] == "-c":
			raw, ok := strings.CutPrefix(args[1], "model_reasoning_effort=")
			if !ok || json.Unmarshal([]byte(raw), &effort) != nil || raw != strconv.Quote(effort) {
				return nativeRecoveryInvocation{}, false
			}
		case provider == agentruntime.ProviderClaude && args[0] == "--effort":
			effort = args[1]
		}
		if effort != "" && validLaunchOption(effort, 64) && !strings.HasPrefix(effort, "-") {
			parsed.effort, args = &effort, args[2:]
		}
	}
	if len(args) == 2 && args[0] == resume && api.ValidUUID(args[1]) {
		parsed.resume, args = args[1], args[2:]
	}
	return parsed, len(args) == 0
}
