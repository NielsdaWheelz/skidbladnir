package sessionui

import (
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// The worker refuses a worktree create or remove whose project layout command
// has no approval. The desktop cannot approve one; the CLI and android can.
const (
	layoutUnapprovedCode = "project_worktree_layout_requires_approval"
	layoutUnapproved     = "layout unapproved · run skid worktree-layout approve"
)

func launchRefusalText(reason string) string {
	if reason == layoutUnapprovedCode {
		return layoutUnapproved
	}
	return displaytext.SingleLine(reason)
}

func launchRefusalField(code, reason string) formField {
	switch code {
	case "WorkingDirectoryInvalid", "WorkingDirectoryUnavailable":
		return formDirectory
	case "SessionNameInvalid", "SessionNameConflict":
		return formName
	case "ProfileUnknown":
		return formProfile
	case "GroupInvalid":
		return formGroup
	case "Unauthenticated", "MachineIdentityMismatch":
		return formMachine
	case "launch_refused":
		// The current launch receipt carries typed codes for provider-specific
		// outcomes and the session validator's exact error text for birth fields.
		switch reason {
		case api.AdditionalDirectoryTrustRequired:
			return formPaths
		case layoutUnapprovedCode, "That directory is unavailable.", "Use an absolute directory path or ~/… without terminal controls.":
			return formDirectory
		case "A tmux session already uses that name.", "Use 1–64 letters, numbers, underscores, or hyphens, beginning with a letter or number.":
			return formName
		case "Choose an available profile.", "the selected profile account changed", "new_thread_defaults_changed":
			return formProfile
		}
	}
	return formFieldCount
}
