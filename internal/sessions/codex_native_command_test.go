package sessions

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestInstalledCodexRouteBindsProfileAndForwarders(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	profile := "codex-team"
	account := filepath.Join(home, "team-account")
	dir := filepath.Join(home, ".local/share/dev-server")
	for _, path := range []string{dir, account, filepath.Join(home, "bin"), filepath.Join(home, ".local/bin")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	wrapper, helper := filepath.Join(home, "bin", profile), filepath.Join(dir, "ai-native-launch")
	for _, path := range []string{wrapper, helper} {
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	hash := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	record, err := json.Marshal(map[string]any{
		"executable": filepath.Join(home, ".local/bin/codex"), "forwarder": helper,
		"wrapperSHA256": hash(profile), "forwarderSHA256": hash("ai-native-launch"),
		"accounts": map[string]string{profile: account},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "codex-resume-route.json"), record, 0600); err != nil {
		t.Fatal(err)
	}
	if route, ok := installedCodexRoute(home, profile, account); !ok || route.operation != "launch-codex-resume-installed" || route.record != hash(string(record)) {
		t.Fatal("installed profile unavailable")
	}
	if _, ok := installedCodexRoute(home, profile, home); ok {
		t.Fatal("accepted a different account")
	}
	t.Setenv("HOME", home)
	stock := filepath.Join(home, ".local/bin/codex")
	checker := filepath.Join(home, "managed-worker")
	for path, body := range map[string]string{stock: "#!/bin/sh\nexit 92\n", checker: "#!/bin/sh\nprintf 'codex-writer-locks/1\\n'\n"} {
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	selected := api.NewUUID()
	m := &Manager{launchRouter: filepath.Join(home, "router"), workerExecutable: checker}
	command, image, err := m.qualifiedCodexResume(t.Context(), agentruntime.Profile{Command: profile, Home: account, Provider: agentruntime.ProviderCodex}, TerminalInput{}, selected)
	if err != nil || !api.ValidSHA256(image) || !strings.HasSuffix(command, " resume "+quoteLaunchArgument(selected)) {
		t.Fatalf("stock exact resume without a pinned patched receiver = %q, %q, %v", command, image, err)
	}
	if err := os.WriteFile(wrapper, []byte("different forwarding program"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, ok := installedCodexRoute(home, profile, account); ok {
		t.Fatal("accepted a replaced wrapper")
	}
}
