package api

const AgentConversationsPath = "/v1/agent-conversations"
const AgentConversationActionsPath = AgentConversationsPath + "/actions/"

type ConversationMove struct {
	Thread   string   `json:"thread"`
	Neighbor string   `json:"neighbor"`
	Visible  []string `json:"visible"`
}

type ConversationOrderAssignment struct {
	Thread   string `json:"thread"`
	Key      string `json:"key"`
	Previous string `json:"previous"`
}

type AgentConversationsRequest struct {
	ClosedOnly bool              `json:"closedOnly,omitempty"`
	Cursor     string            `json:"cursor,omitempty"`
	Move       *ConversationMove `json:"move,omitempty"`
	Shelf      string            `json:"shelf,omitempty"`
	Profile    string            `json:"profile"`
	CWD        string            `json:"cwd,omitempty"`
	Query      string            `json:"query,omitempty"`
}

type AgentConversationRow struct {
	// A known empty group means unassigned. Older catalogs may have no group.
	Group          *string           `json:"group,omitempty"`
	CreatedAt      string            `json:"createdAt,omitempty"`
	NativeArchived bool              `json:"nativeArchived,omitempty"`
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

// CatalogTimestamp is the key used to order and continue a closed-chat shelf.
func (row AgentConversationRow) CatalogTimestamp(shelf string) string {
	if shelf == "settled" && row.Lifecycle != nil && row.Lifecycle.SettledAt != "" {
		return row.Lifecycle.SettledAt
	}
	return row.UpdatedAt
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
	SideChats    []SideChatVisibility `json:"sideChats,omitempty"`
	Conversation *AgentConversation   `json:"conversation,omitempty"`
	ActionID     string               `json:"actionId"`
	State        string               `json:"state"`
	NativeID     string               `json:"nativeId,omitempty"`
}

type AgentConversationPage struct {
	NextCursor        string                        `json:"nextCursor,omitempty"`
	CanObserveChanges bool                          `json:"canObserveChanges,omitempty"`
	OrderPlan         []ConversationOrderAssignment `json:"orderPlan,omitempty"`
	Conversations     []AgentConversationRow        `json:"conversations"`
	Truncated         bool                          `json:"truncated,omitempty"`
}
