package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

// Provider identity: the usage-history account menu carries the plain label;
// clients put the provider beside it.
func TestUsageHistoryAccountsCarryPlainLabels(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(config, []byte(hostconfig.DefaultYAML), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := fleet.Open(fleet.Options{Directory: dir, ConfigPath: config, HandlePath: filepath.Join(dir, "machine"), ObserverPath: filepath.Join(dir, "observer"), Name: "fixture", Home: dir, LoginShell: "/bin/bash"})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	parsed, err := hostconfig.Parse([]byte(`version: 1
profiles:
  - {name: personal, command: codex, provider: codex}
  - {name: work2, label: work 2, command: codex-work2, provider: codex, home: ~/.codex-work2}
  - {name: claude-work, label: work, command: claude-work, provider: claude}
  - {name: build, command: make}
`))
	if err != nil {
		t.Fatal(err)
	}
	settings, err := hostconfig.Resolve(parsed, "fixture", dir, "/bin/bash")
	if err != nil {
		t.Fatal(err)
	}
	host, _ := machine.Parse("mh-" + strings.Repeat("c", 32))
	dirs, err := workdir.New(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := sessions.New(sessions.Config{TmuxPath: "/bin/false", SocketName: "usage", Machine: host, Workdir: dirs, CheckpointPath: filepath.Join(dir, "workspace.json")})
	if err != nil {
		t.Fatal(err)
	}
	if !manager.ApplySettings(t.Context(), agentruntime.ResolveProfiles(settings, dir), settings.Shell, "") {
		t.Fatal("settings not applied")
	}
	g := Gateway{stateDir: dir, fleet: f, sessions: manager}
	w := httptest.NewRecorder()
	g.readUsageHistory(w, httptest.NewRequest(http.MethodGet, api.UsageHistoryPath+"?days=7", nil))
	var page api.UsageHistory
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
		t.Fatalf("usage history: %d %s", w.Code, w.Body)
	}
	labels := []string{}
	for _, a := range page.Accounts {
		labels = append(labels, a.Label)
	}
	if want := []string{"personal", "work 2", "work"}; !slices.Equal(labels, want) {
		t.Fatalf("account labels: want %q, got %q", want, labels)
	}
}
