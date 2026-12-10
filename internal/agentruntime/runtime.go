package agentruntime

import (
	"os"
	"path/filepath"
	"strings"

	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// Agent is a recognized local provider process: what Classify proves from one
// foreground sample, plus the profile sessions attributes from its environment
// ("" until attributed; Classify never sets it).
type Agent struct {
	Provider         Provider
	PID              processinfo.PID
	StartIdentity    processinfo.StartIdentity
	CandidateProfile ProfileKey // home match awaiting native account evidence
	Profile          ProfileKey
	WorkerSocket     string
}

// ManagedForeground recognizes the provider worker's own process environment.
// The installation owner additionally proves the socket belongs to its state.
func ManagedForeground(foreground processinfo.Observation, environment map[string]string) (Agent, bool) {
	provider := Provider(environment["SKID_MANAGED_PROVIDER"])
	socket := environment["SKID_MANAGED_SOCKET"]
	if !filepath.IsAbs(socket) || (provider != ProviderCodex && provider != ProviderClaude) {
		return Agent{}, false
	}
	return Agent{Provider: provider, PID: foreground.PID, StartIdentity: foreground.StartIdentity, WorkerSocket: socket}, true
}

// Classify recognizes a provider from one foreground sample: an executable
// at the stock agy path, named codex or claude, or directly inside claude's canonical versions
// directory, which outranks the name. The directory is resolved per call, so
// one created after start is recognized.
func Classify(observation processinfo.Observation) (Agent, bool) {
	var provider Provider
	switch observation.ExecutableBase() {
	case "codex":
		provider = ProviderCodex
	case "claude":
		provider = ProviderClaude
	}
	if home, err := os.UserHomeDir(); err == nil && !strings.HasSuffix(observation.Executable, " (deleted)") {
		switch {
		case observation.Executable == canonicalHome(filepath.Join(home, ".local/bin/agy")):
			provider = ProviderAntigravity
		case filepath.Dir(observation.Executable) == canonicalHome(filepath.Join(home, ".local/share/claude/versions")):
			provider = ProviderClaude
		}
	}
	if provider == "" {
		return Agent{}, false
	}
	return Agent{Provider: provider, PID: observation.PID, StartIdentity: observation.StartIdentity}, true
}

// NativeClaudeExecutable resolves the installed stock Claude binary.
func NativeClaudeExecutable(home string) string {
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
