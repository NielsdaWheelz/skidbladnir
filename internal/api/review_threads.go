package api

import (
	"strings"
	"unicode"
)

const ReviewSideChatCapability = "review-side-chat/1"
const ReviewThreadReferencesCapability = "review-thread-references/1"

// A thread id has meaning only within its T3 environment.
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

// T3 environment and app thread ids are opaque. They include compact hexadecimal ids.
func ValidT3ID(id string) bool {
	return len(id) > 0 && len(id) <= 256 && strings.TrimSpace(id) == id && !strings.ContainsFunc(id, unicode.IsControl)
}

type ReviewSideChatFrom struct {
	Target        ReviewTarget `json:"target"`
	Epoch         string       `json:"epoch"`
	EnvironmentID string       `json:"environmentId"`
}

func ValidReviewThreadReferences(text string, refs []ReviewThreadReference) bool {
	if len(refs) > 64 {
		return false
	}
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if !ValidUUID(ref.ContextID) || seen[ref.ContextID] || !ValidT3ID(ref.EnvironmentID) || !ValidT3ID(ref.ThreadID) ||
			strings.TrimSpace(ref.Title) == "" || len([]rune(ref.Title)) > 512 || strings.ContainsFunc(ref.Title, unicode.IsControl) ||
			!strings.Contains(text, "](t3-context://v1/thread/"+ref.ContextID+")") {
			return false
		}
		seen[ref.ContextID] = true
	}
	return true
}

// A computer asks a paired fleet member for the shell on that member's own T3 server.
const HostThreadReferencesPath = "/v1/host/review-thread-references"

type HostThreadReferenceQuery struct {
	EnvironmentIDs []string `json:"environmentIds"`
	Query          string   `json:"query"`
}

type HostThreadReferences struct {
	Machine       string            `json:"machine"`
	EnvironmentID string            `json:"environmentId,omitempty"`
	Threads       []ReviewThreadRef `json:"threads"`
}
