package api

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

// Consent names the account, actual directory and native trust scope that the
// caller inspected. Home consent is launch-scoped. A project decision names
// a launch only for its exact planned scratch directory.
type AgentWorkspaceTrustTarget struct {
	Profile  string `json:"profile"`
	Provider string `json:"provider"`
	Account  string `json:"account"`
	CWD      string `json:"cwd"`
	Root     string `json:"root"`
	Scope    string `json:"scope"`
	LaunchID string `json:"launchId,omitempty"`
}

// The gateway's strict JSON codec requires explicit flat wire fields.
type AgentWorkspaceTrustGrant struct {
	Profile         string `json:"profile"`
	Provider        string `json:"provider"`
	Account         string `json:"account"`
	CWD             string `json:"cwd"`
	Root            string `json:"root"`
	Scope           string `json:"scope"`
	LaunchID        string `json:"launchId,omitempty"`
	SessionProtocol string `json:"sessionProtocol"`
}

func (t AgentWorkspaceTrustGrant) Target() AgentWorkspaceTrustTarget {
	return AgentWorkspaceTrustTarget{Profile: t.Profile, Provider: t.Provider, Account: t.Account, CWD: t.CWD, Root: t.Root, Scope: t.Scope, LaunchID: t.LaunchID}
}

type AgentWorkspaceTrustView struct {
	Profile   string `json:"profile"`
	Provider  string `json:"provider"`
	Account   string `json:"account"`
	CWD       string `json:"cwd"`
	Root      string `json:"root"`
	Scope     string `json:"scope"`
	LaunchID  string `json:"launchId,omitempty"`
	ID        string `json:"id,omitempty"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	TrustedBy string `json:"trustedBy,omitempty"`
}

// Applied acknowledges this decision. Observed confirms current native trust
// without attributing it to this action. Replaying a decision never writes trust.
type AgentWorkspaceTrustReceipt = AgentWorkspaceTrustView

func (t AgentWorkspaceTrustView) Target() AgentWorkspaceTrustTarget {
	return AgentWorkspaceTrustTarget{Profile: t.Profile, Provider: t.Provider, Account: t.Account, CWD: t.CWD, Root: t.Root, Scope: t.Scope, LaunchID: t.LaunchID}
}

func (t AgentWorkspaceTrustTarget) WithOutcome(id, state string) AgentWorkspaceTrustView {
	return AgentWorkspaceTrustView{Profile: t.Profile, Provider: t.Provider, Account: t.Account, CWD: t.CWD, Root: t.Root, Scope: t.Scope, LaunchID: t.LaunchID, ID: id, State: state}
}
