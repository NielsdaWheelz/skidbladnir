package quota

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
)

var (
	errClaudeAuth      = errors.New("claude quota login unverified")
	errClaudeFailed    = errors.New("claude quota control read failed")
	errClaudeUnchanged = errors.New("claude quota measurement did not refresh")
)

func nativeClaude(home string) string {
	target, err := filepath.EvalSymlinks(filepath.Join(home, ".local", "bin", "claude"))
	if err != nil {
		return ""
	}
	versions, err := filepath.EvalSymlinks(filepath.Join(home, ".local", "share", "claude", "versions"))
	if err != nil || filepath.Dir(target) != versions {
		return ""
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return ""
	}
	return target
}

// Team logins run under their own server-managed policy. Host and hybrid
// policy are outside the native usage read on both plan types.
func claudePolicyAllowed(dir, username string, plan claudePlan) bool {
	admin := "/etc/claude-code"
	paths := []string{filepath.Join(dir, "state", "hybrid-settings.json")}
	if plan != teamPlan {
		paths = append(paths, filepath.Join(dir, "remote-settings.json"))
	}
	if runtime.GOOS == "darwin" {
		admin = "/Library/Application Support/ClaudeCode"
		const prefs = "/Library/Managed Preferences"
		const domain = "com.anthropic.claudecode.plist"
		paths = append(paths, filepath.Join(prefs, domain), filepath.Join(prefs, username, domain))
	}
	paths = append(paths, filepath.Join(admin, "managed-settings.json"), filepath.Join(admin, "managed-mcp.json"))
	for _, p := range paths {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	entries, err := os.ReadDir(filepath.Join(admin, "managed-settings.d"))
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") && !strings.HasPrefix(entry.Name(), ".") {
			return false
		}
	}
	return true
}

func (s ClaudeSample) sameLogin(other ClaudeSample) bool {
	return s.ReadState == "ok" && other.ReadState == "ok" && s.Reading.Account == other.Reading.Account &&
		s.organization == other.organization && s.plan == other.plan && s.path == other.path
}

// A fresh sample satisfies demand. A zero start otherwise permits the next home.
func refreshClaude(parent context.Context, profile agentruntime.Profile, expected ClaudeSample, current func() bool) (started time.Time, fresh bool, err error) {
	home, err := os.UserHomeDir()
	if err != nil || expected.plan == unsupportedPlan || expected.organization == "" {
		return started, false, nil
	}
	info, err := os.Stat(profile.Home)
	if err != nil || !info.IsDir() {
		return started, false, nil
	}
	owner, err := user.Current()
	if err != nil || !claudePolicyAllowed(profile.Home, owner.Username, expected.plan) {
		return started, false, nil
	}
	target := nativeClaude(home)
	if target == "" {
		return started, false, nil
	}
	env := []string{"HOME=" + home, "USER=" + owner.Username, "PATH=/usr/bin:/bin", "DISABLE_AUTOUPDATER=1"}
	if profile.ClaudeConfigDir != "" {
		env = append(env, "CLAUDE_CONFIG_DIR="+profile.ClaudeConfigDir)
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	before := ReadClaudeProfile(profile)
	if !expected.sameLogin(before) || !current() {
		return started, false, nil
	}
	var login struct {
		LoggedIn         bool      `json:"loggedIn"`
		AuthMethod       string    `json:"authMethod"`
		APIProvider      string    `json:"apiProvider"`
		SubscriptionType string    `json:"subscriptionType"`
		ConfigDirectory  string    `json:"configDirectory"`
		OrgID            string    `json:"orgId"`
		LoginExpiresAt   time.Time `json:"loginExpiresAt"`
	}
	dir := profile.ClaudeConfigDir
	if dir == "" {
		dir = filepath.Join(home, ".claude")
	}
	err = claudeCommand(ctx, target, env, func(stdin io.WriteCloser, stdout io.Reader) error {
		if err := stdin.Close(); err != nil {
			return err
		}
		auth, err := io.ReadAll(stdout)
		if err != nil {
			return err
		}
		return json.Unmarshal(auth, &login)
	}, "--safe-mode", "--restricted", "auth", "status")
	if err != nil ||
		!login.LoggedIn || login.AuthMethod != "claude.ai" || login.APIProvider != "firstParty" ||
		quotaPlan(login.SubscriptionType) != before.plan ||
		login.ConfigDirectory != dir || login.OrgID != expected.organization || !login.LoginExpiresAt.After(time.Now()) {
		return started, false, errClaudeAuth
	}
	before = ReadClaudeProfile(profile)
	if !expected.sameLogin(before) || !claudePolicyAllowed(profile.Home, owner.Username, before.plan) || !current() || ctx.Err() != nil {
		return started, false, nil
	}
	if before.freshAt(time.Now()) {
		return started, true, nil
	}
	started = time.Now()
	err = claudeCommand(ctx, target, env, func(stdin io.WriteCloser, stdout io.Reader) error {
		return claudeUsageExchange(stdin, stdout, login.SubscriptionType)
	}, "--safe-mode", "--restricted", "--strict-mcp-config", "--no-session-persistence", "--tools", "", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json", "--print")
	if err != nil {
		return started, false, err
	}
	after := ReadClaudeProfile(profile)
	if !before.sameLogin(after) || !after.FetchedAt.After(before.FetchedAt) || !after.freshAt(time.Now()) || !current() {
		return started, false, errClaudeUnchanged
	}
	return started, true, nil
}
