package api

const AgentDelegationsPath = "/v1/agent-delegations/"

type DelegationModes struct {
	Permission  string `json:"permission"`
	Interaction string `json:"interaction"`
}

func (m DelegationModes) Valid() bool {
	switch m.Permission {
	case "Supervised", "Auto-accept edits", "Auto", "Full access":
		return m.Interaction == "plan" || m.Interaction == "default"
	}
	return false
}

// Stable provider-independent order, enforced before a child contacts its provider.
func (m DelegationModes) Select(runtime, interaction string) (DelegationModes, bool) {
	labels := []string{"Supervised", "Auto-accept edits", "Auto", "Full access"}
	keys := []string{"approval-required", "auto-accept-edits", "auto", "full-access"}
	if !m.Valid() {
		return DelegationModes{}, false
	}
	if runtime != "" {
		current, choice := -1, -1
		for i := range keys {
			if labels[i] == m.Permission {
				current = i
			}
			if keys[i] == runtime {
				choice = i
			}
		}
		if choice < 0 || choice > current {
			return DelegationModes{}, false
		}
		m.Permission = labels[choice]
	}
	if interaction != "" {
		if interaction != "plan" && (interaction != "default" || m.Interaction == "plan") {
			return DelegationModes{}, false
		}
		m.Interaction = interaction
	}
	return m, true
}

type AgentDelegationRequest struct {
	SessionProtocol       string       `json:"sessionProtocol"`
	Parent                ReviewTarget `json:"parent"`
	Epoch                 string       `json:"epoch"`
	Run                   string       `json:"run"`
	Machine               string       `json:"machine"`
	Profile               string       `json:"profile"`
	CWD                   string       `json:"cwd"`
	Prompt                string       `json:"prompt"`
	Name                  string       `json:"name,omitempty"`
	Group                 string       `json:"group,omitempty"`
	Model                 *string      `json:"model,omitempty"`
	Effort                *string      `json:"effort,omitempty"`
	RuntimeMode           string       `json:"runtimeMode,omitempty"`
	InteractionMode       string       `json:"interactionMode,omitempty"`
	ExpectedAccount       string       `json:"expectedAccount,omitempty"`
	AdditionalDirectories []string     `json:"additionalDirectories,omitempty"`
	TrustAdditionalDirs   bool         `json:"trustAdditionalDirs,omitempty"`
	Scratch               bool         `json:"scratch,omitempty"`
	NewWorktree           bool         `json:"newWorktree,omitempty"`
}

type AgentDelegation struct {
	AgentDelegationRequest
	ID             string                 `json:"id"`
	InputID        string                 `json:"inputId"`
	WakeID         string                 `json:"wakeId"`
	LaunchCWD      string                 `json:"launchCwd"`
	Modes          DelegationModes        `json:"modes"`
	State          string                 `json:"state"`
	Reason         string                 `json:"reason,omitempty"`
	Child          *Target                `json:"child,omitempty"`
	Input          *ReviewReceipt         `json:"input,omitempty"`
	Notice         string                 `json:"notice,omitempty"`
	InputAttempted bool                   `json:"inputAttempted,omitempty"`
	ProcessedStops []string               `json:"processedStops,omitempty"`
	StoppedAt      string                 `json:"stoppedAt,omitempty"`
	StopID         string                 `json:"stopId,omitempty"`
	Wake           *ReviewDeliveryRequest `json:"wake,omitempty"`
}
