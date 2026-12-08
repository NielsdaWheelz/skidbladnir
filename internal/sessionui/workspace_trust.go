package sessionui

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/charmbracelet/x/ansi"
)

type workspaceApproval struct {
	Target    api.AgentWorkspaceTrustTarget `json:"target"`
	InputCWD  string                        `json:"inputCwd"`
	ID        string                        `json:"id,omitempty"`
	State     string                        `json:"state"`
	Reason    string                        `json:"reason,omitempty"`
	TrustedBy string                        `json:"trustedBy,omitempty"`
}

func (a workspaceApproval) ready() bool {
	return a.State == "trusted" || a.State == "applied" || a.State == "observed"
}

func (a workspaceApproval) matches(profile, account, cwd, launchID string) bool {
	t := a.Target
	return t.Profile == profile && t.Provider == "Claude" && t.Account == account && a.InputCWD == cwd &&
		(t.Scope == "project" && t.LaunchID == "" || t.Scope == "session" && t.LaunchID == launchID)
}

func inspectWorkspace(ctx context.Context, client *fleetclient.Client, host machine.Handle, profile, account, cwd, launchID string, retained, scratch bool) (*workspaceApproval, string) {
	result := client.Execute(ctx, fleetclient.Request{
		Operation: "workspace-trust", TrustVerb: "inspect", Scratch: scratch, MachineID: host, Profile: profile, CWD: cwd, TrustLaunchID: launchID,
	})
	if !result.OK {
		return nil, "could not verify workspace trust on the selected host · " + displaytext.SingleLine(reviewError(result.Error))
	}
	view := result.Value.(api.AgentWorkspaceTrustView)
	if view.Account != account {
		return nil, "the selected Claude account changed · choose it again"
	}
	if retained && view.CWD != cwd {
		return nil, "the saved conversation directory changed · choose it again"
	}
	approval := &workspaceApproval{Target: view.Target(), InputCWD: cwd, State: view.State, TrustedBy: view.TrustedBy}
	if view.State == "needs_approval" {
		approval.ID = view.LaunchID
		if view.Scope == "project" {
			approval.ID = newUUID()
		}
	} else if view.Scope == "session" {
		approval.ID = view.LaunchID
		outcome := approval.observe(ctx, client, host, false)
		return &outcome, ""
	}
	return approval, ""
}

func (a workspaceApproval) observe(ctx context.Context, client *fleetclient.Client, host machine.Handle, grant bool) workspaceApproval {
	if grant {
		body, _ := json.Marshal(a.Target)
		// A lost or malformed reply is ambiguous. Read back the same decision,
		// including when the host already returned a successful PUT.
		client.Execute(ctx, fleetclient.Request{
			Operation: "workspace-trust", TrustVerb: "grant", MachineID: host, ID: a.ID, Text: string(body),
		})
	}
	result := client.Execute(ctx, fleetclient.Request{Operation: "workspace-trust", TrustVerb: "observe", MachineID: host, ID: a.ID})
	a.State, a.Reason, a.TrustedBy = "unknown", "", ""
	if result.OK {
		receipt := result.Value.(api.AgentWorkspaceTrustView)
		if receipt.ID == a.ID && receipt.Target() == a.Target {
			a.State, a.Reason, a.TrustedBy = receipt.State, displaytext.SingleLine(receipt.Reason), receipt.TrustedBy
		}
	}
	return a
}

func (a workspaceApproval) caption(action string) string {
	switch a.State {
	case "needs_approval":
		return "y approves workspace · esc edits draft"
	case "unknown":
		return "enter checks approval · esc parks draft"
	case "refused":
		if a.Reason != "" {
			return "approval refused · " + a.Reason
		}
		return "approval refused · esc edits draft"
	default:
		return "workspace verified · " + action
	}
}

func (a workspaceApproval) lines(host, action string, width, capacity int, offset *int) []string {
	width, capacity = max(1, width), max(1, capacity)
	scope := "stored in the selected Claude account"
	authority := "trust root " + strconv.QuoteToGraphic(a.Target.Root)
	if a.TrustedBy != "" {
		authority = "trusted folder " + strconv.QuoteToGraphic(a.TrustedBy)
	}
	if a.Target.Scope == "session" {
		scope = "this home launch only · " + a.Target.LaunchID
	}
	fields := []string{
		"host " + displaytext.SingleLine(host), "claude profile " + strconv.QuoteToGraphic(a.Target.Profile),
		"account " + a.Target.Account, "directory " + strconv.QuoteToGraphic(a.Target.CWD),
		authority, scope,
	}
	if a.State == "unknown" && a.Target.Scope == "project" {
		fields = append(fields, "decision "+a.ID)
	}
	var details []string
	for _, line := range fields {
		for row := range strings.SplitSeq(ansi.Hardwrap(line, width, true), "\n") {
			details = append(details, row)
		}
	}
	// Keep room for a sticky action cue and allow long canonical paths to be read whole.
	room := max(1, capacity-1)
	*offset = min(*offset, max(0, len(details)-room))
	action = a.caption(action)
	if len(details) > room {
		action = "↑↓ details · " + action
	}
	return append([]string{ansi.Truncate(action, width, "…")}, details[*offset:min(len(details), *offset+room)]...)
}

type createTrust struct {
	request fleetclient.Request
	view    *workspaceApproval
}

type createTrustResponse struct {
	attempt *createTrust
	result  *workspaceApproval
	problem string
}

func (m *model) inspectCreateWorkspace(request fleetclient.Request, account string) tea.Cmd {
	attempt := &createTrust{request: request}
	m.form.trust, m.busy = attempt, true
	ctx, client := m.ctx, m.client
	profile := request.Profile
	if profile == "" {
		profile = m.resolvedDraftProfile()
	}
	trustID := request.ID
	if key, ok := api.ParseOperationKey(trustID); ok {
		trustID = key.ID
	}
	return func() tea.Msg {
		result, problem := inspectWorkspace(ctx, client, request.MachineID, profile, account, request.CWD, trustID, request.Conversation != nil, request.Scratch)
		return createTrustResponse{attempt, result, problem}
	}
}

func (m *model) observeCreateWorkspace(grant bool) tea.Cmd {
	attempt := m.form.trust
	approval := *attempt.view
	attempt.view.State, m.busy = "unknown", true
	ctx, client, host := m.ctx, m.client, attempt.request.MachineID
	return func() tea.Msg {
		outcome := approval.observe(ctx, client, host, grant)
		return createTrustResponse{attempt: attempt, result: &outcome}
	}
}

func (m *model) settleCreateWorkspace(msg createTrustResponse) {
	if m.form.trust != msg.attempt {
		return
	}
	m.busy = false
	msg.attempt.view = msg.result
	if msg.problem != "" {
		m.form.trust = nil
		m.fail(msg.problem)
	}
}

func (m *model) createTrustKeys() []key {
	attempt := m.form.trust
	view := attempt.view
	if view == nil {
		return nil
	}
	scopeCheck := func(m *model) string {
		if p := m.form.send; p != nil && p.open && p.next < len(p.requests) && p.requests[p.next].ID == attempt.request.ID {
			peer := m.draftPeer()
			if peer != nil && peer.OK && peer.Machine == attempt.request.MachineID.String() {
				for _, profile := range peer.Profiles {
					if profile.Supports(api.LaunchManaged) && profile.Provider == "Claude" && profile.Key == view.Target.Profile && profile.AccountScope == view.Target.Account {
						return ""
					}
				}
			}
			return "the selected Claude account changed · choose it again"
		}
		scope, refusal := m.retainedScope()
		if refusal != "" {
			return refusal
		}
		if scope.machine != attempt.request.MachineID.String() || scope.profile != view.Target.Profile ||
			scope.account != view.Target.Account || scope.provider != "Claude" {
			return "the selected Claude account changed · edit the draft and choose it again"
		}
		return ""
	}
	escapeLabel := "edit draft"
	if view.State == "unknown" {
		escapeLabel = "park draft"
	}
	keys := []key{
		{keys: []string{"up"}, keepsResult: true, act: func(m *model) tea.Cmd { m.form.trustOffset = max(0, m.form.trustOffset-1); return nil }},
		{keys: []string{"down"}, keepsResult: true, act: func(m *model) tea.Cmd { m.form.trustOffset++; return nil }},
		{keys: []string{"esc"}, show: "esc", label: escapeLabel, keep: true,
			act: func(m *model) tea.Cmd {
				if view.State == "unknown" {
					return m.parkCreateDraft("approval parked · N checks the same decision")
				}
				m.form.trust, m.form.trustOffset = nil, 0
				return nil
			}},
	}
	switch {
	case view.State == "needs_approval":
		keys = append(keys, key{keys: []string{"y"}, show: "y", label: "approve workspace", rank: 1, can: scopeCheck,
			act: func(m *model) tea.Cmd { return m.observeCreateWorkspace(true) }})
	case view.State == "unknown":
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "check approval", rank: 1,
			act: func(m *model) tea.Cmd { return m.observeCreateWorkspace(false) }})
	case view.ready():
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: m.draftCreateLabel(), rank: 1,
			can: func(m *model) string {
				if refusal := scopeCheck(m); refusal != "" {
					return refusal
				}
				_, refusal, _ := m.draftRequest()
				return refusal
			},
			act: func(m *model) tea.Cmd {
				request := attempt.request
				request.ExpectedAccount = view.Target.Account
				if !request.Scratch {
					request.CWD = view.Target.CWD
				}
				if p := m.form.send; p != nil && p.open && p.next < len(p.requests) && p.requests[p.next].ID == request.ID {
					p.requests[p.next] = request
					p.next++
					m.form.trust = nil
					return m.checkNextDraftWorkspace()
				}
				m.form.agentLaunch, m.form.trust = &request, nil
				return m.execute(request, m.form.machine.Label)
			}})
	}
	return keys
}
