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
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// The deployed wrapper sets account, memory profile and pane peer identity
// before its final exec. Its absolute stock path is part of that contract.
// Preserve shell alias options only when the initialized shell can identify
// the same wrapper. Arbitrary functions and forwarding programs cannot prove
// which executable will arbitrate a selected thread.
func (m *Manager) qualifiedCodexResume(ctx context.Context, profile agentruntime.Profile, ti TerminalInput, native string) (command, image string, err error) {
	setup := newSessionError(ErrorProfileUnknown, "the selected codex command has no verified native writer protocol")
	if ctx.Err() != nil || !api.ValidUUID(native) || !filepath.IsAbs(m.launchRouter) {
		return "", "", setup
	}
	owner, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(owner) {
		return "", "", setup
	}
	enrolled := profile.AuthHome
	if enrolled == "" {
		enrolled = profile.Home
	}
	account, err := filepath.EvalSymlinks(enrolled)
	if err != nil {
		return "", "", setup
	}
	route, ok := installedCodexRoute(owner, profile.Command, account)
	if !ok {
		return "", "", setup
	}
	if m.codexReceiverImage == "" {
		return "", "", setup
	}
	digest := m.codexWriterDigest(ctx, filepath.Join(owner, ".local/bin/codex"), 0, "")
	if digest != m.codexReceiverImage {
		return "", "", setup
	}
	configured, err := nativeProfileCommand(profile, ti.Model, ti.Effort)
	if err != nil {
		return "", "", err
	}
	args := []string{m.launchRouter, route.operation, profile.Command, account, digest, route.wrapper, route.forwarder}
	if route.record != "" {
		args = append(args, route.record, route.sourceAccount)
	}
	for i, arg := range args {
		args[i] = quoteLaunchArgument(arg)
	}
	// These two lookups must run in the pane after normal interactive setup.
	// Query the executable ignoring aliases; report any shell function as opaque.
	name := quoteLaunchArgument(profile.Command)
	physical := `"$(if ! builtin typeset -f ` + name + ` >/dev/null 2>&1; then if [[ -n ${ZSH_VERSION:-} ]]; then builtin whence -p ` + name + `; else builtin type -P ` + name + `; fi; fi)"`
	alias := `"$(builtin alias ` + name + ` 2>/dev/null)"`
	return "builtin exec " + strings.Join(args, " ") + " " + physical + " " + alias +
		strings.TrimPrefix(configured, profile.Command) + " resume " + quoteLaunchArgument(native), digest, nil
}

type codexRouteProof struct {
	operation, wrapper, forwarder, record, sourceAccount string
}

// Dev-server owns how its shell profiles select an account, forward arguments
// and establish memory and peer identity. Its installer records the source
// bytes it published. Keep the already-enrolled route for pre-record hosts.
func installedCodexRoute(home, command, account string) (codexRouteProof, bool) {
	if !sessionNamePattern.MatchString(command) {
		return codexRouteProof{}, false
	}
	wrapper, err := os.ReadFile(filepath.Join(home, "bin", command))
	if err != nil {
		return codexRouteProof{}, false
	}
	proof := codexRouteProof{wrapper: fmt.Sprintf("%x", sha256.Sum256(wrapper))}
	dir := filepath.Join(home, ".local/share/dev-server")
	body, err := os.ReadFile(filepath.Join(dir, "codex-resume-route.json"))
	var expectedAccount, helper string
	switch {
	case err == nil:
		var route struct {
			Executable      string            `json:"executable"`
			Forwarder       string            `json:"forwarder"`
			WrapperSHA256   string            `json:"wrapperSHA256"`
			ForwarderSHA256 string            `json:"forwarderSHA256"`
			Accounts        map[string]string `json:"accounts"`
		}
		helper = filepath.Join(dir, "ai-native-launch")
		if strictjson.Decode(body, &route) != nil ||
			route.Executable != filepath.Join(home, ".local/bin/codex") || route.Forwarder != helper ||
			route.WrapperSHA256 != proof.wrapper || !api.ValidSHA256(route.ForwarderSHA256) {
			return codexRouteProof{}, false
		}
		expectedAccount = route.Accounts[command]
		proof.sourceAccount = expectedAccount
		proof.operation, proof.forwarder, proof.record = "launch-codex-resume-installed", route.ForwarderSHA256, fmt.Sprintf("%x", sha256.Sum256(body))
	case os.IsNotExist(err):
		switch command {
		case "codex", "codex-work", "codex-work2":
		default:
			return codexRouteProof{}, false
		}
		if fmt.Sprintf("%x", sha256.Sum256(bytes.ReplaceAll(wrapper, []byte(home), []byte("@HOME@")))) != "530a6d8529fc6d15d2d3ee79f096e79b3b61f668af75141122acbb68ddeb5e7c" {
			return codexRouteProof{}, false
		}
		expectedAccount, helper = filepath.Join(home, "."+command), filepath.Join(dir, "skid-agent-launch")
		proof.operation, proof.forwarder = "launch-codex-resume", "296e9613509a29811b7ce7973afe72ad1dd7a016984b26480c1cfe06125414aa"
	default:
		return codexRouteProof{}, false
	}
	if !validWorkspacePath(expectedAccount) {
		return codexRouteProof{}, false
	}
	selected, err := filepath.EvalSymlinks(expectedAccount)
	if err != nil || selected != account {
		return codexRouteProof{}, false
	}
	forwarding, err := os.ReadFile(helper)
	return proof, err == nil && fmt.Sprintf("%x", sha256.Sum256(forwarding)) == proof.forwarder
}
