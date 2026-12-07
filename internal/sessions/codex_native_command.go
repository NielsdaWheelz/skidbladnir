package sessions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The deployed wrapper sets account, memory profile and pane peer identity
// before its final exec. Its absolute stock path is part of that contract.
// Preserve shell alias options only when the initialized shell can identify
// the same wrapper. Arbitrary functions and forwarding programs cannot prove
// which executable will arbitrate a selected thread.
func (m *Manager) qualifiedCodexResume(ctx context.Context, profile agentruntime.Profile, ti TerminalInput, native string) (string, error) {
	setup := newSessionError(ErrorProfileUnknown, "the selected codex command has no verified native writer protocol")
	if ctx.Err() != nil || !api.ValidUUID(native) || !filepath.IsAbs(m.launchRouter) {
		return "", setup
	}
	switch profile.Command {
	case "codex", "codex-work", "codex-work2":
	default:
		return "", setup
	}
	owner, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(owner) {
		return "", setup
	}
	enrolled := profile.AuthHome
	if enrolled == "" {
		enrolled = profile.Home
	}
	account, err := filepath.EvalSymlinks(enrolled)
	if err != nil {
		return "", setup
	}
	expected, err := filepath.EvalSymlinks(filepath.Join(owner, "."+profile.Command))
	if err != nil || account != expected {
		return "", setup
	}

	path := filepath.Join(owner, "bin", profile.Command)
	wrapper, err := os.ReadFile(path)
	if err != nil {
		return "", setup
	}
	normalized := bytes.ReplaceAll(wrapper, []byte(owner), []byte("@HOME@"))
	if fmt.Sprintf("%x", sha256.Sum256(normalized)) != "530a6d8529fc6d15d2d3ee79f096e79b3b61f668af75141122acbb68ddeb5e7c" {
		return "", setup
	}
	helper := filepath.Join(owner, ".local/share/dev-server/skid-agent-launch")
	forwarding, err := os.ReadFile(helper)
	const forwardingDigest = "296e9613509a29811b7ce7973afe72ad1dd7a016984b26480c1cfe06125414aa"
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(forwarding)) != forwardingDigest {
		return "", setup
	}
	digest := m.qualifiedCodexDigest(filepath.Join(owner, ".local/bin/codex"), 0)
	if digest == "" {
		return "", setup
	}
	configured, err := nativeProfileCommand(profile, ti.Model, ti.Effort)
	if err != nil {
		return "", err
	}
	args := []string{m.launchRouter, "launch-codex-resume", profile.Command, account, digest,
		fmt.Sprintf("%x", sha256.Sum256(wrapper)), forwardingDigest}
	for i, arg := range args {
		args[i] = quoteLaunchArgument(arg)
	}
	// These two lookups must run in the pane after normal interactive setup.
	// Query the executable ignoring aliases; report any shell function as opaque.
	name := quoteLaunchArgument(profile.Command)
	physical := `"$(if ! builtin typeset -f ` + name + ` >/dev/null 2>&1; then if [[ -n ${ZSH_VERSION:-} ]]; then builtin whence -p ` + name + `; else builtin type -P ` + name + `; fi; fi)"`
	alias := `"$(builtin alias ` + name + ` 2>/dev/null)"`
	return "builtin exec " + strings.Join(args, " ") + " " + physical + " " + alias +
		strings.TrimPrefix(configured, profile.Command) + " resume " + quoteLaunchArgument(native), nil
}
