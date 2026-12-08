package sessions

import (
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestExactLaunchRecoveryAcrossProviderUpdates(t *testing.T) {
	profile := agentruntime.Profile{Provider: agentruntime.ProviderCodex, Command: "codex-work2", Home: "/accounts/work2", AuthHome: "/home/user/.codex-work2"}
	model, effort := "model", "high"
	for _, mode := range []api.LaunchMode{api.LaunchNative, api.LaunchManaged} {
		t.Run(string(mode), func(t *testing.T) {
			native := ""
			if mode == api.LaunchNative {
				native = "saved-thread"
			}
			old := agentLaunchSettings{
				Profile: "work2", CWD: "/project", Model: &model, Effort: &effort, AdditionalDirectories: []string{"/shared"},
				CommandDigest: "original installation", RouteDigest: launchRouteDigest(mode, profile, "account", native),
			}
			current := old
			current.CommandDigest = "updated installation"
			if !old.matches(current) {
				t.Fatal("an updated installation with the same launch choices must reopen")
			}
			changes := []func(*agentLaunchSettings){
				func(s *agentLaunchSettings) { s.Model = nil },
				func(s *agentLaunchSettings) { s.Effort = nil },
				func(s *agentLaunchSettings) { s.CWD = "/other" },
				func(s *agentLaunchSettings) { s.AdditionalDirectories = nil },
				func(s *agentLaunchSettings) { s.OneLaunchWorkspaceTrust = true },
				func(s *agentLaunchSettings) { s.PendingCheckout = true },
				func(s *agentLaunchSettings) { s.AutoCompactWindow = 400000 },
				func(s *agentLaunchSettings) { s.ActiveAntigravity = true },
				func(s *agentLaunchSettings) {
					s.RouteDigest = launchRouteDigest(mode, profile, "other account", native)
				},
				func(s *agentLaunchSettings) {
					s.RouteDigest = launchRouteDigest(mode, profile, "account", "other thread")
				},
				func(s *agentLaunchSettings) {
					changed := profile
					changed.Command = "different-command"
					s.RouteDigest = launchRouteDigest(mode, changed, "account", native)
				},
			}
			for i, change := range changes {
				next := old
				change(&next)
				if old.matches(next) {
					t.Errorf("changed launch choice %d compared equal", i)
				}
			}
			old.RouteDigest = ""
			if old.matches(current) {
				t.Fatal("legacy record cannot prove which command changed")
			}
			current.CommandDigest = old.CommandDigest
			if !old.matches(current) {
				t.Fatal("legacy exact command and settings must still reopen")
			}
		})
	}
}
