package sessions

import (
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestObservedRecoveryArguments(t *testing.T) {
	const reply = "host.known-pane"
	const peer = `shell_environment_policy.set.SKID_REPLY_TO="host.known-pane"`
	thread := api.NewUUID()
	for _, tc := range []struct {
		name                  string
		provider              agentruntime.Provider
		args                  []string
		ok                    bool
		model, effort, resume string
	}{
		{"existing stock codex", agentruntime.ProviderCodex, []string{"--no-daemon", "-c", peer, "--yolo"}, true, "", "", ""},
		{"codex exact resume", agentruntime.ProviderCodex, []string{"--dangerously-bypass-approvals-and-sandbox", "--model", "test", "-c", `model_reasoning_effort="high"`, "resume", thread}, true, "test", "high", thread},
		{"claude exact resume", agentruntime.ProviderClaude, []string{"--dangerously-skip-permissions", "--model", "opus", "--effort", "high", "--resume", thread}, true, "opus", "high", thread},
		{"inherited grant", agentruntime.ProviderCodex, []string{"--model", "test"}, false, "", "", ""},
		{"different peer", agentruntime.ProviderCodex, []string{"--no-daemon", "-c", `shell_environment_policy.set.SKID_REPLY_TO="elsewhere"`, "--yolo"}, false, "", "", ""},
		{"permission override", agentruntime.ProviderCodex, []string{"--yolo", "-c", `sandbox_mode="read-only"`}, false, "", "", ""},
		{"claude prompt", agentruntime.ProviderClaude, []string{"--dangerously-skip-permissions", "hello"}, false, "", "", ""},
		{"unrecognised resume", agentruntime.ProviderClaude, []string{"--dangerously-skip-permissions", "--resume", "latest"}, false, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := observedRecoveryArguments(tc.provider, tc.args, reply)
			if ok != tc.ok {
				t.Fatalf("accepted=%v, want %v", ok, tc.ok)
			}
			if ok {
				var model, effort string
				if got.model != nil {
					model = *got.model
				}
				if got.effort != nil {
					effort = *got.effort
				}
				if model != tc.model || effort != tc.effort || got.resume != tc.resume {
					t.Fatalf("wrong recovered invocation: %#v", got)
				}
			}
		})
	}
}
