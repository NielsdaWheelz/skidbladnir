package api

// AgentSwitchRequest pins the source visit and selects the next provider profile.
type AgentSwitchRequest struct {
	SessionProtocol string       `json:"sessionProtocol"`
	From            ReviewTarget `json:"from"`
	Epoch           string       `json:"epoch"`
	Profile         string       `json:"profile"`
	ExpectedAccount string       `json:"expectedAccount,omitempty"`
	Model           *string      `json:"model,omitempty"`
	Effort          *string      `json:"effort,omitempty"`
}

type AgentSwitchReceipt struct {
	ID      string             `json:"id"`
	Thread  string             `json:"thread"`
	State   string             `json:"state"`
	Phase   string             `json:"phase"`
	Reason  string             `json:"reason,omitempty"`
	Target  *Target            `json:"target,omitempty"`
	Request AgentSwitchRequest `json:"request"`
	Ref     string             `json:"ref,omitempty"`
	Handle  string             `json:"handle,omitempty"`
}

type AppHistoryRequest struct {
	Thread string `json:"thread"`
	Item   string `json:"item,omitempty"`
	After  string `json:"after,omitempty"`
}
