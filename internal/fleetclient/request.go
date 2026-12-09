package fleetclient

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type LaunchKind string

const (
	LaunchAgent    LaunchKind = "agent"
	LaunchTerminal LaunchKind = "terminal"
)

// Request is shared by command parsing and the session browser. It is never a wire DTO.
type Request struct {
	Orchestration        *api.ReviewOrchestration
	OrchestrationCaller  *api.OrchestrationCaller
	SteerTurn            string
	Interface            api.LaunchMode `json:"interface,omitempty"`
	PullRequestUntil     string
	PullRequestSelection *api.PullWatchSelection
	PullRequestHistory   bool
	PullRequestCursor    string
	PullRequestEvent     string
	PullRequestOperation string
	PullRequestReference string
	PullRequests         []api.PullRequestContext
	SavedConversations   *api.AgentConversationsRequest
	Delegate             bool
	Interactive          bool
	Composer             bool
	DelegationModes      *api.DelegationModes
	Assignment           *api.NativeAssignment // start, observe or stop the birth api.AssignmentLaunchID names in ID
	StopID               string
	AfterAttention       *int                     // a result read first pages assignment notices after this cursor
	DelegatedAssignment  *api.DelegatedAssignment // a delegated agy task's corpus and funding
	CompactBeforeSend    string                   // exact native context item selected by the caller

	Lifecycle        *api.AppLifecycleChange
	Operation        string
	LayoutVerb       string
	ProjectAction    string
	TrustVerb        string
	TrustLaunchID    string
	ID               string
	FirstInputID     string
	LaunchEnrollment string
	AnswerActionID   string
	Epoch            string
	Mode             string
	Observe          bool
	WantResult       bool
	FreshContext     bool
	Objective        string
	Conversation     *api.ReviewConversation
	RestoreArchive   bool
	SelectedRetained bool
	ForkFrom         *api.AgentConversation
	Scratch          bool
	NewWorktree      bool
	ResumeFrom       string
	EnrollmentScope  api.EnrollmentScope
	ExpectedAccount  string
	HistoryScope     string
	UsageLimits      bool
	WorkID           string
	Prompt           *api.ReviewBindingItem
	ReviewForeground *api.PeerForeground
	ReviewTarget     *api.ReviewTarget
	EnvironmentID    string
	ThroughTurn      string
	ContextID        string
	ReferenceAfter   string
	QueueParts       map[int]int // final position to index in the selected pending run
	Attachments      []*ReviewAttachmentFile
	ThreadReferences []api.ReviewThreadRef
	ThreadRecords    []api.ReviewThreadReference
	Name             string
	Handle           string
	Machine          string
	MachineID        machine.Handle // start by captured identity
	LiveParent       *api.LiveTarget
	ShellSource      *api.LiveTarget
	Parent           *api.SessionRef // exact selection, independent of pane
	ParentHandle     string          // explicit CLI selection to resolve
	Ref              Reference       // the exact captured target; zero means resolve Handle
	ReplyTo          Reference       // an explicit return destination
	PeerSource       PeerSource      // automatic return destination
	Kind             LaunchKind
	Profile          string
	DefaultsRevision string
	Model            *string
	Effort           *string
	CWD              string
	NativeInputCWD   string
	Text             string
	Keys             []string
	TerminalOnly     bool
	Explain          bool
	State            string
	WaitTimeout      time.Duration
	MaxBytes         int
	Group            group.Label
	GroupFilter      *group.Label // nil lists all groups; the empty label selects unassigned
	ExpectedNaming   *Naming
	Naming           *Naming

	DelegatedWorktree     *api.DelegatedWorktree
	WorktreeRepositories  []string
	WorktreeBranch        string
	WorktreeBaseRef       string
	RequireGitProject     bool
	AdditionalDirectories []string
	TrustAdditionalDirs   bool
}

type Reference struct {
	Generation     string `json:"generation,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	Machine        string `json:"machine"`
	TmuxID         string `json:"tmuxId"`
	IdentityToken  string `json:"identityToken"`
	PaneID         string `json:"paneId"`
	Root           string `json:"root,omitempty"`
}

// DecodeReference admits exactly what Encode produced: a reference is valid when it re-encodes
// to itself.
func DecodeReference(encoded string) (Reference, error) {
	var ref Reference
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if len(encoded) > 4096 || err != nil || json.Unmarshal(data, &ref) != nil || !ref.valid() || ref.Encode() != encoded {
		return Reference{}, errors.New("invalid session reference")
	}
	return ref, nil
}

func (ref Reference) Encode() string {
	encoded, _ := json.Marshal(ref)
	return base64.RawURLEncoding.EncodeToString(encoded)
}

// valid reports whether the ids form a reference; it is the client's one check of a session
// address, for cli input and gateway documents alike.
func (ref Reference) valid() bool {
	_, err := machine.Parse(ref.Machine)
	if ref.ConversationID != "" {
		return err == nil && api.ValidUUID(ref.ConversationID) &&
			ref.TmuxID == "" && ref.IdentityToken == "" && ref.PaneID == "" && ref.Root == "" && ref.Generation == ""
	}
	return err == nil && (ref.Generation == "" || api.ValidUUID(ref.Generation) && ref.Root == "") && tmux.ValidID(ref.TmuxID, '$') && ref.IdentityToken != "" && tmux.ValidID(ref.PaneID, '%')
}

func ReferenceFromTarget(machine string, target api.Target) Reference {
	return Reference{Machine: machine, ConversationID: target.ConversationID, TmuxID: target.TmuxID,
		IdentityToken: target.IdentityToken, PaneID: target.PaneID, Root: target.Root}
}

func (ref Reference) Target() api.Target {
	return api.Target{ConversationID: ref.ConversationID, TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID, Root: ref.Root}
}

func (ref Reference) Handle() string { return ref.SessionRef().Handle() }

func (ref Reference) SessionRef() api.SessionRef {
	return ref.Target().SessionRef(ref.Machine)
}

// SessionEqual compares session lifetime, independently of pane selection and name.
func (ref Reference) SessionEqual(other Reference) bool {
	return (ref.TmuxID != "" || ref.ConversationID != "") && ref.SessionRef() == other.SessionRef()
}

func (ref Reference) IsZero() bool { return ref == Reference{} }

// Ref is a Reference in the cli's json form: its encoded string, the value
// --ref accepts. Reference's own json is the notifier's persisted record key.
type Ref struct{ Reference }

func (ref Ref) MarshalText() ([]byte, error) { return []byte(ref.Encode()), nil }
