package api

import (
	"path"
	"strings"
)

const AgentWorkspaceTrustPath = "/v1/agent-workspace-trust"
const AgentWorktreeTrustPath = AgentWorkspaceTrustPath + "/worktree"

type AgentWorktreeTrustInspect struct {
	Profile      string   `json:"profile"`
	Account      string   `json:"account"`
	CWD          string   `json:"cwd"`
	LaunchID     string   `json:"launchId"`
	Repositories []string `json:"repositories,omitzero"`
}

type AgentWorktreeTrustView struct {
	LaunchID string                    `json:"launchId"`
	Roots    []AgentWorkspaceTrustView `json:"roots"`
}

type AgentWorkspaceTrustInspect struct {
	Scratch  bool   `json:"scratch,omitempty"`
	Profile  string `json:"profile"`
	CWD      string `json:"cwd"`
	LaunchID string `json:"launchId,omitempty"`
}

// WorktreeTrustPlan names a generated layout, independent of its executor.
type WorktreeTrustPlan struct {
	Root   string `json:"root"`
	Digest string `json:"digest"`
}

func (p WorktreeTrustPlan) Valid(layoutID, cwd string) bool {
	return ValidUUID(layoutID) && ValidSHA256(p.Digest) && path.Base(p.Root) == layoutID &&
		(cwd == p.Root || strings.HasPrefix(cwd, p.Root+"/"))
}

// Consent names native trust for one account and directory. Home, scratch and
// planned worktree permissions also name the exact launch being reviewed.
type AgentWorkspaceTrustTarget struct {
	Profile  string            `json:"profile"`
	Provider string            `json:"provider"`
	Account  string            `json:"account"`
	CWD      string            `json:"cwd"`
	Root     string            `json:"root"`
	Scope    string            `json:"scope"`
	LaunchID string            `json:"launchId,omitempty"`
	Worktree WorktreeTrustPlan `json:"worktree,omitzero"`
}

// The gateway's strict JSON codec requires explicit flat wire fields.
type AgentWorkspaceTrustGrant struct {
	Profile              string            `json:"profile"`
	Provider             string            `json:"provider"`
	Account              string            `json:"account"`
	CWD                  string            `json:"cwd"`
	Root                 string            `json:"root"`
	Scope                string            `json:"scope"`
	LaunchID             string            `json:"launchId,omitempty"`
	Worktree             WorktreeTrustPlan `json:"worktree,omitzero"`
	WorktreeSource       string            `json:"worktreeSource,omitempty"`
	WorktreeRepositories []string          `json:"worktreeRepositories,omitzero"`
	SessionProtocol      string            `json:"sessionProtocol"`
}

func (t AgentWorkspaceTrustGrant) Target() AgentWorkspaceTrustTarget {
	return AgentWorkspaceTrustTarget{Profile: t.Profile, Provider: t.Provider, Account: t.Account, CWD: t.CWD, Root: t.Root, Scope: t.Scope, LaunchID: t.LaunchID, Worktree: t.Worktree}
}

type AgentWorkspaceTrustView struct {
	Profile   string            `json:"profile"`
	Provider  string            `json:"provider"`
	Account   string            `json:"account"`
	CWD       string            `json:"cwd"`
	Root      string            `json:"root"`
	Scope     string            `json:"scope"`
	LaunchID  string            `json:"launchId,omitempty"`
	ID        string            `json:"id,omitempty"`
	State     string            `json:"state"`
	Reason    string            `json:"reason,omitempty"`
	TrustedBy string            `json:"trustedBy,omitempty"`
	Worktree  WorktreeTrustPlan `json:"worktree,omitzero"`
}

// Applied acknowledges this decision. Observed confirms current native trust
// without attributing it to this action. Replaying a decision never writes trust.
type AgentWorkspaceTrustReceipt = AgentWorkspaceTrustView

func (t AgentWorkspaceTrustView) Target() AgentWorkspaceTrustTarget {
	return AgentWorkspaceTrustTarget{Profile: t.Profile, Provider: t.Provider, Account: t.Account, CWD: t.CWD, Root: t.Root, Scope: t.Scope, LaunchID: t.LaunchID, Worktree: t.Worktree}
}

func (t AgentWorkspaceTrustTarget) WithOutcome(id, state string) AgentWorkspaceTrustView {
	return AgentWorkspaceTrustView{Profile: t.Profile, Provider: t.Provider, Account: t.Account, CWD: t.CWD, Root: t.Root, Scope: t.Scope, LaunchID: t.LaunchID, ID: id, State: state, Worktree: t.Worktree}
}
