package fleetclient

import (
	"context"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// A grant rechecks account and scope before calling the native settings owner.
const workspaceTrustGrantTimeout = 35 * time.Second

func validWorkspaceDirectory(directory string) bool {
	return path.IsAbs(directory) && path.Clean(directory) == directory &&
		len(directory) <= 4096 && !strings.ContainsFunc(directory, displaytext.IsControl)
}

func validWorkspaceTrustTarget(target api.AgentWorkspaceTrustTarget) bool {
	if target.Worktree != (api.WorktreeTrustPlan{}) &&
		(target.Scope != "project" || !target.Worktree.Valid(target.LaunchID, target.CWD)) {
		return false
	}
	return validWorkspaceDirectory(target.CWD) && validWorkspaceDirectory(target.Root) &&
		target.Profile != "" && target.Provider == "Claude" && api.ValidSHA256(target.Account) &&
		(target.LaunchID == "" || target.CWD == target.Root && api.ValidUUID(target.LaunchID)) &&
		(target.Scope == "project" || target.Scope == "session" && target.CWD == target.Root)
}

func (client *Client) workspaceTrust(ctx context.Context, request Request) Result {
	var host peer
	var found bool
	if id := request.MachineID.String(); id != "" {
		host, found = client.peerByMachine(id)
	} else {
		host, found = client.peerByLabel(request.Machine)
	}
	if !found {
		return Failed("machine_unknown", "not_sent")
	}

	return client.workspaceTrustOn(ctx, host, request)
}

// WorkspaceTrustAt resolves the captured host enrollment and route in the same
// roster snapshot that supplies the destination and its authentication.
func (client *Client) WorkspaceTrustAt(ctx context.Context, authority api.HostIdentity, route string, request Request) Result {
	if request.MachineID.String() != authority.Host {
		return Failed("machine_enrollment_unconfirmed", "not_sent")
	}
	target, failure := client.enrolledRoute(authority, route)
	if failure != nil {
		return Result{Error: failure}
	}
	timeout := Timeout
	if request.TrustVerb == "grant" {
		timeout = workspaceTrustGrantTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return client.workspaceTrustOn(ctx, target, request)
}

func (client *Client) workspaceTrustOn(ctx context.Context, host peer, request Request) Result {
	route := wireRoute{path: api.AgentWorkspaceTrustPath, status: http.StatusOK}
	var input any
	var target api.AgentWorkspaceTrustTarget
	switch request.TrustVerb {
	case "inspect":
		route.method = http.MethodPost
		input = api.AgentWorkspaceTrustInspect{Profile: request.Profile, CWD: request.CWD, LaunchID: request.TrustLaunchID, Scratch: request.Scratch}
	case "inspect-worktree":
		if !api.ValidUUID(request.TrustLaunchID) || !api.ValidSHA256(request.ExpectedAccount) {
			return Failed("invalid_input", "not_sent")
		}
		route.method, route.path = http.MethodPost, api.AgentWorktreeTrustPath
		input = api.AgentWorktreeTrustInspect{Profile: request.Profile, Account: request.ExpectedAccount,
			CWD: request.CWD, LaunchID: request.TrustLaunchID, Repositories: request.WorktreeRepositories}
	case "grant":
		if !api.ValidUUID(request.ID) || strictjson.Decode([]byte(request.Text), &target) != nil ||
			!validWorkspaceTrustTarget(target) || (target.Scope == "session" || target.LaunchID != "") && target.LaunchID != request.ID {
			return Failed("invalid_input", "not_sent")
		}
		route.method, route.write = http.MethodPut, true
		route.path += "/" + request.ID
		input = api.AgentWorkspaceTrustGrant{
			Profile: target.Profile, Provider: target.Provider, Account: target.Account,
			CWD: target.CWD, Root: target.Root, Scope: target.Scope, LaunchID: target.LaunchID,
			Worktree: target.Worktree, WorktreeSource: request.CWD, WorktreeRepositories: request.WorktreeRepositories,
			SessionProtocol: api.ManagedSessionProtocol,
		}
	case "observe":
		if !api.ValidUUID(request.ID) {
			return Failed("invalid_input", "not_sent")
		}
		route.method = http.MethodGet
		route.path += "/" + request.ID
	default:
		return Failed("invalid_input", "not_sent")
	}

	var body []byte
	if input != nil {
		var err error
		body, err = api.EncodeJSON(input)
		if err != nil {
			return Failed("invalid_input", "not_sent")
		}
	}
	encoded, failure := client.exchange(ctx, host, request.Operation, route, body, MaximumControlBytes)
	if failure != nil {
		failure.ActionID = request.ID
		return Result{Error: failure}
	}
	if request.TrustVerb == "inspect-worktree" {
		var view api.AgentWorktreeTrustView
		if strictjson.Decode(encoded, &view) != nil || view.LaunchID != request.TrustLaunchID || view.Roots == nil || len(view.Roots) > 130 {
			return Failed("protocol_error", route.dispatch())
		}
		for i, row := range view.Roots {
			if row.Worktree == (api.WorktreeTrustPlan{}) && row.LaunchID != "" ||
				row.Worktree != (api.WorktreeTrustPlan{}) &&
					(row.LaunchID != view.LaunchID || i != len(view.Roots)-1 || row.State != "needs_approval") {
				return Failed("protocol_error", route.dispatch())
			}
			if !validWorkspaceTrustTarget(row.Target()) || row.Profile != request.Profile || row.Account != request.ExpectedAccount ||
				row.CWD != row.Root || row.Scope != "project" || row.ID != "" || row.Reason != "" ||
				!(row.State == "trusted" && row.TrustedBy == row.Root || row.State == "needs_approval" && row.TrustedBy == "") ||
				slices.ContainsFunc(view.Roots[:i], func(other api.AgentWorkspaceTrustView) bool { return other.Root == row.Root }) {
				return Failed("protocol_error", route.dispatch())
			}
		}
		return success(view)
	}
	var result api.AgentWorkspaceTrustView
	valid := strictjson.Decode(encoded, &result) == nil && validWorkspaceTrustTarget(result.Target())
	if result.TrustedBy != "" {
		valid = valid && result.Scope == "project" && validWorkspaceDirectory(result.TrustedBy) &&
			(result.State == "trusted" || (result.State == "applied" || result.State == "observed") &&
				(result.CWD == result.Root || result.TrustedBy == result.Root))
	}
	if request.TrustVerb == "inspect" {
		id := ""
		if result.Scope == "session" || request.Scratch {
			id = request.TrustLaunchID
		}
		valid = valid && result.ID == "" && result.Profile == request.Profile && result.Reason == "" &&
			result.LaunchID == id && result.Worktree == (api.WorktreeTrustPlan{}) && (!request.Scratch || result.Scope == "project") &&
			(result.State == "trusted" || result.State == "needs_approval")
	} else {
		valid = valid && result.ID == request.ID &&
			(result.Scope != "session" && result.LaunchID == "" || result.LaunchID == request.ID) &&
			(result.State == "applied" || result.State == "observed" || result.State == "refused" || result.State == "unknown") &&
			(request.TrustVerb != "grant" || result.Target() == target)
	}
	if !valid {
		result := Failed("protocol_error", route.dispatch())
		result.Error.ActionID = request.ID
		return result
	}
	return success(result)
}
