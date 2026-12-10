package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

const PassageProtocolHeader = "Skidbladnir-Passage-Protocol"
const PassageProtocol = "1"
const ReviewScrollProtocol = "review-scroll/1"
const ManagedSessionProtocol = ManagedOrchestrationProtocol

const AgentLaunchProtocol = "agent-launch/2"

type PassageSupport struct {
	AgentLaunch    string `json:"agentLaunch,omitempty"`
	Gateway        string `json:"gateway"`
	Worker         string `json:"worker,omitempty"`
	ManagedGateway string `json:"managedGateway,omitempty"`
	ManagedWorker  string `json:"managedWorker,omitempty"`
}

// ReviewTextLimit bounds selection, question and control text in UTF-8 bytes.
const ReviewTextLimit = 32 << 10

// ReviewResponseLimit includes the framing newline of a gateway review response.
const ReviewResponseLimit = 1 << 20

// ReviewPageEntries bounds one batch of accepted message identities.
const ReviewPageEntries = 16

// ReviewTarget pins the pane and the actor that can receive the effect.
type ReviewTarget struct {
	Session    SessionRef     `json:"session"`
	PaneID     string         `json:"paneId"`
	Foreground PeerForeground `json:"foreground"`
	Profile    string         `json:"profile"`
	Account    string         `json:"account"`
	Thread     string         `json:"thread,omitempty"`
}

func (target ReviewTarget) Address() Target {
	return Target{
		ConversationID: target.Session.ConversationID, TmuxID: target.Session.TmuxID,
		IdentityToken: target.Session.IdentityToken, PaneID: target.PaneID,
	}
}

type ReviewControls struct {
	OrchestrationModes  []OrchestrationDeliveryMode `json:"orchestrationModes,omitempty"`
	EnvironmentID       string                      `json:"environmentId,omitempty"`
	Capabilities        []string                    `json:"capabilities,omitempty"`
	SessionProtocol     string                      `json:"sessionProtocol,omitempty"`
	Epoch               string                      `json:"epoch,omitempty"`
	Editor              *ReviewEditor               `json:"editor,omitempty"`
	PendingInteraction  *ReviewInteraction          `json:"pendingInteraction,omitempty"`
	PendingInteractions []ReviewInteraction         `json:"pendingInteractions,omitempty"`
	Awaiting            Awaiting                    `json:"awaiting,omitzero"`
	Target              ReviewTarget                `json:"target"`
	Activity            string                      `json:"activity"`
	CurrentRoot         string                      `json:"currentRoot,omitempty"`
	EditorRevision      int64                       `json:"editorRevision,omitempty"`
	AvailableModes      []string                    `json:"availableModes"`
	UnavailableModes    map[string]string           `json:"unavailableModes,omitempty"`
	Work                []ReviewWork                `json:"work,omitempty"`
	AvailableActions    []ReviewAvailableAction     `json:"availableActions,omitempty"`
	Commands            []ReviewCommand             `json:"commands,omitempty"`
}

// ReviewCommand describes a discovered native command. Execution requires a qualified action.
type ReviewCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	ArgumentHint string `json:"argumentHint,omitempty"`
}

type ReviewWork struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	ParentID string          `json:"parentId,omitempty"`
	State    string          `json:"state"`
	Label    string          `json:"label,omitempty"`
	Schedule *ReviewSchedule `json:"schedule,omitempty"`
}

// ReviewSchedule exposes the host's clock and the ordinary delivery/result id.
type ReviewSchedule struct {
	Enabled    bool   `json:"enabled"`
	ThreadMode string `json:"threadMode"`
	Timing     string `json:"timing"`
	NextAt     string `json:"nextAt,omitempty"`
	Count      int    `json:"count"`
	LastState  string `json:"lastState,omitempty"`
	LastError  string `json:"lastError,omitempty"`
	InputID    string `json:"inputId,omitempty"`
	Thread     string `json:"thread,omitempty"`
}

func ValidReviewWorkID(id string) bool {
	return id != "" && len(id) <= 256 && !strings.ContainsRune(id, 0)
}

type ReviewAvailableAction struct {
	Operation string             `json:"operation"`
	Target    string             `json:"target,omitempty"`
	Choices   []string           `json:"choices,omitempty"`
	Reason    string             `json:"reason,omitempty"`
	Label     string             `json:"label,omitempty"`
	Scope     string             `json:"scope,omitempty"`
	Current   string             `json:"current,omitempty"`
	Forms     []ReviewActionForm `json:"forms,omitempty"`

	// The native order for Current, including the effective effort omitted from mutation forms.
	CurrentEfforts []string `json:"currentEfforts,omitempty"`
}

type ReviewAction struct {
	Operation string          `json:"operation"`
	TargetID  string          `json:"targetId,omitempty"`
	Arguments ReviewArguments `json:"arguments,omitempty"`
}

type ReviewArguments map[string]json.RawMessage

func (a *ReviewArguments) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		return errors.New("review action arguments must be an object")
	}
	return json.Unmarshal(data, (*map[string]json.RawMessage)(a))
}

const ReviewFreshContextCapability = "review-fresh-context/1"
const ReviewComposerCompactionCapability = "review-composer-compaction/1"
const ReviewComposerGoalCapability = "review-composer-goal/1"

// IsCompactCommand recognizes a command only within plain, authored composer text.
func IsCompactCommand(text string) bool {
	name, _ := composerCommand(text)
	return strings.EqualFold(name, "/compact")
}

// IsGoalCommand uses the case-sensitive provider command name.
func IsGoalCommand(text string) bool {
	name, _ := composerCommand(text)
	return name == "/goal"
}

// ComposerFeedbackReason recognizes the optional reason in an authored Codex command.
func ComposerFeedbackReason(text string) (string, bool) {
	name, argument := composerCommand(text)
	return argument, strings.EqualFold(name, "/feedback")
}

func composerCommand(text string) (name, argument string) {
	text = TrimPromptText(text)
	if !strings.HasPrefix(text, "/") {
		return "", ""
	}
	if i := strings.IndexFunc(text, promptSpace); i >= 0 {
		return text[:i], TrimPromptText(text[i:])
	}
	return text, ""
}

// A peer workflow owns its frozen step through its enrolled machine and exact request.
type ReviewWorkflowSource struct {
	Machine string `json:"machine"`
	Digest  string `json:"digest"`
}

type OrchestrationDeliveryMode string

const (
	OrchestrationIndependent OrchestrationDeliveryMode = "independent"
	OrchestrationSteer       OrchestrationDeliveryMode = "steer"
)

// ReviewOrchestration freezes the public operation identity in the home reservation.
// The provider's execution action is still keyed by the operation's UUID.
type ReviewOrchestration struct {
	Key               OperationKey              `json:"key" required:"true"`
	Mode              OrchestrationDeliveryMode `json:"mode" required:"true"`
	Origin            *SavedAddress             `json:"origin,omitempty"`
	OriginIncarnation StoreIncarnation          `json:"originIncarnation,omitempty"`
	OriginTurn        *OrchestrationTurn        `json:"originTurn,omitempty"`
	Return            bool                      `json:"return,omitempty"`
	Notice            *OrchestrationPeerNote    `json:"notice,omitempty"`
}

type OrchestrationCaller struct {
	PID     int64  `json:"pid" required:"true"`
	Started string `json:"started" required:"true"`
}

type OrchestrationSender struct {
	Address     SavedAddress       `json:"address" required:"true"`
	Incarnation StoreIncarnation   `json:"storeIncarnation" required:"true"`
	Turn        *OrchestrationTurn `json:"turn,omitempty"`
}

func (c OrchestrationCaller) Valid() bool {
	return (PeerForeground{PID: c.PID, StartIdentity: c.Started}).ValidProcess()
}

type ReviewPeerOrigin struct {
	Session    SessionRef     `json:"session"`
	PaneID     string         `json:"paneId,omitempty"`
	Foreground PeerForeground `json:"foreground"`
}

type ReviewDeliveryRequest struct {
	ExpectedWorkspace     string               `json:"expectedWorkspace,omitempty"`
	LaunchFirst           OperationKey         `json:"-"` // set only by the owner of the frozen launch
	OrchestrationCaller   *OrchestrationCaller `json:"orchestrationCaller,omitempty"`
	OrchestrationClaimant string               `json:"-"`                    // stamped by the authenticated gateway
	Author                *ReviewActor         `json:"-"`                    // Frozen by the admitting gateway, never a caller claim.
	Composer              bool                 `json:"composer,omitempty"`   // An explicit send from the owner's composer.
	PeerOrigin            *ReviewPeerOrigin    `json:"peerOrigin,omitempty"` // Resolved at the authenticated source host.
	MessageQuestionID     string               `json:"-"`                    // Set only after the question owner validates the reply.
	MCPAppSource          string               `json:"-"`                    // Bound by the receiving app route.
	GoalCommand           bool                 `json:"goalCommand,omitempty"`
	CompactCommand        bool                 `json:"compactCommand,omitempty"`
	CompactBeforeSend     string               `json:"compactBeforeSend,omitempty"`
	Interactive           bool                 `json:"interactive,omitempty"`

	WorkflowSource   ReviewWorkflowSource    `json:"-"` // supplied by the authenticated receiving gateway
	Orchestration    *ReviewOrchestration    `json:"orchestration,omitempty"`
	OutputSchema     json.RawMessage         `json:"outputSchema,omitempty"`
	Automatic        string                  `json:"automatic,omitempty"`
	ThreadReferences []ReviewThreadReference `json:"threadReferences,omitempty"`
	Attachments      []ReviewAttachment      `json:"attachments,omitempty"`
	SessionProtocol  string                  `json:"sessionProtocol,omitempty"`
	WantResult       bool                    `json:"wantResult,omitempty"`
	FreshContext     bool                    `json:"freshContext,omitempty"`
	Scope            string                  `json:"scope,omitempty"`
	Epoch            string                  `json:"epoch,omitempty"`
	Segments         []ReviewSegment         `json:"segments,omitempty"`
	Session          *SessionRef             `json:"session,omitempty"`
	Target           ReviewTarget            `json:"target"`
	Mode             string                  `json:"mode"`
	ObservedRoot     string                  `json:"observedRoot,omitempty"`
	EditorRevision   int64                   `json:"editorRevision,omitempty"`
}

type ReviewInput struct {
	ExpectedWorkspace string                    `json:"expectedWorkspace,omitempty"`
	OrchestrationStop string                    `json:"orchestrationStop,omitempty"`
	Orchestration     *ReviewOrchestration      `json:"orchestration,omitempty"`
	Author            *ReviewActor              `json:"author,omitempty"`
	ReviewComments    []PositionedReviewComment `json:"reviewComments,omitempty"`
	MessageQuestionID string                    `json:"messageQuestionId,omitempty"`
	MCPAppSource      string                    `json:"mcpAppSource,omitempty"`
	PullRequests      []PositionedPullRequest   `json:"pullRequests,omitempty"`
	GoalCommand       bool                      `json:"goalCommand,omitempty"`
	CompactCommand    bool                      `json:"compactCommand,omitempty"` // Frozen from the original text-only composer.
	CompactBeforeSend string                    `json:"compactBeforeSend,omitempty"`
	Interactive       bool                      `json:"interactive,omitempty"`

	OutputSchema     json.RawMessage         `json:"outputSchema,omitempty"`
	Automatic        string                  `json:"automatic,omitempty"`
	ThreadReferences []ReviewThreadReference `json:"threadReferences,omitempty"`
	Attachments      []ReviewAttachment      `json:"attachments,omitempty"`
	SessionProtocol  string                  `json:"sessionProtocol,omitempty"`
	Action           *ReviewAction           `json:"action,omitempty"`
	SealedInput      *ReviewSealedInput      `json:"sealedInput,omitempty"`
	Scope            string                  `json:"scope,omitempty"`
	Epoch            string                  `json:"epoch,omitempty"`
	Home             string                  `json:"home,omitempty"`
	WantResult       bool                    `json:"wantResult,omitempty"`
	FreshContext     bool                    `json:"freshContext,omitempty"`
	Target           ReviewTarget            `json:"target"`
	Mode             string                  `json:"mode"`
	ObservedRoot     string                  `json:"observedRoot,omitempty"`
	EditorRevision   int64                   `json:"editorRevision,omitempty"`
	Payload          string                  `json:"payload"`
}

// ReviewGoalClearQueued identifies a typed clear waiting for earlier work in its conversation.
const ReviewGoalClearQueued = "goal_clear_queued"

type ReviewReceipt struct {
	Epoch         string       `json:"epoch,omitempty"`
	DispatchEpoch string       `json:"dispatchEpoch,omitempty"`
	NativeID      string       `json:"nativeId,omitempty"`
	SavedForkRoot string       `json:"savedForkRoot,omitempty"`
	AcceptedItem  string       `json:"acceptedItem,omitempty"`
	ActionID      string       `json:"actionId"`
	Target        ReviewTarget `json:"target"`
	Digest        string       `json:"digest"`
	State         string       `json:"state"`
	ActualRoot    string       `json:"actualRoot,omitempty"`
	Reason        string       `json:"reason,omitempty"`
}

func (r ReviewReceipt) OrchestrationBinding(address SavedAddress) (OrchestrationBinding, bool) {
	binding := OrchestrationBinding{Conversation: address, WriterEpoch: r.DispatchEpoch, AcceptedItem: r.AcceptedItem, ReceivingTurn: r.ActualRoot}
	return binding, binding.valid()
}

func (r ReviewReceipt) OrchestrationAdmission(address SavedAddress) OrchestrationAdmission {
	switch r.State {
	case "claimed":
		return ReservedAdmission()
	case "queued":
		return QueuedAdmission(r.ActionID)
	case "accepted", "steered":
		binding, ok := r.OrchestrationBinding(address)
		if !ok {
			return UncertainAdmission("receiving_binding_unproved")
		}
		if r.State == "steered" {
			return SteeredAdmission(binding)
		}
		return AcceptedAdmission(binding)
	case "refused", "invalid", "conflict":
		if reason := strings.TrimSpace(r.Reason); reason != "" {
			return RefusedAdmission(reason)
		}
		return RefusedAdmission("input_refused")
	default:
		if reason := strings.TrimSpace(r.Reason); reason != "" {
			return UncertainAdmission(reason)
		}
		return UncertainAdmission("acceptance_unproved")
	}
}

type ReviewDelivery struct {
	LaunchFirst           OperationKey          `json:"launchFirst,omitzero"`
	ReturnSettled         bool                  `json:"returnSettled,omitempty"`
	Task                  *OrchestrationSubject `json:"task,omitempty"`
	OrchestrationClaimant string                `json:"orchestrationClaimant,omitempty"`
	EditedQueue           *ReviewQueuedMessage  `json:"editedQueue,omitempty"`
	WorkflowSource        ReviewWorkflowSource  `json:"workflowSource,omitzero"`
	RecalledNote          *[]ReviewSegment      `json:"recalledNote,omitempty"`
	RefusedNote           *[]ReviewSegment      `json:"refusedNote,omitempty"`
	Markers               []int                 `json:"markers,omitempty"`
	Citations             []ReviewCitation      `json:"citations,omitempty"`
	ID                    string                `json:"id"`
	Digest                string                `json:"digest"`
	Input                 ReviewInput           `json:"input"`
	Receipt               *ReviewReceipt        `json:"receipt,omitempty"`
}
