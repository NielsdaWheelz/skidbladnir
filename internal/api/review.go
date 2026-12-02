package api

const PassageProtocolHeader = "Skidbladnir-Passage-Protocol"
const PassageProtocol = "1"

type PassageSupport struct {
	Gateway string `json:"gateway"`
	Worker  string `json:"worker,omitempty"`
}

// ReviewTextLimit bounds a selection or expanded input in UTF-8 bytes.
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

type ReviewControls struct {
	Epoch              string             `json:"epoch,omitempty"`
	Editor             *ReviewEditor      `json:"editor,omitempty"`
	PendingInteraction *ReviewInteraction `json:"pendingInteraction,omitempty"`
	Target             ReviewTarget       `json:"target"`
	Activity           string             `json:"activity"`
	CurrentRoot        string             `json:"currentRoot,omitempty"`
	EditorRevision     int64              `json:"editorRevision,omitempty"`
	AvailableModes     []string           `json:"availableModes"`
}

type ReviewDeliveryRequest struct {
	Scope          string          `json:"scope,omitempty"`
	Epoch          string          `json:"epoch,omitempty"`
	Segments       []ReviewSegment `json:"segments,omitempty"`
	Session        *SessionRef     `json:"session,omitempty"`
	Target         ReviewTarget    `json:"target"`
	Mode           string          `json:"mode"`
	ObservedRoot   string          `json:"observedRoot,omitempty"`
	EditorRevision int64           `json:"editorRevision,omitempty"`
}

type ReviewInput struct {
	SealedInput    *ReviewSealedInput `json:"sealedInput,omitempty"`
	Scope          string             `json:"scope,omitempty"`
	Epoch          string             `json:"epoch,omitempty"`
	Home           string             `json:"home,omitempty"`
	WantResult     bool               `json:"wantResult,omitempty"`
	Target         ReviewTarget       `json:"target"`
	Mode           string             `json:"mode"`
	ObservedRoot   string             `json:"observedRoot,omitempty"`
	EditorRevision int64              `json:"editorRevision,omitempty"`
	Payload        string             `json:"payload"`
}

type ReviewReceipt struct {
	AcceptedItem string       `json:"acceptedItem,omitempty"`
	ActionID     string       `json:"actionId"`
	Target       ReviewTarget `json:"target"`
	Digest       string       `json:"digest"`
	State        string       `json:"state"`
	ActualRoot   string       `json:"actualRoot,omitempty"`
	Reason       string       `json:"reason,omitempty"`
}

type ReviewDelivery struct {
	Markers   []int            `json:"markers,omitempty"`
	Citations []ReviewCitation `json:"citations,omitempty"`
	ID        string           `json:"id"`
	Digest    string           `json:"digest"`
	Input     ReviewInput      `json:"input"`
	Receipt   *ReviewReceipt   `json:"receipt,omitempty"`
}

type ReviewAsideTurnRef struct {
	AsideID  string `json:"asideId"`
	ActionID string `json:"actionId"`
}
