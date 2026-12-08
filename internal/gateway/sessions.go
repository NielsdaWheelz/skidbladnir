package gateway

import (
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type namingRequest struct {
	Mode string  `json:"mode"`
	Name *string `json:"name"`
}

// valid reports whether the naming has its mode's shape: automatic has no name, manual has one.
func (field namingRequest) valid() bool {
	return field.Mode == "automatic" && field.Name == nil || field.Mode == "manual" && field.Name != nil
}

func (field namingRequest) naming() sessions.Naming {
	return sessions.Naming{Mode: api.NameMode(field.Mode), Name: valueOf(field.Name)}
}

type renameSessionRequest struct {
	ExpectedNaming *namingRequest `json:"expectedNaming"`
	Naming         *namingRequest `json:"naming"`
	IdentityToken  string         `json:"identityToken"`
}

type setSessionGroupRequest struct {
	IdentityToken string  `json:"identityToken"`
	Group         *string `json:"group"`
}

func (gateway *Gateway) renameSession(writer http.ResponseWriter, request *http.Request) {
	input, ok := decodeJSON[renameSessionRequest](writer, request)
	if !ok {
		return
	}
	if input.ExpectedNaming == nil || input.Naming == nil || !input.ExpectedNaming.valid() || !input.Naming.valid() || input.IdentityToken == "" {
		writeError(writer, errorInvalidRequest)
		return
	}
	err := gateway.sessions.Rename(request.Context(), sessions.RenameInput{TmuxID: request.PathValue("tmuxId"), IdentityToken: input.IdentityToken, ExpectedNaming: input.ExpectedNaming.naming(), Naming: input.Naming.naming()})
	if err != nil {
		writeError(writer, sessionFailure(err))
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

func (gateway *Gateway) setSessionGroup(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("tmuxId")
	if !tmux.ValidID(id, '$') {
		writeError(writer, errorInvalidRequest)
		return
	}
	input, ok := decodeJSON[setSessionGroupRequest](writer, request)
	if !ok {
		return
	}
	if input.IdentityToken == "" || input.Group == nil {
		writeError(writer, errorInvalidRequest)
		return
	}
	label, err := group.ParseDraft(*input.Group)
	if err != nil {
		writeError(writer, errorGroupInvalid)
		return
	}
	err = gateway.sessions.SetGroup(request.Context(), sessions.SetGroupInput{
		TmuxID: id, IdentityToken: input.IdentityToken, Group: label,
	})
	if errors.Is(err, sessions.ErrGroupDispatchUnknown) {
		failure := errorInternal
		failure.Dispatch = "unknown"
		writeError(writer, failure)
		return
	}
	if err != nil {
		writeError(writer, sessionFailure(err))
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

func apiProfile(profile agentruntime.Profile, levels []string) api.Profile {
	wire := api.Profile{Interfaces: profile.Interfaces(), Key: string(profile.Key), Label: profile.Label, Provider: profile.Provider.String(), NativeAssignment: profile.NativeAssignment}
	if len(wire.Interfaces) != 0 {
		wire.Placements = make(map[api.LaunchMode][]api.WorkspacePlacement, len(wire.Interfaces))
		wire.ExtraDirectories = make(map[api.LaunchMode]api.ExtraDirectoryCapability, len(wire.Interfaces))
		wire.Access = make(map[api.LaunchMode]api.LaunchAccess, len(wire.Interfaces))
		for _, mode := range wire.Interfaces {
			wire.Placements[mode] = profile.Placements(mode)
			wire.ExtraDirectories[mode] = profile.ExtraDirectories(mode)
			switch {
			case mode == api.LaunchNative:
				wire.Access[mode] = api.FixedLaunchAccess(api.AccessProviderSettings)
			case profile.Provider == agentruntime.ProviderAntigravity:
				wire.Access[mode] = api.FixedLaunchAccess(api.AccessSandboxedReview)
			default:
				wire.Access[mode] = api.SelectableLaunchAccess(levels)
			}
		}
	}
	if profile.NativeUnavailable != "" || profile.ManagedUnavailable != "" {
		wire.Unavailable = make(map[api.LaunchMode]string, 2)
		if profile.NativeUnavailable != "" {
			wire.Unavailable[api.LaunchNative] = profile.NativeUnavailable
		}
		if profile.ManagedUnavailable != "" {
			wire.Unavailable[api.LaunchManaged] = profile.ManagedUnavailable
		}
	}
	// An absent account home omits this profile's quota scope without hiding its terminal launch.
	if scope, err := agentruntime.AccountScope(profile); err == nil {
		wire.AccountScope = scope
	}
	if profile.Provider == agentruntime.ProviderAntigravity {
		wire.ManagedAccountScope, _ = agentruntime.ActiveAntigravityScope(profile)
	}
	return wire
}

func apiSession(session sessions.Session, statusProtocol string) api.Session {
	open := session.Open()
	status := session.TerminalStatus.ForProtocol(statusProtocol)
	wire := api.Session{Open: open, RawPanes: session.RawPanes, Parent: session.Parent, ParentRevision: session.ParentRevision, ParentUnresolved: session.ParentUnresolved, Previous: session.Previous,
		TerminalStatus:  status,
		Connection:      session.Connection,
		TmuxID:          session.TmuxID,
		ActivePaneID:    session.ActivePaneID,
		TmuxName:        session.TmuxName,
		NameMode:        session.NameMode,
		IdentityToken:   session.IdentityToken,
		Character:       api.Character{Key: session.Character.Key, DisplayName: session.Character.DisplayName},
		LaunchProfile:   string(session.LaunchProfile),
		Objective:       session.Objective,
		Group:           session.Group.String(),
		CWD:             session.CWD,
		ActiveCommand:   session.ActiveCommand,
		AttachedClients: session.AttachedClients,
		Status:          api.PresentStatus(status, session.Agent != nil, open, time.Time{}),
	}
	if agent := session.Agent; agent != nil {
		wire.Agent = &api.Agent{PaneID: session.ActivePaneID, StartIdentity: string(agent.StartIdentity), Provider: agent.Provider.String(), PID: int64(agent.PID), Profile: string(agent.Profile), Label: session.AgentLabel}
		if open.Kind == "managed" {
			wire.Agent.SessionProtocol = api.ManagedSessionProtocol
			wire.ManagedCloseUnqualified = session.ManagedCloseUnqualified
		}
	}
	return wire
}
