package api

import "strings"

const AgentWorktreesPath = "/v1/agent-worktrees"
const AgentWorktreeRemovalsPath = AgentWorktreesPath + "/removals/"

type AgentWorktreesRequest struct {
	Profile        string  `json:"profile"`
	Account        string  `json:"account"`
	CWD            string  `json:"cwd"`
	After          string  `json:"after,omitempty"`
	InspectBaseRef *string `json:"inspectBaseRef,omitempty"`
}

type AgentWorktree struct {
	Root         string                `json:"root"`
	Head         string                `json:"head"`
	State        string                `json:"state"`
	Owner        *AgentConversationRow `json:"owner,omitempty"`
	Registration string                `json:"registration,omitempty"`
}

type AgentWorktreeRemoval struct {
	Profile          string `json:"profile"`
	Account          string `json:"account"`
	CWD              string `json:"cwd"`
	Root             string `json:"root"`
	Head             string `json:"head"`
	Registration     string `json:"registration"`
	OwnerThread      string `json:"ownerThread,omitempty"`
	Confirm          bool   `json:"confirm"`
	ConfirmHoldersOf string `json:"confirmHoldersOf,omitempty"`
}

type AgentWorktreeRemovalReceipt struct {
	ActionID string   `json:"actionId"`
	State    string   `json:"state"`
	Reason   string   `json:"reason,omitempty"`
	Holders  []Target `json:"holders,omitempty"`
}

func ValidWorktreeRegistration(stamp string) bool {
	parts := strings.Split(stamp, ":")
	if len(parts) != 4 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 16 || strings.Trim(part, "0123456789abcdef") != "" {
			return false
		}
	}
	return true
}

// An explicit inspection always returns the requested physical root. An empty
// head or base oid means the selected project or base is ineligible.
type AgentGitProject struct {
	Root    string `json:"root"`
	Head    string `json:"head,omitempty"`
	Branch  string `json:"branch,omitempty"`
	BaseRef string `json:"baseRef,omitempty"`
	BaseOID string `json:"baseOid,omitempty"`
}

type AgentWorktreePage struct {
	Project   *AgentGitProject `json:"project,omitempty"`
	Account   string           `json:"account"`
	CWD       string           `json:"cwd"`
	Worktrees []AgentWorktree  `json:"worktrees"`
	Next      string           `json:"next,omitempty"`
}
