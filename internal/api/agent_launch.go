package api

import (
	"errors"
	"strings"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type AgentConversation = ReviewConversation

type LaunchAuthority struct {
	selectedLogin bool
	account       SubscriberScope
}

type SubscriberScope string
type EnrollmentScope string

func UseSelectedLogin() *LaunchAuthority { return &LaunchAuthority{selectedLogin: true} }

func PinSubscriber(account string) *LaunchAuthority {
	return &LaunchAuthority{account: SubscriberScope(account)}
}

func (a *LaunchAuthority) UsesSelectedLogin() bool { return a != nil && a.selectedLogin }

type launchSubscriber struct {
	Account SubscriberScope `json:"account" required:"true"`
}

func (a LaunchAuthority) MarshalJSON() ([]byte, error) {
	if a.selectedLogin {
		return encodeLifecycleVariant("selectedLogin", struct{}{})
	}
	if !ValidSHA256(string(a.account)) {
		return nil, errors.New("invalid launch subscriber")
	}
	return encodeLifecycleVariant("exact", launchSubscriber{Account: a.account})
}

func (a *LaunchAuthority) UnmarshalJSON(data []byte) error {
	var tagged lifecycleVariant
	if err := strictjson.Decode(data, &tagged); err != nil {
		return err
	}
	switch tagged.Kind {
	case "selectedLogin":
		if err := strictjson.Decode(tagged.Value, &struct{}{}); err != nil {
			return err
		}
		*a = LaunchAuthority{selectedLogin: true}
	case "exact":
		var exact launchSubscriber
		if err := strictjson.Decode(tagged.Value, &exact); err != nil {
			return err
		}
		if !ValidSHA256(string(exact.Account)) {
			return errors.New("invalid launch subscriber")
		}
		*a = LaunchAuthority{account: exact.Account}
	default:
		return errors.New("invalid launch authority")
	}
	return nil
}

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
	ManagedBrief     string             `json:"-"` // frozen only in the lifecycle create command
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
	EnrollmentScope  EnrollmentScope    `json:"enrollmentScope,omitempty"`
	DelegationModes  *DelegationModes   `json:"delegationModes,omitempty"`
	ResumeFrom       string             `json:"resumeFrom,omitempty"`
	RunAs            *LaunchAuthority   `json:"runAs,omitempty"`

	DelegatedWorktree    *DelegatedWorktree `json:"delegatedWorktree,omitempty"`
	RequireGitProject    bool               `json:"requireGitProject,omitempty"`
	WorktreeRepositories []string           `json:"worktreeRepositories,omitzero"`
	WorktreeBranch       string             `json:"worktreeBranch,omitempty"`
	WorktreeBaseRef      string             `json:"worktreeBaseRef,omitempty"`

	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
	TrustAdditionalDirs   bool     `json:"trustAdditionalDirs,omitempty"`

	Assignment   *NativeAssignment `json:"assignment,omitempty"`
	FirstInputID string            `json:"firstInputId,omitempty"`
}

// ValidInterface rejects a mismatched launch contract before any reservation.
func (r AgentLaunchRequest) ValidInterface() bool {
	if r.LaunchProtocol != AgentLaunchProtocol {
		return false
	}
	if r.RunAs != nil && !r.RunAs.UsesSelectedLogin() && (!ValidSHA256(string(r.RunAs.account)) || string(r.RunAs.account) != r.ExpectedAccount) {
		return false
	}
	if r.EnrollmentScope != "" && (r.Profile == "" || !ValidSHA256(string(r.EnrollmentScope)) || r.ResumeFrom != "") {
		return false
	}
	if r.RunAs.UsesSelectedLogin() && r.Conversation == nil && r.ExpectedAccount != "" {
		return false
	}
	ownerNativeFirst := r.Interface == LaunchNative && ValidUUID(r.FirstInputID) && r.RunAs.UsesSelectedLogin() &&
		r.EnrollmentScope != "" && r.Conversation == nil
	if r.FirstInputID != "" && !ownerNativeFirst {
		return false
	}
	if r.RunAs.UsesSelectedLogin() && (r.Parent != nil || r.ForkFrom != nil || r.Assignment != nil || r.DelegationModes != nil || r.DelegatedWorktree != nil ||
		r.Interface != LaunchManaged && r.ResumeFrom == "" && !ownerNativeFirst) {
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
		request.Parent == nil && request.Admission == "" && request.ExpectedAccount == "" && request.EnrollmentScope == "" && request.DefaultsRevision == "" &&
		request.ForkFrom == nil && len(request.AdditionalDirectories) == 0 && !request.TrustAdditionalDirs &&
		!request.RequireGitProject && request.WorktreeRepositories == nil && request.WorktreeBranch == "" && request.WorktreeBaseRef == "" && !request.Scratch && !request.NewWorktree && !request.RestoreArchive && !request.SelectedRetained
}

type AgentLaunchReceipt struct {
	NativeArchiveRestored bool                    `json:"nativeArchiveRestored,omitempty"`
	Interface             LaunchMode              `json:"interface,omitempty"`
	Open                  *SessionOpen            `json:"open,omitempty"`
	NativeInput           *NativeInputDisposition `json:"nativeInput,omitempty"`
	FirstInputID          string                  `json:"firstInputId,omitempty"`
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
