package api

import (
	"strings"
	"unicode/utf8"
)

// T3 counts UTF-16 code units after ECMAScript whitespace trimming. A unit can
// occupy six bytes in an escaped JSON document, plus the surrounding envelope.
const WorktreeContinuationLimit = PromptTextLimit
const WorktreeContinuationWireLimit = 6*WorktreeContinuationLimit + RequestBodyLimit
const WorktreeContinuation = "worktree-continuation"

func TrimWorktreeContinuation(text string) string {
	return TrimPromptText(text)
}

func ValidWorktreeContinuation(text string) bool {
	if text == "" || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return false
	}
	return PromptTextLength(text) <= WorktreeContinuationLimit
}

// A worktree move derives its project and provider from the selected live visit.
type AgentWorktreeMove struct {
	Branch               string  `json:"branch"`
	BaseRef              string  `json:"baseRef,omitempty"`
	StartFromOrigin      *bool   `json:"startFromOrigin,omitempty"`
	RunSetupScript       *bool   `json:"runSetupScript,omitempty"`
	ContinuationPrompt   *string `json:"continuationPrompt,omitempty"`
	AllowProjectCommands bool    `json:"allowProjectCommands,omitempty"`
}

// AgentSwitchRequest pins the source visit and selects the next provider profile.
type AgentSwitchRequest struct {
	SessionProtocol string             `json:"sessionProtocol"`
	From            ReviewTarget       `json:"from"`
	Epoch           string             `json:"epoch"`
	Profile         string             `json:"profile"`
	ExpectedAccount string             `json:"expectedAccount,omitempty"`
	Model           *string            `json:"model,omitempty"`
	Effort          *string            `json:"effort,omitempty"`
	Worktree        *AgentWorktreeMove `json:"worktree,omitempty"`
}

type AgentSwitchReceipt struct {
	Workspace      string             `json:"workspace,omitempty"`
	ContinuationID string             `json:"continuationId,omitempty"`
	ID             string             `json:"id"`
	Thread         string             `json:"thread"`
	State          string             `json:"state"`
	Phase          string             `json:"phase"`
	Reason         string             `json:"reason,omitempty"`
	Target         *Target            `json:"target,omitempty"`
	Request        AgentSwitchRequest `json:"request"`
	Ref            string             `json:"ref,omitempty"`
	Handle         string             `json:"handle,omitempty"`
}

// WorktreeHandoffOrigin lets a receiving client locate its own parked files and note.
type WorktreeHandoffOrigin struct {
	EditorID string       `json:"editorId"`
	ID       string       `json:"id"`
	From     ReviewTarget `json:"from"`
	Epoch    string       `json:"epoch"`
}

// SavedConversationScope identifies the enrolled source of a browser selection.
type SavedConversationScope struct {
	Profile string `json:"profile"`
	Account string `json:"account"`
	CWD     string `json:"cwd"`
}

type AppHistoryRequest struct {
	Selection  *SavedConversationScope `json:"selection,omitempty"`
	LinkedFile *LinkedFileSelection    `json:"linkedFile,omitempty"`
	Thread     string                  `json:"thread"`
	Item       string                  `json:"item,omitempty"`
	After      string                  `json:"after,omitempty"`
}
