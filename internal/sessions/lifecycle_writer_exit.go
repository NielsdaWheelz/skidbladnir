package sessions

import (
	"context"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// ObserveManagedCodexExit checks the released journal lease shared by this
// detached worker and its dedicated Codex app-server. A departed worker alone
// cannot prove that the provider stopped writing.
func (m *Manager) ObserveManagedCodexExit(ctx context.Context, permit LifecycleLaunchPermit, generation string, binding api.ManagedBinding) string {
	c := permit.Conversation
	if ctx.Err() != nil || c == nil || c.Provider != agentruntime.ProviderCodex.String() ||
		binding.Conversation != c.Thread || binding.Account.Scope() != c.Account || !api.ValidUUID(binding.Epoch) {
		return ""
	}
	birth, err := m.readBirth(generation)
	if err != nil || birth.Receipt.Interface != api.LaunchManaged || birth.Receipt.State != "created" ||
		birth.Receipt.Target == nil || birth.Receipt.Target.TmuxID != "" || !birth.matchesConversation(*c) {
		return ""
	}
	writer, err := m.readWriter(*c)
	if err != nil || writer.NotStarted || writer.LaunchID != generation || writer.NativeGeneration != "" ||
		writer.PID <= 0 || writer.Start == "" || writer.Target == nil || *writer.Target != *birth.Receipt.Target {
		return ""
	}
	native, err := m.legacyWorkerNativeThread(writer)
	if err != nil || native != permit.NativeThread {
		return ""
	}
	boot, err := process.BootIdentity()
	if err != nil || !m.previousWriterExited(writer, boot) {
		return ""
	}
	proof := "observed-managed-codex-writer-exit/" + generation + "/" + binding.Epoch
	if writer.Boot != boot {
		// The old boot ended, but a newer local owner could have opened the
		// same journal. Require today's released lease to retain the old stamp.
		if stamp, err := m.releasedWorkerGeneration(writer.Socket); err != nil || stamp != generation {
			return ""
		}
		proof += "/prior-boot"
	}
	return proof
}
