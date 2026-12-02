package api

// ReviewSegment is either ordinary editor text or one indivisible citation chip.
type ReviewSegment struct {
	Text     *string         `json:"text,omitempty"`
	Citation *ReviewCitation `json:"citation,omitempty"`
}

type ReviewEditor struct {
	ID             string          `json:"id"`
	Revision       int64           `json:"revision"`
	Segments       []ReviewSegment `json:"segments"`
	Pending        string          `json:"pending,omitempty"`
	UnknownAction  string          `json:"unknownAction,omitempty"`
	PendingClaimed bool            `json:"pendingClaimed,omitempty"`
	PendingMode    string          `json:"pendingMode,omitempty"`
	PendingRoot    string          `json:"pendingRoot,omitempty"`
}

type ReviewEditorEdit struct {
	Target           ReviewTarget    `json:"target"`
	Epoch            string          `json:"epoch"`
	Editor           string          `json:"editor"`
	ExpectedRevision int64           `json:"expectedRevision"`
	Start            int             `json:"start" required:"true"`
	End              int             `json:"end" required:"true"`
	Caret            int             `json:"caret" required:"true"`
	Segments         []ReviewSegment `json:"segments" required:"true"`
}

type ReviewEditorResult struct {
	State           string       `json:"state"`
	Editor          ReviewEditor `json:"editor"`
	Caret           int          `json:"caret"`
	AppliedRevision int64        `json:"appliedRevision,omitempty"`
}

type ReviewPendingCancel struct {
	Target         ReviewTarget `json:"target"`
	Epoch          string       `json:"epoch"`
	EditorRevision int64        `json:"editorRevision"`
}

type ReviewInteractionAnswer struct {
	Target ReviewTarget `json:"target"`
	Epoch  string       `json:"epoch"`
	Answer string       `json:"answer"`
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
