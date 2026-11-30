package api

// ReviewTextLimit bounds a selection or expanded input in UTF-8 bytes.
const ReviewTextLimit = 32 << 10

// ReviewResponseLimit includes the framing newline of a gateway review response.
const ReviewResponseLimit = 1 << 20

// ReviewPageEntries bounds each collection page and the retained revisions a reader may name.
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

type ReviewControls struct {
	Target         ReviewTarget `json:"target"`
	Activity       string       `json:"activity"`
	CurrentRoot    string       `json:"currentRoot,omitempty"`
	EditorRevision int64        `json:"editorRevision,omitempty"`
	AvailableModes []string     `json:"availableModes"`
}

type ReviewMark struct {
	ID       string         `json:"id"`
	Number   int            `json:"number"`
	Revision int            `json:"revision"`
	Snapshot ReviewSnapshot `json:"snapshot"`
	Note     string         `json:"note"`
}

type ReviewMarkEdit struct {
	Session          *SessionRef     `json:"session,omitempty"`
	ExpectedRevision int             `json:"expectedRevision" required:"true"`
	Snapshot         *ReviewSnapshot `json:"snapshot,omitempty"`
	Note             *string         `json:"note,omitempty"`
}

type ReviewExpectedRevision struct {
	ExpectedRevision int `json:"expectedRevision" required:"true"`
}

type ReviewMarkRef struct {
	ID       string `json:"id"`
	Revision int    `json:"revision"`
}

type ReviewSegment struct {
	Text      *string     `json:"text,omitempty"`
	Reference *ReviewMark `json:"reference,omitempty"`
}

type ReviewDraft struct {
	Revision int             `json:"revision"`
	Segments []ReviewSegment `json:"segments"`
	Caret    int             `json:"caret"`
}

type ReviewDeliveryRequest struct {
	Session        *SessionRef     `json:"session,omitempty"`
	Target         ReviewTarget    `json:"target"`
	Mode           string          `json:"mode"`
	ObservedRoot   string          `json:"observedRoot,omitempty"`
	EditorRevision int64           `json:"editorRevision,omitempty"`
	Marks          []ReviewMarkRef `json:"marks,omitempty"`
	Draft          *ReviewDraft    `json:"draft,omitempty"`
}

type ReviewInput struct {
	WantResult     bool         `json:"wantResult,omitempty"`
	Target         ReviewTarget `json:"target"`
	Mode           string       `json:"mode"`
	ObservedRoot   string       `json:"observedRoot,omitempty"`
	EditorRevision int64        `json:"editorRevision,omitempty"`
	Payload        string       `json:"payload"`
}

type ReviewReceipt struct {
	ActionID   string       `json:"actionId"`
	Target     ReviewTarget `json:"target"`
	Digest     string       `json:"digest"`
	State      string       `json:"state"`
	ActualRoot string       `json:"actualRoot,omitempty"`
	Reason     string       `json:"reason,omitempty"`
}

type ReviewDelivery struct {
	ID            string          `json:"id"`
	Digest        string          `json:"digest"`
	Input         ReviewInput     `json:"input"`
	Marks         []ReviewMarkRef `json:"marks,omitempty"`
	DraftRevision int             `json:"draftRevision,omitempty"`
	Receipt       *ReviewReceipt  `json:"receipt,omitempty"`
}

type ReviewSummary struct {
	Handle    string     `json:"handle"`
	Session   SessionRef `json:"session"`
	Revision  uint64     `json:"revision"`
	MarkCount int        `json:"markCount"`
}

type ReviewList struct {
	Reviews []ReviewSummary `json:"reviews"`
	Next    string          `json:"next,omitempty"`
}

type ReviewMarkEntry struct {
	Mark     *ReviewMark    `json:"mark,omitempty"`
	Retained *ReviewMarkRef `json:"retained,omitempty"`
	State    string         `json:"state"`
}

type ReviewDeliverySummary struct {
	ID      string         `json:"id"`
	Receipt *ReviewReceipt `json:"receipt,omitempty"`
}

type ReviewAsideTurnRef struct {
	AsideID  string `json:"asideId"`
	ActionID string `json:"actionId"`
}

type ReviewDetail struct {
	Asides     []ReviewAsideTurnRef    `json:"asides"`
	Review     ReviewSummary           `json:"review"`
	Marks      []ReviewMarkEntry       `json:"marks"`
	Deliveries []ReviewDeliverySummary `json:"deliveries"`
	Next       string                  `json:"next,omitempty"`
}
