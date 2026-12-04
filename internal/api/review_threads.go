package api

import (
	"strings"
	"unicode"
)

const ReviewSideChatCapability = "review-side-chat/1"
const ReviewThreadReferencesCapability = "review-thread-references/1"

// A thread id has meaning only on its owning Skid host.
type ReviewThreadRef struct {
	EnvironmentID string `json:"environmentId"`
	ThreadID      string `json:"threadId"`
	Title         string `json:"title"`
}

type ReviewThreadReference struct {
	EnvironmentID string `json:"environmentId"`
	ThreadID      string `json:"threadId"`
	Title         string `json:"title"`
	ContextID     string `json:"contextId"`
}

// WithContext binds a displayed thread to its mention in one draft.
func (r ReviewThreadRef) WithContext(id string) ReviewThreadReference {
	return ReviewThreadReference{EnvironmentID: r.EnvironmentID, ThreadID: r.ThreadID, Title: r.Title, ContextID: id}
}

// Skid host and conversation ids are opaque. They include compact hexadecimal ids.
func ValidConversationID(id string) bool {
	return len(id) > 0 && len(id) <= 256 && strings.TrimSpace(id) == id && !strings.ContainsFunc(id, unicode.IsControl)
}

type ReviewSideChatFrom struct {
	Target        ReviewTarget `json:"target"`
	Epoch         string       `json:"epoch"`
	EnvironmentID string       `json:"environmentId"`
	ThroughTurn   string       `json:"throughTurn,omitempty"`
}

func ValidReviewThreadReferences(text string, refs []ReviewThreadReference) bool {
	if len(refs) > 64 {
		return false
	}
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if !ValidUUID(ref.ContextID) || seen[ref.ContextID] || !ValidConversationID(ref.EnvironmentID) || !ValidConversationID(ref.ThreadID) ||
			strings.TrimSpace(ref.Title) == "" || len([]rune(ref.Title)) > 512 || strings.ContainsFunc(ref.Title, unicode.IsControl) ||
			!strings.Contains(text, "](skid-context://v1/thread/"+ref.ContextID+")") {
			return false
		}
		seen[ref.ContextID] = true
	}
	return true
}

// A computer asks a paired fleet member for the conversation catalog on that member.
const HostThreadReferencesPath = "/v1/host/review-thread-references"

type HostThreadReferenceQuery struct {
	SourceEnvironment string   `json:"sourceEnvironment"`
	SourceThread      string   `json:"sourceThread"`
	Environment       string   `json:"environment"`
	Query             string   `json:"query,omitempty"`
	ThreadIDs         []string `json:"threadIds,omitempty"`
	Read              bool     `json:"read,omitempty"`
	After             string   `json:"after,omitempty"`
	Now               int64    `json:"now,omitempty"`
}

// Both passes travel together so a strong hit on any paired host suppresses
// typo-only hits fleet-wide. Ranking fields never become part of a draft.
type ThreadMatch struct {
	Ref   ReviewThreadRef `json:"ref"`
	Exact *ThreadScore    `json:"exact,omitempty"`
	Loose *ThreadScore    `json:"loose,omitempty"`
}
type ThreadScore struct {
	Class  int     `json:"class"`
	Whole  bool    `json:"whole"`
	Strong bool    `json:"strong"`
	Score  float64 `json:"score"`
}
type ThreadReferencePage struct {
	Issues           []WorkflowIssueLink      `json:"issues,omitempty"`
	Thread           ReviewThreadRef          `json:"thread"`
	Messages         []ThreadReferenceMessage `json:"messages"`
	Next             string                   `json:"next,omitempty"`
	CaughtUp         bool                     `json:"caughtUp"`
	Source           string                   `json:"source,omitempty"`
	ImportedMessages int                      `json:"importedMessages,omitempty"`
	OmittedMessages  int                      `json:"omittedMessages,omitempty"`
}
type ThreadReferenceMessage struct {
	LinkedFiles     []LinkedFileLink   `json:"linkedFiles,omitempty"`
	MessageQuestion *ReviewInteraction `json:"messageQuestion,omitempty"`
	MCPApp          *ReviewMCPApp      `json:"mcpApp,omitempty"`
	ID              string             `json:"id"`
	Role            string             `json:"role"`
	Text            string             `json:"text"`
	Provider        string             `json:"provider,omitempty"`
	Account         string             `json:"account,omitempty"`
	NativeThreadID  string             `json:"nativeThreadId,omitempty"`
	NativeTurnID    string             `json:"nativeTurnId,omitempty"`
	NativeItemID    string             `json:"nativeItemId,omitempty"`
	Origin          string             `json:"origin,omitempty"`
	ActionID        string             `json:"actionId,omitempty"`
}
type HostThreadReferences struct {
	Machine       string               `json:"machine"`
	EnvironmentID string               `json:"environmentId,omitempty"`
	Threads       []ReviewThreadRef    `json:"threads"`
	HasStrong     bool                 `json:"hasStrong,omitempty"`
	Matches       []ThreadMatch        `json:"matches,omitempty"`
	Page          *ThreadReferencePage `json:"page,omitempty"`
}

// WorkflowIssueLink is an observed tracker attachment to an app conversation.
type WorkflowIssueLink struct {
	ProjectID  string `json:"projectId"`
	Tracker    string `json:"tracker"`
	Host       string `json:"host"`
	Scope      string `json:"scope"`
	Key        string `json:"key"`
	DisplayKey string `json:"displayKey"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Source     string `json:"source"`
}
