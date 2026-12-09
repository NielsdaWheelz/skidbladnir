package sessions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

func TestManagedRecoveryUsesTheExactAntigravityHomeAndChat(t *testing.T) {
	home := t.TempDir()
	profile := agentruntime.Profile{Key: "antigravity-personal", Command: "agy", Provider: agentruntime.ProviderAntigravity,
		Home: home, AuthHome: home, AccountEmail: "owner@example.invalid", ManagedAntigravity: true}
	account, err := agentruntime.ActiveAntigravityScope(profile)
	if err != nil {
		t.Fatal(err)
	}
	saved := api.AgentConversation{Provider: "Antigravity", Account: account, Thread: api.NewUUID()}
	native := api.NewUUID()
	catalog := filepath.Join(home, "catalog")
	if err := os.WriteFile(catalog, fmt.Appendf(nil, "#!/bin/sh\nprintf '%%s\\n' '{\"app\":\"%s\",\"native\":\"%s\"}'\n", saved.Thread, native), 0700); err != nil {
		t.Fatal(err)
	}
	m := &Manager{workerExecutable: catalog}
	m.settings.Store(&runtimeSettings{byKey: map[agentruntime.ProfileKey]agentruntime.Profile{profile.Key: profile}})
	settings := RecoveryLaunchSettings{Profile: string(profile.Key), CWD: home, ActiveAntigravity: true,
		RecoveryRouteDigest: launchRouteDigest(api.LaunchManaged, profile, account, "")}
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	generation := api.NewUUID()
	permit, request, err := m.PrepareRecoveryAgent(t.Context(), key, generation, api.LaunchManaged, saved, native, RecoveryTitle{}, settings)
	if err != nil || !permit.Background || permit.Conversation == nil || *permit.Conversation != saved || permit.NativeThread != native ||
		permit.RecoverySettings == nil || !permit.RecoverySettings.ActiveAntigravity || request.ExpectedAccount != account || request.RunAs != nil {
		t.Fatalf("exact private recovery was not admitted without interactive authority: %+v, %+v, %v", permit, request, err)
	}
	request.RunAs = api.UseSelectedLogin()
	if _, err := m.PrepareLifecycleAgent(t.Context(), key.Incarnation, generation, request, true, false); !errors.Is(err, ErrAgentLaunchProtocol) {
		t.Fatalf("ordinary background launch borrowed interactive authority: %v", err)
	}
	if _, err := m.CreateLifecycleAgent(t.Context(), permit, request, group.Label{}); !errors.Is(err, ErrAgentLaunchProtocol) {
		t.Fatalf("dispatch accepted public selected-login authority on a background request: %v", err)
	}
	for _, changed := range []struct {
		mode   api.LaunchMode
		saved  api.AgentConversation
		native string
	}{
		{api.LaunchManaged, saved, ""},
		{api.LaunchManaged, saved, api.NewUUID()},
		{api.LaunchManaged, api.AgentConversation{Provider: saved.Provider, Account: saved.Account, Thread: native}, native},
		{api.LaunchNative, saved, native},
	} {
		if _, _, err := m.PrepareRecoveryAgent(t.Context(), key, generation, changed.mode, changed.saved, changed.native, RecoveryTitle{}, settings); err == nil {
			t.Fatalf("different or incomplete recovery admitted: %+v", changed)
		}
	}
	profile.Home = t.TempDir()
	m.settings.Store(&runtimeSettings{byKey: map[agentruntime.ProfileKey]agentruntime.Profile{profile.Key: profile}})
	if _, _, err := m.PrepareRecoveryAgent(t.Context(), key, generation, api.LaunchManaged, saved, native, RecoveryTitle{}, settings); err == nil {
		t.Fatal("same profile name authorized a different folder")
	}
}
