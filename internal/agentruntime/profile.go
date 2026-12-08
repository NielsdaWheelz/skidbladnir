package agentruntime

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
)

type Provider string

const (
	ProviderAntigravity Provider = "Antigravity"
	ProviderCodex       Provider = "Codex"
	ProviderClaude      Provider = "Claude"
)

func (provider Provider) String() string { return string(provider) }

type ProfileKey string

type Profile struct {
	ManagedAntigravity bool // the release router qualified the active personal login path
	NativeAntigravity  bool // applied native status observer enrollment
	NativeAssignment   bool
	NativeUnavailable  string
	ManagedUnavailable string
	localHome          string
	AccountEmail       string
	Key                ProfileKey
	Label              string
	Command            string
	Provider           Provider
	Home               string // canonical; set exactly when Provider is
	AuthHome           string // configured account directory passed to the deployment router
	ClaudeConfigDir    string // exact native keychain selector; empty for the default home
}

// Interfaces describes the launch paths defined for this configured profile.
func (p Profile) Interfaces() []api.LaunchMode {
	switch p.Provider {
	case ProviderAntigravity:
		modes := make([]api.LaunchMode, 0, 2)
		if p.NativeAntigravity {
			modes = append(modes, api.LaunchNative)
		}
		if p.ManagedAntigravity {
			modes = append(modes, api.LaunchManaged)
		}
		return modes
	case ProviderClaude, ProviderCodex:
		return []api.LaunchMode{api.LaunchNative, api.LaunchManaged}
	default:
		return []api.LaunchMode{api.LaunchNative}
	}
}

func (p Profile) Supports(mode api.LaunchMode) bool {
	return slices.Contains(p.Interfaces(), mode)
}

func (p Profile) Placements(mode api.LaunchMode) []api.WorkspacePlacement {
	if !p.Supports(mode) {
		return nil
	}
	if mode == api.LaunchManaged && p.Provider != ProviderAntigravity {
		return []api.WorkspacePlacement{api.PlacementFolder, api.PlacementScratch, api.PlacementWorktree}
	}
	return []api.WorkspacePlacement{api.PlacementFolder}
}

func (p Profile) ExtraDirectories(mode api.LaunchMode) api.ExtraDirectoryCapability {
	if mode == api.LaunchNative {
		return api.ExtraDirectoriesNative
	}
	if mode == api.LaunchManaged && (p.Provider == ProviderCodex || p.Provider == ProviderClaude) {
		return api.ExtraDirectoriesAllowed
	}
	return api.ExtraDirectoriesUnqualified
}

func (p Profile) LaunchAccess(mode api.LaunchMode, levels []string) api.LaunchAccess {
	if mode == api.LaunchNative {
		return api.FixedLaunchAccess(api.AccessProviderSettings)
	}
	if p.Provider == ProviderAntigravity {
		return api.FixedLaunchAccess(api.AccessSandboxedReview)
	}
	return api.SelectableLaunchAccess(levels)
}

// ConfiguredProvider maps an admitted configuration spelling to its public identity.
func ConfiguredProvider(name string) Provider {
	switch name {
	case "antigravity":
		return ProviderAntigravity
	case "codex":
		return ProviderCodex
	case "claude":
		return ProviderClaude
	default:
		return ""
	}
}

// ResolveProfiles builds launch identities from settings this host has already admitted.
// Claude's keychain selector preserves the exact configured directory, even if it is a symlink.
func ResolveProfiles(settings hostconfig.Settings, home string) []Profile {
	profiles := make([]Profile, 0, len(settings.Profiles))
	for _, item := range settings.Profiles {
		profile := Profile{Key: ProfileKey(item.Name), Label: item.Label, Command: item.Command, AccountEmail: item.AccountEmail}
		profile.Provider = ConfiguredProvider(item.Provider)
		if profile.Provider == ProviderAntigravity {
			profile.NativeAntigravity = settings.NativeAntigravity
			profile.NativeUnavailable = settings.AntigravityObserverReason
			profile.localHome = home
		}
		if profile.Provider == "" && item.Provider != "" {
			panic("unadmitted profile provider")
		}
		if profile.Provider == ProviderClaude && item.Home != filepath.Join(home, ".claude") {
			profile.ClaudeConfigDir = item.Home
		}
		if profile.Provider != "" {
			profile.AuthHome = item.Home
			profile.Home = canonicalHome(item.Home)
		}
		profiles = append(profiles, profile)
	}
	return profiles
}

func (p Profile) AntigravityEnrollment() string {
	return hostconfig.AntigravityEnrollment(p.localHome, p.AccountEmail)
}

// MatchProfile is the one same-provider profile whose canonical home the
// environment names (CODEX_HOME or CLAUDE_CONFIG_DIR, else HOME/.codex or
// HOME/.claude), or "" when none or several do.
func MatchProfile(profiles []Profile, provider Provider, environment map[string]string) ProfileKey {
	home := environmentHome(provider, environment)
	if home == "" {
		return ""
	}
	var key ProfileKey
	for _, profile := range profiles {
		if profile.Provider == provider && profile.Home == home {
			if key != "" {
				return ""
			}
			key = profile.Key
		}
	}
	return key
}

func environmentHome(provider Provider, environment map[string]string) string {
	if provider == ProviderAntigravity {
		if !filepath.IsAbs(environment["HOME"]) {
			return ""
		}
		return canonicalHome(filepath.Join(environment["HOME"], ".gemini"))
	}
	name, directory := "CODEX_HOME", ".codex"
	if provider == ProviderClaude {
		name, directory = "CLAUDE_CONFIG_DIR", ".claude"
	}
	home, found := environment[name]
	if !found {
		if !filepath.IsAbs(environment["HOME"]) {
			return ""
		}
		home = filepath.Join(environment["HOME"], directory)
	}
	if !filepath.IsAbs(home) {
		return ""
	}
	return canonicalHome(home)
}

// ObservedAccountScope identifies a native account even when its home matches
// several named launch profiles.
func ObservedAccountScope(provider Provider, environment map[string]string) (string, error) {
	return AccountScope(Profile{Provider: provider, Home: environmentHome(provider, environment)})
}

func canonicalHome(home string) string {
	canonical, err := filepath.EvalSymlinks(home)
	if err == nil {
		return canonical
	}
	return filepath.Clean(home)
}

func CodexEndpoint(profile Profile) string {
	return filepath.Join(profile.Home, "app-server-control", "app-server-control.sock")
}

func AccountScope(profile Profile) (string, error) {
	if profile.Provider == "" || profile.Home == "" {
		return "", errors.New("profile omits account home")
	}
	home, err := filepath.EvalSymlinks(profile.Home)
	if err != nil {
		return "", err
	}
	profile.Home = home
	return ConfiguredAccountScope(profile), nil
}

// ActiveAntigravityScope identifies the stock login home without asserting
// which Google account is using it. Native and delegated scopes name an account.
func ActiveAntigravityScope(profile Profile) (string, error) {
	if profile.Provider != ProviderAntigravity {
		return "", errors.New("not an antigravity profile")
	}
	home, err := filepath.EvalSymlinks(profile.Home)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("Antigravity\x00"+home))), nil
}

// ConfiguredAccountScope identifies the canonical home already admitted in
// profile. It does not establish that the home is still present.
func ConfiguredAccountScope(profile Profile) string {
	identity := string(profile.Provider) + "\x00" + profile.Home
	if profile.Provider == ProviderAntigravity {
		identity += "\x00" + strings.ToLower(profile.AccountEmail)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}
