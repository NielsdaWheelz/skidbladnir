package api

const AgentConversationsPath = "/v1/agent-conversations"
const AgentConversationActionsPath = AgentConversationsPath + "/actions/"

type AgentConversationsRequest struct {
	Profile string `json:"profile"`
	CWD     string `json:"cwd,omitempty"`
	Query   string `json:"query,omitempty"`
}

type AgentConversationRow struct {
	AppOnly        bool              `json:"appOnly,omitempty"`
	Lifecycle      *AppLifecycle     `json:"lifecycle,omitempty"`
	Conversation   AgentConversation `json:"conversation"`
	CWD            string            `json:"cwd"`
	Name           string            `json:"name,omitempty"`
	UpdatedAt      string            `json:"updatedAt"`
	Project        string            `json:"project,omitempty"`
	Tag            string            `json:"tag,omitempty"`
	Archived       bool              `json:"archived"`
	Pinned         *bool             `json:"pinned,omitempty"`
	Read           *bool             `json:"read,omitempty"`
	PinOperation   string            `json:"pinOperation,omitempty"`
	DeleteArchived bool              `json:"deleteArchived,omitempty"`
	ReadRevision   string            `json:"readRevision,omitempty"`
}

type AgentConversationAction struct {
	Profile      string            `json:"profile"`
	CWD          string            `json:"cwd"`
	Conversation AgentConversation `json:"conversation"`
	Operation    string            `json:"operation"`
	Revision     string            `json:"revision,omitempty"`
	Confirm      bool              `json:"confirm,omitempty"`
}

type AgentConversationActionReceipt struct {
	ActionID string `json:"actionId"`
	State    string `json:"state"`
	NativeID string `json:"nativeId,omitempty"`
}

type AgentConversationPage struct {
	Conversations []AgentConversationRow `json:"conversations"`
	Truncated     bool                   `json:"truncated,omitempty"`
}
