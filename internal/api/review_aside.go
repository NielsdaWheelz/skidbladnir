package api

type ReviewAsideSetup struct {
	ForkTurn   string         `json:"forkTurn,omitempty"`
	EmptyFork  bool           `json:"emptyFork,omitempty"`
	Machine    string         `json:"machine"`
	Provider   string         `json:"provider,omitempty"`
	Account    string         `json:"account,omitempty"`
	Model      string         `json:"model,omitempty"`
	Effort     string         `json:"effort,omitempty"`
	Profile    string         `json:"profile"`
	CWD        string         `json:"cwd"`
	Supervisor SessionRef     `json:"supervisor"`
	Placement  ChildAdmission `json:"placement,omitzero"`
}

type ReviewAsideTurnRequest struct {
	SessionProtocol  string                  `json:"sessionProtocol,omitempty"`
	CitationManifest *ReviewCitationManifest `json:"citationManifest,omitempty"`
	Context          *ReviewContextManifest  `json:"context,omitempty"`
	Mode             string                  `json:"mode"`
}

type ReviewAsideLaunch struct {
	SideChatFrom *ReviewSideChatFrom    `json:"sideChatFrom,omitempty"`
	Context      *ReviewContextManifest `json:"context,omitempty"`
	Setup        ReviewAsideSetup       `json:"setup"`
}

// The client supplies its own protocol at the write. The home launch and its
// digest describe the same sealed conversation intent on every reader.
type ReviewAsideLaunchRequest struct {
	SideChatFrom    *ReviewSideChatFrom    `json:"sideChatFrom,omitempty"`
	SessionProtocol string                 `json:"sessionProtocol"`
	Context         *ReviewContextManifest `json:"context,omitempty"`
	Setup           ReviewAsideSetup       `json:"setup"`
}

type ReviewAsideChild struct {
	SideChatFrom   *ReviewSideChatFrom `json:"sideChatFrom,omitempty"`
	Terminal       *Target             `json:"terminal,omitempty"`
	ContextAction  string              `json:"contextAction,omitempty"`
	Destination    *ReviewAsideSetup   `json:"destination,omitempty"`
	EffectiveModel string              `json:"effectiveModel,omitempty"`
	Supervisor     *SessionRef         `json:"supervisor,omitempty"`
	Ready          *ReviewTarget       `json:"ready,omitempty"`
	ReadyEpoch     string              `json:"readyEpoch,omitempty"`
	AsideID        string              `json:"asideId"`
	Digest         string              `json:"digest"`
	State          string              `json:"state"`
	Child          *Target             `json:"child,omitempty"`
	Reason         string              `json:"reason,omitempty"`
	Operation      OperationKey        `json:"operation,omitzero"`
	Live           *LiveTarget         `json:"live,omitempty"`
}

type ReviewAsideBinding struct {
	SessionProtocol  string             `json:"sessionProtocol,omitempty"`
	AdmissionPending bool               `json:"admissionPending,omitempty"`
	Acknowledged     *ReviewAsideResult `json:"acknowledged,omitempty"`
	Launch           ReviewAsideChild   `json:"launch"`
	Target           *ReviewTarget      `json:"target,omitempty"`
}

type ReviewAsideReceiptRequest struct {
	SessionProtocol string        `json:"sessionProtocol,omitempty"`
	ReviewReceipt   ReviewReceipt `json:"receipt"`
}

// ReviewAsideProgress is the home receipt for a relayed answer page.
type ReviewAsideProgress struct {
	Acknowledged bool               `json:"acknowledged,omitempty"`
	Revision     uint64             `json:"revision"`
	NextOffset   int                `json:"nextOffset"`
	Result       *ReviewAsideResult `json:"result,omitempty"`
}

type ReviewAsideTurn struct {
	Context          *ReviewContextManifest `json:"context,omitempty"`
	AdmissionPending bool                   `json:"admissionPending,omitempty"`
	Acknowledged     bool                   `json:"acknowledged,omitempty"`
	AsideID          string                 `json:"asideId"`
	ActionID         string                 `json:"actionId"`
	Revision         uint64                 `json:"revision"`
	Launch           ReviewAsideLaunch      `json:"launch"`
	LaunchDigest     string                 `json:"launchDigest"`
	LaunchReceipt    *ReviewAsideChild      `json:"launchReceipt,omitempty"`
	Child            *Target                `json:"child,omitempty"`
	Input            *ReviewInput           `json:"input,omitempty"`
	InputDigest      string                 `json:"inputDigest,omitempty"`
	Receipt          *ReviewReceipt         `json:"receipt,omitempty"`
	NextOffset       int                    `json:"nextOffset"`
	Result           *ReviewAsideResult     `json:"result,omitempty"`
}

const (
	ReviewPageSize    = 32 * 1024
	ReviewResultLimit = 16 * 1024 * 1024
)

type ReviewResultState string

const (
	ReviewResultAnswered    ReviewResultState = "answered"
	ReviewResultFailed      ReviewResultState = "failed"
	ReviewResultInterrupted ReviewResultState = "interrupted"
	ReviewResultUnknown     ReviewResultState = "unknown"
)

func (state ReviewResultState) Terminal() bool {
	return state == ReviewResultAnswered || state == ReviewResultFailed || state == ReviewResultInterrupted || state == ReviewResultUnknown
}

type ReviewAsideResult struct {
	ActualRoot string            `json:"actualRoot"`
	State      ReviewResultState `json:"state"`
	Reason     string            `json:"reason,omitempty"`
	Length     int               `json:"length" required:"true"`
	SHA256     string            `json:"sha256"`
}

type ReviewInputResultAck struct {
	FinalItem         string             `json:"finalItem,omitempty"`
	NoticeCount       *int               `json:"noticeCount,omitempty"`
	SessionProtocol   string             `json:"sessionProtocol,omitempty"`
	ReviewAsideResult ReviewAsideResult  `json:"result"`
	Assignment        *AssignmentBinding `json:"assignment,omitempty"`
}

type ReviewAsideResultWrite struct {
	SessionProtocol string          `json:"sessionProtocol,omitempty"`
	ReviewAsidePage ReviewAsidePage `json:"page"`
}

// ReviewResultBinding completes an action page's exact accepted input identity.
type ReviewResultBinding struct {
	Digest       string `json:"digest"`
	Thread       string `json:"thread"`
	Epoch        string `json:"epoch"`
	AcceptedItem string `json:"acceptedItem"`
}

// A saved archive can cancel an input before a native turn or item exists.
func (r ReviewReceipt) CancelledByArchive() bool {
	return r.State == "interrupted" && CancelledBeforeDispatch(r.Reason) && r.ActualRoot == "" && r.AcceptedItem == ""
}

func (r ReviewReceipt) ResultBinding() ReviewResultBinding {
	return ReviewResultBinding{Digest: r.Digest, Thread: r.Target.Thread, Epoch: r.WriterEpoch(), AcceptedItem: r.AcceptedItem}
}

func (r ReviewReceipt) WriterEpoch() string {
	if r.DispatchEpoch != "" {
		return r.DispatchEpoch
	}
	return r.Epoch
}

// Page is base64. Binding is present for a result sealed by the execution worker.
type ReviewAsidePage struct {
	FinalItem   string               `json:"finalItem,omitempty"`
	NoticeCount *int                 `json:"noticeCount,omitempty"`
	Binding     *ReviewResultBinding `json:"binding,omitempty"`
	Assignment  *AssignmentBinding   `json:"assignment,omitempty"`
	ActionID    string               `json:"job_id"`
	ActualRoot  string               `json:"actualRoot"`
	State       ReviewResultState    `json:"state"`
	Reason      string               `json:"reason,omitempty"`
	Length      int                  `json:"length" required:"true"`
	SHA256      string               `json:"sha256"`
	Offset      int                  `json:"offset" required:"true"`
	Page        string               `json:"page" required:"true"`
}

func (p ReviewAsidePage) Result() ReviewAsideResult {
	return ReviewAsideResult{ActualRoot: p.ActualRoot, State: p.State, Reason: p.Reason, Length: p.Length, SHA256: p.SHA256}
}

func CancelledBeforeDispatch(reason string) bool {
	return reason == "cancelled_before_dispatch_by_archive" || reason == "cancelled_before_dispatch_by_delete"
}
