package api

type ReviewAsideSetup struct {
	Machine    string        `json:"machine"`
	Scope      string        `json:"scope"`
	Profile    string        `json:"profile"`
	CWD        string        `json:"cwd"`
	Supervisor SessionRef    `json:"supervisor"`
	Origin     *ReviewTarget `json:"origin,omitempty"`
}

type ReviewAsideTurnRequest struct {
	Mark         *ReviewMarkRef    `json:"mark,omitempty"`
	Setup        *ReviewAsideSetup `json:"setup,omitempty"`
	Question     string            `json:"question"`
	Mode         string            `json:"mode"`
	ObservedRoot string            `json:"observedRoot,omitempty"`
}

type ReviewAsideLaunch struct {
	Setup          ReviewAsideSetup `json:"setup"`
	Snapshot       ReviewSnapshot   `json:"snapshot"`
	SnapshotDigest string           `json:"snapshotDigest"`
}

type ReviewAsideChild struct {
	Supervisor *SessionRef   `json:"supervisor,omitempty"`
	Ready      *ReviewTarget `json:"ready,omitempty"`
	AsideID    string        `json:"asideId"`
	Digest     string        `json:"digest"`
	State      string        `json:"state"`
	Child      *Target       `json:"child,omitempty"`
	Reason     string        `json:"reason,omitempty"`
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
	AdmissionPending bool               `json:"admissionPending,omitempty"`
	Acknowledged     bool               `json:"acknowledged,omitempty"`
	CleanupPending   bool               `json:"cleanupPending,omitempty"`
	AsideID          string             `json:"asideId"`
	ActionID         string             `json:"actionId"`
	Revision         uint64             `json:"revision"`
	Mark             ReviewMarkRef      `json:"mark"`
	Launch           ReviewAsideLaunch  `json:"launch"`
	LaunchDigest     string             `json:"launchDigest"`
	LaunchReceipt    *ReviewAsideChild  `json:"launchReceipt,omitempty"`
	Child            *Target            `json:"child,omitempty"`
	Question         string             `json:"question"`
	Mode             string             `json:"mode"`
	ObservedRoot     string             `json:"observedRoot,omitempty"`
	Input            *ReviewInput       `json:"input,omitempty"`
	InputDigest      string             `json:"inputDigest,omitempty"`
	PayloadDigest    string             `json:"payloadDigest"`
	Receipt          *ReviewReceipt     `json:"receipt,omitempty"`
	NextOffset       int                `json:"nextOffset"`
	Result           *ReviewAsideResult `json:"result,omitempty"`
	// SourceSnapshot retains the kept window when only the selection fit the launch.
	SourceSnapshot *ReviewSnapshot `json:"sourceSnapshot,omitempty"`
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
