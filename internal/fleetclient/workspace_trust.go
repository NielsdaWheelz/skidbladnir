package fleetclient

import (
	"context"
	"net/http"
	"path"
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
	return validWorkspaceDirectory(target.CWD) && validWorkspaceDirectory(target.Root) &&
		target.Profile != "" && target.Provider == "Claude" && api.ValidSHA256(target.Account) &&
		(target.Scope == "project" && target.LaunchID == "" ||
			target.Scope == "session" && target.CWD == target.Root &&
				(target.LaunchID == "" || api.ValidUUID(target.LaunchID)))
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

	route := wireRoute{path: api.AgentWorkspaceTrustPath, status: http.StatusOK}
	var input any
	var target api.AgentWorkspaceTrustTarget
	switch request.TrustVerb {
	case "inspect":
		route.method = http.MethodPost
		input = api.AgentWorkspaceTrustInspect{Profile: request.Profile, CWD: request.CWD, LaunchID: request.TrustLaunchID, Scratch: request.Scratch}
	case "grant":
		if !api.ValidUUID(request.ID) || strictjson.Decode([]byte(request.Text), &target) != nil ||
			!validWorkspaceTrustTarget(target) || target.Scope == "session" && target.LaunchID != request.ID {
			return Failed("invalid_input", "not_sent")
		}
		route.method, route.write = http.MethodPut, true
		route.path += "/" + request.ID
		input = api.AgentWorkspaceTrustGrant{
			Profile: target.Profile, Provider: target.Provider, Account: target.Account,
			CWD: target.CWD, Root: target.Root, Scope: target.Scope, LaunchID: target.LaunchID,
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
	var result api.AgentWorkspaceTrustView
	valid := strictjson.Decode(encoded, &result) == nil && validWorkspaceTrustTarget(result.Target())
	if result.TrustedBy != "" {
		valid = valid && result.Scope == "project" && validWorkspaceDirectory(result.TrustedBy) &&
			(result.State == "trusted" || (result.State == "applied" || result.State == "observed") &&
				(result.CWD == result.Root || result.TrustedBy == result.Root))
	}
	if request.TrustVerb == "inspect" {
		valid = valid && result.ID == "" && result.Profile == request.Profile && result.Reason == "" &&
			(result.Scope != "session" || result.LaunchID == request.TrustLaunchID) &&
			(result.State == "trusted" || result.State == "needs_approval")
	} else {
		valid = valid && result.ID == request.ID &&
			(result.Scope != "session" || result.LaunchID == request.ID) &&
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
