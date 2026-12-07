package api

import (
	"strings"
	"unicode"
)

type AgentConversation = ReviewConversation

const AdditionalDirectoryTrustRequired = "additional_directory_trust_required"

// The execution host shares this check with its checkpoints. Provider-native
// UUID fields admit a single spelling. Other opaque ids still need evidence
// that this provider returned the exact id before a resume.
func ValidAgentThread(id string) bool {
	if id == "" || len(id) > 256 || strings.HasPrefix(id, "-") || strings.TrimSpace(id) != id || strings.ContainsFunc(id, unicode.IsControl) {
		return false
	}
	if ValidUUID(id) {
		return true
	}
	plain := strings.ToLower(id)
	plain = strings.TrimPrefix(plain, "urn:uuid:")
	plain = strings.TrimSuffix(strings.TrimPrefix(plain, "{"), "}")
	plain = strings.ReplaceAll(plain, "-", "")
	return len(plain) != 32 || strings.Trim(plain, "0123456789abcdef") != ""
}

// AgentLaunchRequest describes one birth. Its UUID is in the route; first input
// has its own identity and is never part of this operation.
type AgentLaunchRequest struct {
	LaunchProtocol   string             `json:"launchProtocol,omitempty"`
	Interface        LaunchMode         `json:"interface,omitempty"`
	SessionProtocol  string             `json:"sessionProtocol"`
	Profile          string             `json:"profile"`
	CWD              string             `json:"cwd"`
	Model            *string            `json:"model,omitempty"`
	Effort           *string            `json:"effort,omitempty"`
	OptionalTmuxName *string            `json:"optionalTmuxName,omitempty"`
	Objective        *string            `json:"objective,omitempty"`
	Group            *string            `json:"group,omitempty"`
	Parent           *SessionRef        `json:"parent,omitempty"`
	Admission        string             `json:"admission,omitempty"`
	Conversation     *AgentConversation `json:"conversation,omitempty"`
	ForkFrom         *AgentConversation `json:"forkFrom,omitempty"`
	Scratch          bool               `json:"scratch,omitempty"`
	NewWorktree      bool               `json:"newWorktree,omitempty"`
	RestoreArchive   bool               `json:"restoreArchive,omitempty"`
	SelectedRetained bool               `json:"selectedRetained,omitempty"`
	DefaultsRevision string             `json:"defaultsRevision,omitempty"`
	ExpectedAccount  string             `json:"expectedAccount,omitempty"`
	DelegationModes  *DelegationModes   `json:"delegationModes,omitempty"`
	ResumeFrom       string             `json:"resumeFrom,omitempty"`
	Interactive      bool               `json:"interactive,omitempty"`

	DelegatedWorktree    *DelegatedWorktree `json:"delegatedWorktree,omitempty"`
	RequireGitProject    bool               `json:"requireGitProject,omitempty"`
	WorktreeRepositories []string           `json:"worktreeRepositories,omitzero"`
	WorktreeBranch       string             `json:"worktreeBranch,omitempty"`
	WorktreeBaseRef      string             `json:"worktreeBaseRef,omitempty"`

	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
	TrustAdditionalDirs   bool     `json:"trustAdditionalDirs,omitempty"`

	Assignment *NativeAssignment `json:"assignment,omitempty"`
}

// ValidInterface rejects a mismatched launch contract before any reservation.
func (r AgentLaunchRequest) ValidInterface() bool {
	if r.LaunchProtocol != AgentLaunchProtocol {
		return false
	}
	if r.Interactive && (r.Parent != nil || r.Assignment != nil || r.DelegationModes != nil || r.DelegatedWorktree != nil ||
		r.Interface != LaunchManaged && r.ResumeFrom == "") {
		return false
	}
	if r.ResumeFrom != "" {
		return r.Interface == ""
	}
	if r.Interface == LaunchManaged {
		return r.Assignment == nil && r.SessionProtocol == ManagedSessionProtocol
	}
	if r.Interface != LaunchNative || r.SessionProtocol != "" || r.Profile == "" {
		return false
	}
	return !r.Scratch && !r.NewWorktree && !r.RestoreArchive && r.ForkFrom == nil && r.DefaultsRevision == "" && r.DelegationModes == nil && r.DelegatedWorktree == nil && !r.RequireGitProject && r.WorktreeRepositories == nil && r.WorktreeBranch == "" && r.WorktreeBaseRef == "" && len(r.AdditionalDirectories) == 0 && !r.TrustAdditionalDirs
}

// Fan-out starts fresh writers at an explicitly selected git base.
func (request AgentLaunchRequest) ValidGitRequirement() bool {
	return !request.RequireGitProject || (request.NewWorktree && request.WorktreeBaseRef != "" && request.ExpectedAccount != "" && request.Conversation == nil && request.ForkFrom == nil && !request.SelectedRetained && !request.RestoreArchive && !request.Scratch && request.ResumeFrom == "")
}

// Exact recovery accepts only the old birth id and the expected native conversation.
func (request AgentLaunchRequest) ValidExactResume(id string) bool {
	return ValidUUID(request.ResumeFrom) && request.ResumeFrom != id && request.Conversation != nil &&
		request.Profile == "" && request.CWD == "" && request.Model == nil && request.Effort == nil &&
		request.OptionalTmuxName == nil && request.Objective == nil && request.Group == nil &&
		request.Parent == nil && request.Admission == "" && request.ExpectedAccount == "" && request.DefaultsRevision == "" &&
		request.ForkFrom == nil && len(request.AdditionalDirectories) == 0 && !request.TrustAdditionalDirs &&
		!request.RequireGitProject && request.WorktreeRepositories == nil && request.WorktreeBranch == "" && request.WorktreeBaseRef == "" && !request.Scratch && !request.NewWorktree && !request.RestoreArchive && !request.SelectedRetained
}

type AgentLaunchReceipt struct {
	NativeArchiveRestored bool                    `json:"nativeArchiveRestored,omitempty"`
	Interface             LaunchMode              `json:"interface,omitempty"`
	Open                  *SessionOpen            `json:"open,omitempty"`
	NativeInput           *NativeInputDisposition `json:"nativeInput,omitempty"`
	Assignment            *AssignmentBinding      `json:"assignment,omitempty"`
	LaunchID              string                  `json:"launchId"`
	State                 string                  `json:"state"`
	Target                *Target                 `json:"target,omitempty"`
	Terminal              *Target                 `json:"terminal,omitempty"` // a pre-contact refusal can leave an ordinary terminal open
	Reason                string                  `json:"reason,omitempty"`
	Message               string                  `json:"message,omitempty"`
	Attention             Attention               `json:"attention,omitzero"`
}

// ManagedPredecessor binds a retired pane to the same app thread's journal.
type ManagedPredecessor struct {
	State          string     `json:"state"`
	Session        SessionRef `json:"session"`
	PaneID         string     `json:"paneId"`
	ConversationID string     `json:"conversationId"`
	Provider       string     `json:"provider"`
	Account        string     `json:"account"`
}
