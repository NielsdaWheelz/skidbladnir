package displaytext

// NativeActionReason renders the outcome of a native action whose report
// distinguishes each reviewed item.
func NativeActionReason(reason string) string {
	switch reason {
	case "claude_diagnostic_started":
		return "claude diagnostic started · follow the conversation for its result"
	case "turn_ended_before_stop":
		return "the selected turn ended before the stop took effect"
	case "native_action_partial":
		return "some reviewed items changed · check the native report"
	case "native_action_incomplete":
		return "no reviewed items changed · check the native report"
	case "background_permission_required":
		return "Claude requires acceptance of background bypass permissions in the provider"
	case "background_session_permissions":
		return "Claude could not preserve this conversation's temporary permissions in the fork"
	case "background_writer_not_started":
		return "writer launch not sent"
	case "background_writer_unconfirmed":
		return "writer unconfirmed"
	case "project_init_file_created":
		return "an instructions file was created"
	case "project_init_empty_file_created":
		return "an empty instructions file was created"
	case "project_init_file_appeared":
		return "an instructions file is now present"
	case "project_init_empty_file_appeared":
		return "an empty instructions file is now present"
	case "project_init_existing_approved":
		return "the approved replacement was written"
	case "project_init_existing_declined":
		return "the replacement was declined and the file is unchanged"
	case "project_init_existing_review_required":
		return "an instructions file already exists"
	case "project_init_existing_preserved":
		return "the existing instructions file is unchanged"
	case "project_init_existing_updated":
		return "Claude updated the instructions file"
	case "project_init_existing_changed":
		return "the instructions file differs from its starting contents"
	case "project_init_existing_removed":
		return "the instructions file is now absent"
	case "project_init_write_denied":
		return "permission to change the instructions file was denied"
	case "project_init_readback_unavailable":
		return "the instructions file could not be verified"
	case "project_init_no_file":
		return "no instructions file was found"
	default:
		return SingleLine(reason)
	}
}
