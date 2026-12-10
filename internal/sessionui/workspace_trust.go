package sessionui

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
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

func inspectWorkspace(ctx context.Context, execute func(context.Context, fleetclient.Request) fleetclient.Result, host machine.Handle, profile, account, cwd, launchID string, retained, scratch bool) (*workspaceApproval, string) {
	result := execute(ctx, fleetclient.Request{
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
		if view.LaunchID == "" {
			approval.ID = newUUID()
		}
	} else if view.Scope == "session" {
		approval.ID = view.LaunchID
		outcome := approval.observe(ctx, execute, host, false)
		return &outcome, ""
	}
	return approval, ""
}

func (a workspaceApproval) observe(ctx context.Context, execute func(context.Context, fleetclient.Request) fleetclient.Result, host machine.Handle, grant bool) workspaceApproval {
	if grant {
		body, _ := json.Marshal(a.Target)
		// A lost or malformed reply is ambiguous. Read back the same decision,
		// including when the host already returned a successful PUT.
		execute(ctx, fleetclient.Request{
			Operation: "workspace-trust", TrustVerb: "grant", MachineID: host, ID: a.ID, Text: string(body),
		})
	}
	result := execute(ctx, fleetclient.Request{Operation: "workspace-trust", TrustVerb: "observe", MachineID: host, ID: a.ID})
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

func (a workspaceApproval) lines(host string, profile identity.Identity, action string, width, capacity int, offset *int) []string {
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
		"host " + displaytext.SingleLine(host), "profile " + profile.Mark(),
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
