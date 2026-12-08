package gateway

import (
	"cmp"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func presentAgentLaunch(receipt api.AgentLaunchReceipt) api.AgentLaunchReceipt {
	if receipt.State == "unknown" && receipt.NativeArchiveRestored {
		receipt.Message = "Native archive restored. Writer acquisition is unconfirmed."
	}
	if receipt.State == "refused" {
		receipt.Attention = api.AttentionForReason(receipt.Reason)
		receipt.Message = cmp.Or(receipt.Message, receipt.Attention.Text(), api.ProfileUnavailableText(receipt.Reason))
		switch receipt.Reason {
		case api.AdditionalDirectoryTrustRequired:
			receipt.Message = "Claude needs a fresh trust decision for the selected additional directories before starting this session."
		case "new_thread_defaults_changed":
			receipt.Message = "New-thread defaults changed. Review the current selection."
		case "provider_unavailable":
			receipt.Message = "provider account check unavailable"
		case "restored_already_open":
			receipt.Message = "The conversation is already open."
		case "restored_resume_not_sent":
			receipt.Message = "This launch did not start a writer."
		case "native_writer_active":
			receipt.Message = "This conversation already has an active writer"
		case "native_writer_busy":
			receipt.Message = "Claude account is starting another session or handling a supervisor operation. Try again when it finishes."
		case "native_writer_unverified":
			receipt.Message = "Could not verify that this conversation is free to resume."
		case "native_profile_unverified":
			receipt.Message = "The host could not verify the selected native profile."
		case "original_native_permissions_changed":
			receipt.Message = "The native permissions changed since the original launch."
		case "restore_unverified":
			receipt.Message = "This native executable and profile have not been qualified for archive restore."
		}
		if receipt.NativeArchiveRestored {
			receipt.Message = "Native archive restored. " + cmp.Or(receipt.Message, receipt.Reason)
		}
	}
	return receipt
}
