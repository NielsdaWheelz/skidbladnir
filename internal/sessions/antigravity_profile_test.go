package sessions

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
)

func TestAntigravityQualificationAndStartShareHostChecks(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	ctx := context.Background()
	write := func(name, content string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	router, err := os.ReadFile("../../deployment/providers/skid-agent-launch")
	if err != nil {
		t.Fatal(err)
	}
	manager := &Manager{
		launchRouter: write("release/providers/skid-agent-launch", string(router), 0700),
		workerExecutable: write("release/managed/bin/skid-managed-worker", `#!/bin/sh
test "$1" = --check-executable || exit 1
case "$*" in
  *--agy-account*) exit 86 ;;
  *--workspace*) exit 85 ;;
esac
test -f "$HOME/.gemini/settings-ready" || exit 83
`, 0700),
	}
	write(".local/bin/agy", "native test executable", 0700)
	write("bin/agy", "", 0700)
	write(".local/share/dev-server/agy-observer", "#!/bin/sh\ntest \"$1\" = check\n", 0700)
	cfg := hostconfig.Config{Profiles: []hostconfig.Profile{
		{Name: "antigravity-personal", Command: "agy", Provider: "antigravity", AccountEmail: "owner@example.invalid"},
	}}
	qualify := func() agentruntime.Profile {
		t.Helper()
		settings, err := hostconfig.Resolve(cfg, "test-host", home, "/bin/bash")
		if err != nil {
			t.Fatal(err)
		}
		settings.NativeAntigravity = true
		profiles, _ := manager.qualifyProfiles(ctx, agentruntime.ResolveProfiles(settings, home))
		if len(profiles) != 1 || profiles[0].Key != "antigravity-personal" {
			t.Fatalf("lost the fleet declaration: %+v", profiles)
		}
		return profiles[0]
	}
	profile := qualify()
	if len(profile.Interfaces()) != 0 || profile.NativeUnavailable != "enrollment_missing" || profile.ManagedUnavailable != "enrollment_missing" {
		t.Fatalf("unenrolled host: %+v", profile)
	}
	write(".config/dev-server/skidbladnir-agy-account", "owner@example.invalid\n", 0600)
	if err := os.Mkdir(filepath.Join(home, ".gemini"), 0700); err != nil {
		t.Fatal(err)
	}
	profile = qualify()
	if !profile.Supports(api.LaunchNative) || profile.Supports(api.LaunchManaged) || profile.ManagedUnavailable != "settings_missing" {
		t.Fatalf("native only: %+v", profile)
	}
	write(".gemini/settings-ready", "", 0600)
	profile = qualify()
	if !profile.Supports(api.LaunchNative) || !profile.Supports(api.LaunchManaged) {
		t.Fatalf("both modes: %+v", profile)
	}
	t.Setenv("SKID_AGY_RESEARCH_HELPER", write("agy-research", "#!/bin/sh\nexit 0\n", 0700))
	if nativeResearchAvailable() {
		write("provider-runtime-agy-assignment", `#!/bin/sh
test "$#" = 2 && test "$1" = --check-assignment-home && test "$2" = "$HOME/.gemini" || exit 1
printf '%s\n' "$SKID_ASSIGNMENT_TEST_READER_PIN"
`, 0700)
		t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("SKID_ASSIGNMENT_TEST_READER_PIN", api.BriefSHA256("native test executable"))
		if profile = qualify(); !profile.NativeAssignment {
			t.Fatalf("matching stock and reader pins: %+v", profile)
		}
		t.Setenv("SKID_ASSIGNMENT_TEST_READER_PIN", api.BriefSHA256("other native executable"))
		if profile = qualify(); profile.NativeAssignment || !profile.Supports(api.LaunchNative) {
			t.Fatalf("reader mismatch must disable only assignments: %+v", profile)
		}
	}
	if _, _, err := manager.qualifiedLaunchCommands(ctx, profile, home, api.AgentLaunchRequest{RunAs: api.UseSelectedLogin()}, ""); err == nil || err.Error() != "workspace_untrusted" {
		t.Fatalf("interactive workspace refusal: %v", err)
	}
	if _, _, err := manager.qualifiedLaunchCommands(ctx, profile, home, api.AgentLaunchRequest{}, ""); err == nil || err.Error() != "account_unverified" {
		t.Fatalf("unattended refusal: %v", err)
	}
	write(".local/share/dev-server/agy-observer", "#!/bin/sh\nexit 87\n", 0700)
	profile = qualify()
	if profile.Supports(api.LaunchNative) || !profile.Supports(api.LaunchManaged) || profile.NativeUnavailable != "observer_conflict" {
		t.Fatalf("managed only: %+v", profile)
	}
	write(".config/dev-server/skidbladnir-agy-account", "different@example.invalid\n", 0600)
	if _, err := manager.qualifiedProfile(ctx, profile, false, []string{"--agy-active"}); err == nil || err.Error() != "enrollment_mismatch" {
		t.Fatalf("launch accepted a changed enrollment: %v", err)
	}
}
