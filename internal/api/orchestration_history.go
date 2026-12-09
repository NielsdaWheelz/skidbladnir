package api

// Rows contain only material allowed for this reader. Item identity and cursors
// belong to the projection that issued the page.
type OrchestrationRow struct{ orchestrationValue }

// The source conversation survives a transfer. Sender and inbound input are
// present only when the worker proves them; an ordinary owner has no reply route.
type OrchestrationOrigin struct {
	Conversation SavedAddress          `json:"conversation" required:"true"`
	Sender       *SavedAddress         `json:"sender,omitempty"`
	Input        *OrchestrationSubject `json:"input,omitempty"`
}

func (o OrchestrationOrigin) valid() bool {
	return o.Conversation.Valid() && (o.Sender == nil || o.Sender.Valid()) && (o.Input == nil || o.Input.Kind() == "input" && o.Input.Valid() && o.Input.Address() == o.Conversation)
}

type messageRow struct {
	ItemRef   string              `json:"itemRef" required:"true"`
	Turn      string              `json:"turn,omitempty"`
	Origin    OrchestrationOrigin `json:"origin" required:"true"`
	Role      string              `json:"role" required:"true"`
	Body      string              `json:"body" required:"true"`
	Streaming bool                `json:"streaming,omitempty"`
}

func (p messageRow) valid() bool {
	return validLifecycleField(p.ItemRef) && p.Origin.valid() && validLifecycleField(p.Role)
}

type stepRow struct {
	ItemRef     string `json:"itemRef" required:"true"`
	Turn        string `json:"turn,omitempty"`
	AllowedKind string `json:"allowedKind" required:"true"`
	Body        string `json:"body" required:"true"`
}

func (p stepRow) valid() bool {
	return validLifecycleField(p.ItemRef) && validLifecycleField(p.AllowedKind)
}

type omittedRow struct {
	ItemRef string `json:"itemRef" required:"true"`
	Turn    string `json:"turn,omitempty"`
	Reason  string `json:"reason" required:"true"`
}

func (p omittedRow) valid() bool {
	return validLifecycleField(p.ItemRef) && validLifecycleField(p.Reason)
}
func MessageRow(item, turn string, origin OrchestrationOrigin, role, body string, streaming bool) OrchestrationRow {
	return OrchestrationRow{orchestrationValue{"message", &messageRow{item, turn, origin, role, body, streaming}}}
}
func StepRow(item, turn, kind, body string) OrchestrationRow {
	return OrchestrationRow{orchestrationValue{"step", &stepRow{item, turn, kind, body}}}
}
func OmittedRow(item, turn, reason string) OrchestrationRow {
	return OrchestrationRow{orchestrationValue{"omitted", &omittedRow{item, turn, reason}}}
}
func (r *OrchestrationRow) UnmarshalJSON(data []byte) error {
	return r.read(data, func(k string) orchestrationPayload {
		switch k {
		case "message":
			return new(messageRow)
		case "step":
			return new(stepRow)
		case "omitted":
			return new(omittedRow)
		default:
			return nil
		}
	})
}

func (r OrchestrationRow) Message() (origin OrchestrationOrigin, role, body string, streaming, ok bool) {
	if p, found := r.fields.(*messageRow); found {
		return p.Origin, p.Role, p.Body, p.Streaming, true
	}
	return
}
func (r OrchestrationRow) Item() (id, turn string) {
	switch p := r.fields.(type) {
	case *messageRow:
		return p.ItemRef, p.Turn
	case *stepRow:
		return p.ItemRef, p.Turn
	case *omittedRow:
		return p.ItemRef, p.Turn
	}
	return
}
func (r OrchestrationRow) Step() (kind, body string, ok bool) {
	if p, found := r.fields.(*stepRow); found {
		return p.AllowedKind, p.Body, true
	}
	return
}
func (r OrchestrationRow) Omission() string {
	if p, ok := r.fields.(*omittedRow); ok {
		return p.Reason
	}
	return ""
}

type OrchestrationPage struct{ orchestrationValue }
type historyPage struct {
	Rows     []OrchestrationRow `json:"rows" required:"true"`
	Older    string             `json:"older,omitempty"`
	Newer    string             `json:"newer,omitempty"`
	ItemNext string             `json:"itemNext,omitempty"`
}

func (p historyPage) valid() bool { return p.Rows != nil }

type historyGap struct {
	Reason        string `json:"reason" required:"true"`
	RestartCursor string `json:"restartCursor,omitempty"`
}

func (p historyGap) valid() bool { return validLifecycleField(p.Reason) }
func ItemsPage(rows []OrchestrationRow, older, newer, itemNext string) OrchestrationPage {
	return OrchestrationPage{orchestrationValue{"items", &historyPage{rows, older, newer, itemNext}}}
}
func GapPage(reason, restart string) OrchestrationPage {
	return OrchestrationPage{orchestrationValue{"gap", &historyGap{reason, restart}}}
}
func (p *OrchestrationPage) UnmarshalJSON(data []byte) error {
	return p.read(data, func(k string) orchestrationPayload {
		switch k {
		case "items":
			return new(historyPage)
		case "gap":
			return new(historyGap)
		default:
			return nil
		}
	})
}

func (p OrchestrationPage) Items() (rows []OrchestrationRow, older, newer, itemNext string, ok bool) {
	if h, found := p.fields.(*historyPage); found {
		return h.Rows, h.Older, h.Newer, h.ItemNext, true
	}
	return
}
func (p OrchestrationPage) Gap() (reason, restart string, ok bool) {
	if h, found := p.fields.(*historyGap); found {
		return h.Reason, h.RestartCursor, true
	}
	return
}

// OrchestrationReadRequest selects one saved projection. Cursors are opaque to callers.
type OrchestrationReadRequest struct {
	Conversation SavedAddress `json:"conversation" required:"true"`
	View         string       `json:"view" required:"true"`
	Cursor       string       `json:"cursor,omitempty"`
}

func (q OrchestrationReadRequest) Valid() bool {
	return q.Conversation.Valid() && (q.View == "messages" || q.View == "activity") && len(q.Cursor) <= 4096
}
