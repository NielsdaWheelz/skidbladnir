package api

// ReviewSegment is ordinary editor text or one indivisible context chip.
type ReviewSegment struct {
	ReviewComment *ReviewComment      `json:"reviewComment,omitempty"`
	PullRequest   *PullRequestContext `json:"pullRequest,omitempty"`
	Text          *string             `json:"text,omitempty"`
	Citation      *ReviewCitation     `json:"citation,omitempty"`
}

type ReviewEditorUpload struct {
	Upload string             `json:"upload"`
	Files  []ReviewAttachment `json:"files"`
}

type ReviewRestoredFiles struct {
	Removed []int              `json:"removed,omitempty"`
	Edit    string             `json:"edit"`
	Source  string             `json:"source"`
	Files   []ReviewAttachment `json:"files"`
}

type ReviewEditor struct {
	RestoredFiles    []ReviewRestoredFiles   `json:"restoredFiles,omitempty"`
	ThreadReferences []ReviewThreadReference `json:"threadReferences,omitempty"`
	Observation      ReviewEditorObservation `json:"observation,omitzero"`
	ID               string                  `json:"id"`
	Revision         int64                   `json:"revision"`
	Segments         []ReviewSegment         `json:"segments"`
	Pending          string                  `json:"pending,omitempty"`
	UnknownAction    string                  `json:"unknownAction,omitempty"`
	PendingClaimed   bool                    `json:"pendingClaimed,omitempty"`
	PendingMode      string                  `json:"pendingMode,omitempty"`
	PendingRoot      string                  `json:"pendingRoot,omitempty"`
	RecalledInput    *ReviewRecalledInput    `json:"recalledInput,omitempty"`
}

// The writer orders observations of custody separately from draft mutations.
type ReviewEditorObservation struct {
	Epoch    string `json:"epoch"`
	Sequence uint64 `json:"sequence"`
}

// ReviewRecalledInput identifies the withdrawn main delivery behind the draft.
// The gateway obtains the scoped thread references from that delivery's sealed home.
type ReviewRecalledInput struct {
	FreshContext     bool                    `json:"freshContext,omitempty"`
	ThreadReferences []ReviewThreadReference `json:"threadReferences,omitempty"`
	ActionID         string                  `json:"actionId"`
}

type ReviewEditorEdit struct {
	ClearAttachments bool                    `json:"clearAttachments,omitempty"`
	Attach           *ReviewEditorUpload     `json:"attach,omitempty"`
	RemoveAttachment *ReviewAttachmentSource `json:"removeAttachment,omitempty"`
	ThreadReferences []ReviewThreadReference `json:"threadReferences,omitempty"`
	SessionProtocol  string                  `json:"sessionProtocol,omitempty"`
	Target           ReviewTarget            `json:"target"`
	Epoch            string                  `json:"epoch"`
	Editor           string                  `json:"editor"`
	RequireIdle      bool                    `json:"requireIdle,omitempty"`
	ExpectedRevision int64                   `json:"expectedRevision"`
	Start            int                     `json:"start" required:"true"`
	End              int                     `json:"end" required:"true"`
	Caret            int                     `json:"caret" required:"true"`
	Segments         []ReviewSegment         `json:"segments" required:"true"`
}

type ReviewEditorResult struct {
	State           string       `json:"state"`
	Editor          ReviewEditor `json:"editor"`
	Caret           int          `json:"caret"`
	AppliedRevision int64        `json:"appliedRevision,omitempty"`
}

type ReviewPendingCancel struct {
	SessionProtocol string       `json:"sessionProtocol,omitempty"`
	Target          ReviewTarget `json:"target"`
	Epoch           string       `json:"epoch"`
	EditorRevision  int64        `json:"editorRevision"`
}

type ReviewInteractionAnswer struct {
	MessageQuestionOffer *ReviewInteraction     `json:"-"`
	ResponseMode         string                 `json:"responseMode,omitempty"`
	Decision             string                 `json:"decision,omitempty"`
	Mode                 string                 `json:"mode,omitempty"`
	Fields               []ReviewQuestionAnswer `json:"fields,omitempty"`
	ReceiptOnly          bool                   `json:"receiptOnly,omitempty"`
	Interactive          bool                   `json:"interactive,omitempty"`
	Composer             bool                   `json:"composer,omitempty"`
	Attachments          []ReviewAttachment     `json:"attachments,omitempty"`
	ActionID             string                 `json:"actionId"`
	SessionProtocol      string                 `json:"sessionProtocol,omitempty"`
	Target               ReviewTarget           `json:"target"`
	Epoch                string                 `json:"epoch"`
	Answer               string                 `json:"answer"`
	Note                 string                 `json:"note,omitempty"`
}

// The exact interaction answer is verified against the worker's sealed request.
type ReviewInteractionReceipt struct {
	Attachments    []ReviewAttachment `json:"attachments,omitempty"`
	ResponseMode   string             `json:"responseMode,omitempty"`
	WinnerActionID string             `json:"winnerActionId,omitempty"`
	ActualRoot     string             `json:"actualRoot,omitempty"`
	AcceptedItem   string             `json:"acceptedItem,omitempty"`
	Reason         string             `json:"reason,omitempty"`
	ActionID       string             `json:"actionId"`
	InteractionID  string             `json:"interactionId"`
	Epoch          string             `json:"epoch"`
	State          string             `json:"state"`
	NativeID       string             `json:"nativeId,omitempty"`
}

// RecordedInteractionAnswer reports whether the receipt proves the worker held the choice.
// Final native dispositions also require the exact request identity.
func RecordedInteractionAnswer(state, nativeID string) bool {
	return state == "recorded" || nativeID != "" && (state == "submitted" || state == "closed")
}

type ReviewBindingItem struct {
	Turn string `json:"turn"`
	Item string `json:"item"`
}

type ReviewBindingQuery struct {
	Actions  []string            `json:"actions,omitempty"`
	Provider string              `json:"provider"`
	Account  string              `json:"account"`
	Thread   string              `json:"thread"`
	Items    []ReviewBindingItem `json:"items"`
}

type ReviewBinding struct {
	ReviewBindingItem
	ActionID  string           `json:"actionId"`
	Citations []ReviewCitation `json:"citations"`
	Markers   []int            `json:"markers"`
}

// ReviewBindingAside identifies the one home holding a child question's citation
// manifest. The receipt comes from the host that executed the action.
type ReviewBindingAside struct {
	Home    SessionRef    `json:"home"`
	AsideID string        `json:"asideId"`
	Receipt ReviewReceipt `json:"receipt"`
}

type ReviewBindingResponse struct {
	Bindings  []ReviewBinding      `json:"bindings"`
	Asides    []ReviewBindingAside `json:"asides,omitempty"`
	Conflicts []ReviewBindingItem  `json:"conflicts,omitempty"`
}
