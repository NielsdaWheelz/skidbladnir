package api

type ReviewAsideSetup struct {
	Machine    string     `json:"machine"`
	Provider   string     `json:"provider,omitempty"`
	Account    string     `json:"account,omitempty"`
	Model      string     `json:"model,omitempty"`
	Effort     string     `json:"effort,omitempty"`
	Profile    string     `json:"profile"`
	CWD        string     `json:"cwd"`
	Supervisor SessionRef `json:"supervisor"`
}

type ReviewAsideTurnRequest struct {
	CitationManifest *ReviewCitationManifest `json:"citationManifest,omitempty"`
	Context          *ReviewContextManifest  `json:"context,omitempty"`
	Mode             string                  `json:"mode"`
}

type ReviewAsideLaunch struct {
	Context *ReviewContextManifest `json:"context,omitempty"`
	Setup   ReviewAsideSetup       `json:"setup"`
}

type ReviewAsideChild struct {
	ContextAction  string            `json:"contextAction,omitempty"`
	Destination    *ReviewAsideSetup `json:"destination,omitempty"`
	EffectiveModel string            `json:"effectiveModel,omitempty"`
	Supervisor     *SessionRef       `json:"supervisor,omitempty"`
	Ready          *ReviewTarget     `json:"ready,omitempty"`
	AsideID        string            `json:"asideId"`
	Digest         string            `json:"digest"`
	State          string            `json:"state"`
	Child          *Target           `json:"child,omitempty"`
	Reason         string            `json:"reason,omitempty"`
}

type ReviewAsideBinding struct {
	AdmissionPending bool               `json:"admissionPending,omitempty"`
	Acknowledged     *ReviewAsideResult `json:"acknowledged,omitempty"`
	Launch           ReviewAsideChild   `json:"launch"`
	Target           *ReviewTarget      `json:"target,omitempty"`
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

type ReviewAsideStop struct {
	ExpectedRoot string `json:"expectedRoot"`
}
type ReviewAsideStopped struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type ReviewAsideResult struct {
	ActualRoot string   `json:"actualRoot"`
	State      JobState `json:"state"`
	Reason     string   `json:"reason,omitempty"`
	Length     int      `json:"length" required:"true"`
	SHA256     string   `json:"sha256"`
}

// Page is base64, as in JobResult. A flat document admits strict JSON decoding on relay.
type ReviewAsidePage struct {
	JobID      string   `json:"job_id"`
	ActualRoot string   `json:"actualRoot"`
	State      JobState `json:"state"`
	Reason     string   `json:"reason,omitempty"`
	Length     int      `json:"length" required:"true"`
	SHA256     string   `json:"sha256"`
	Offset     int      `json:"offset" required:"true"`
	Page       string   `json:"page" required:"true"`
}

func (p ReviewAsidePage) Result() ReviewAsideResult {
	return ReviewAsideResult{ActualRoot: p.ActualRoot, State: p.State, Reason: p.Reason, Length: p.Length, SHA256: p.SHA256}
}
