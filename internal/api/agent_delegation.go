package api

import (
	"encoding/json"
	"slices"
)

const AgentDelegationsPath = "/v1/agent-delegations/"

type DelegationModes struct {
	Permission  string `json:"permission"`
	Interaction string `json:"interaction"`
}

// Runtime permissions use the same stable order for a fresh start and a delegated child.
var PermissionLabels = [...]string{"Supervised", "Auto-accept edits", "Auto", "Full access"}
var permissionKeys = [...]string{"approval-required", "auto-accept-edits", "auto", "full-access"}

func PermissionLabel(key string) string {
	if i := slices.Index(permissionKeys[:], key); i >= 0 {
		return PermissionLabels[i]
	}
	return ""
}

func (m DelegationModes) Valid() bool {
	return slices.Contains(PermissionLabels[:], m.Permission) && (m.Interaction == "plan" || m.Interaction == "default")
}

// Stable provider-independent order, enforced before a child contacts its provider.
func (m DelegationModes) Select(runtime, interaction string) (DelegationModes, bool) {
	if !m.Valid() {
		return DelegationModes{}, false
	}
	if runtime != "" {
		choice := slices.Index(permissionKeys[:], runtime)
		if choice < 0 || choice > slices.Index(PermissionLabels[:], m.Permission) {
			return DelegationModes{}, false
		}
		m.Permission = PermissionLabels[choice]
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
	// An agy profile runs the task as a native assignment over this corpus.
	Assignment *DelegatedAssignment `json:"assignment,omitempty"`
}

type DelegatedAssignment struct {
	OwnConversationTaskControl bool             `json:"ownConversationTaskControl"`
	Files                      []AssignmentFile `json:"files"`
	Billing                    string           `json:"billing"`
}

// DelegatedWorktree records the local parent checkout selection at task admission.
type DelegatedWorktree struct {
	CWD          string   `json:"cwd"`
	BaseRef      string   `json:"baseRef"`
	BaseOID      string   `json:"baseOid,omitempty"`
	Repositories []string `json:"repositories,omitzero"`
}

type AgentDelegation struct {
	Admission       *ChildAdmission `json:"admission,omitempty"`
	EnrollmentScope EnrollmentScope `json:"enrollmentScope,omitempty"`
	AgentDelegationRequest
	ID             string                 `json:"id"`
	InputID        string                 `json:"inputId"`
	WakeID         string                 `json:"wakeId"`
	Worktree       *DelegatedWorktree     `json:"worktree,omitempty"`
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
	Wake           *ReviewDeliveryRequest `json:"wake,omitempty"`
	// Seal is the verified assignment result whose complete answer the wake
	// carries. It is retired at the child once the wake is delivered.
	Seal json.RawMessage `json:"seal,omitempty"`

	// Managed task custody. Older rows and native assignments retain their original delivery contract.
	FollowupOf     *OrchestrationSubject  `json:"followupOf,omitempty"`
	ChildLive      *LiveTarget            `json:"childLive,omitempty"`
	FirstDigest    string                 `json:"firstDigest,omitempty"`
	TaskClaimant   string                 `json:"taskClaimant,omitempty"`
	ReleasePending bool                   `json:"releasePending,omitempty"`
	TaskRef        *OrchestrationSubject  `json:"taskRef,omitempty"`
	FirstInput     *OrchestrationSubject  `json:"firstInput,omitempty"`
	TaskOutcome    *OrchestrationOutcome  `json:"taskOutcome,omitempty"`
	TaskResult     *OrchestrationManifest `json:"taskResult,omitempty"`
	WakeOrder      uint64                 `json:"wakeOrder,omitempty"`
}
