package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Request members decode null as absent. A pointer marks a member whose
// absence answers differently from its empty value.
type createSessionRequest struct {
	Profile          string          `json:"profile"`
	ExpectedAccount  string          `json:"expectedAccount"`
	Model            *string         `json:"model"`
	Effort           *string         `json:"effort"`
	Kind             string          `json:"kind"`
	CWD              *string         `json:"cwd"`
	OptionalTmuxName *string         `json:"optionalTmuxName"`
	Objective        *string         `json:"objective"`
	Group            *string         `json:"group"`
	Parent           *api.SessionRef `json:"parent"`
	Admission        string          `json:"admission"`
	Protocol         int             `json:"protocol"`
}

// identityRequest addresses a session lifetime: shell creation and deletion.
type identityRequest struct {
	IdentityToken string `json:"identityToken"`
}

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

func (gateway *Gateway) listSessions(writer http.ResponseWriter, request *http.Request) {
	ctx, cancel := context.WithTimeout(request.Context(), 5*time.Second)
	defer cancel()
	inventory, failures, err := gateway.agents.Inventory(ctx)
	for _, failure := range failures {
		gateway.logObservationFailure(failure.TmuxID, failure.Reason, failure.Elapsed)
	}
	if err != nil {
		writeError(writer, sessionFailure(err))
		return
	}
	// inventory.Profiles is the one settings snapshot every launch profile and agent profile in it names.
	document := api.Inventory{
		TerminalUnavailable: inventory.TerminalUnavailable,
		Machine:             gateway.apiMachine(),
		ObservedAt:          inventory.ObservedAt.UTC(),
		Recovery:            api.InventoryRecovery{Recovery: inventory.Recovery, HostNotice: inventory.Recovery.Notice()},
		Profiles:            make([]api.Profile, len(inventory.Profiles)),
		Sessions:            make([]api.Session, len(inventory.Sessions)),
	}
	for index, profile := range inventory.Profiles {
		document.Profiles[index] = apiProfile(profile)
	}
	statusProtocol := request.Header.Get(api.StatusProtocolHeader)
	for index, session := range inventory.Sessions {
		document.Sessions[index] = apiSession(session, statusProtocol)
	}
	// The five-second budget covers enrichment and projection: a late inventory fails whole.
	if ctx.Err() != nil {
		writeError(writer, errorInternal)
		return
	}
	address := func(session api.Session) api.Target {
		if session.Open.Target != nil {
			return *session.Open.Target
		}
		return api.Target{TmuxID: session.TmuxID}
	}
	slices.SortFunc(document.Sessions, func(a, b api.Session) int {
		return api.CompareSessionAddresses(address(a), address(b))
	})
	writer.Header().Add("Vary", api.StatusProtocolHeader)
	writeJSON(writer, http.StatusOK, document, nil)
}

func (gateway *Gateway) createSession(writer http.ResponseWriter, request *http.Request) {
	startedAt := time.Now()
	if request.Header.Get(api.PassageProtocolHeader) != api.PassageProtocol {
		writeError(writer, errorPassageClientMismatch)
		return
	}
	input, ok := decodeJSON[createSessionRequest](writer, request)
	if !ok {
		return
	}
	if (input.Parent != nil || input.Admission != "") && input.Protocol != api.BranchProtocol {
		writeError(writer, errorBranchProtocolMismatch)
		return
	}
	if input.CWD == nil || (input.Parent == nil) != (input.Admission == "") || input.Parent != nil && (!sessions.ValidSessionRef(*input.Parent) || !sessions.ValidBranchID(input.Admission)) {
		writeError(writer, errorInvalidRequest)
		return
	}
	if input.Kind != "terminal" || input.Profile != "" || input.ExpectedAccount != "" || input.Model != nil || input.Effort != nil {
		writeError(writer, errorInvalidRequest)
		return
	}
	// Present but empty is invalid; absent means none.
	if input.OptionalTmuxName != nil && *input.OptionalTmuxName == "" {
		writeError(writer, errorSessionNameInvalid)
		return
	}
	if input.Objective != nil && *input.Objective == "" {
		writeError(writer, errorObjectiveInvalid)
		return
	}
	label, err := group.ParseDraft(valueOf(input.Group))
	if err != nil || input.Group != nil && label.IsUnassigned() {
		writeError(writer, errorGroupInvalid)
		return
	}
	create := sessions.TerminalInput{
		Parent: input.Parent, Admission: input.Admission,
		CWD:              *input.CWD,
		OptionalTmuxName: valueOf(input.OptionalTmuxName),
		Objective:        valueOf(input.Objective),
		Group:            label,
	}
	created, err := gateway.sessions.CreateTerminal(request.Context(), create)
	gateway.completeCreation(writer, request, created, err, startedAt)
}

func (gateway *Gateway) createShell(writer http.ResponseWriter, request *http.Request) {
	startedAt := time.Now()
	input, ok := decodeJSON[identityRequest](writer, request)
	if !ok {
		return
	}
	if input.IdentityToken == "" {
		writeError(writer, errorInvalidRequest)
		return
	}
	created, err := gateway.sessions.CreateShell(request.Context(), sessions.ShellInput{TmuxID: request.PathValue("tmuxId"), IdentityToken: input.IdentityToken})
	gateway.completeCreation(writer, request, created, err, startedAt)
}

func (gateway *Gateway) completeCreation(writer http.ResponseWriter, request *http.Request, created sessions.ObservedSession, err error, startedAt time.Time) {
	ctx := request.Context()
	if errors.Is(err, sessions.ErrCreateDispatchUnknown) {
		failure := errorInternal
		failure.Dispatch = "unknown"
		failure.Target = created.Target()
		writeError(writer, failure)
		return
	}
	if err != nil {
		writeError(writer, sessionFailure(err))
		return
	}
	// Session.Created times creation alone; the status observation below is response latency.
	elapsed := time.Since(startedAt)
	observing := time.Now()
	created.Session = gateway.agents.EnrichCreated(ctx, created.Session)
	if status := created.Session.TerminalStatus; status.Source == api.SourceUnavailable {
		gateway.logObservationFailure(created.Session.TmuxID, status.Reason, time.Since(observing))
	}
	attrs := []any{"skidbladnir.duration.ms", elapsed.Milliseconds(), "skidbladnir.session.tmux_id", created.Session.TmuxID}
	if created.Session.LaunchProfile != "" {
		attrs = append(attrs, "skidbladnir.session.launch_profile", string(created.Session.LaunchProfile))
	}
	gateway.logger.Info("Session.Created", attrs...)
	writeJSON(writer, http.StatusCreated, api.ObservedSession{ObservedAt: created.ObservedAt.UTC(), Session: apiSession(created.Session, request.Header.Get(api.StatusProtocolHeader))}, nil)
}

func (gateway *Gateway) killSession(writer http.ResponseWriter, request *http.Request) {
	ctx, cancel := context.WithTimeout(request.Context(), 10*time.Second)
	defer cancel()
	tmuxID := request.PathValue("tmuxId")
	input, ok := decodeJSON[struct {
		IdentityToken string              `json:"identityToken"`
		Managed       *api.PeerForeground `json:"managed,omitempty"`
		PaneID        string              `json:"paneId,omitempty"`
		CloseID       string              `json:"closeId,omitempty"`
		Protocol      int                 `json:"protocol"`
	}](writer, request)
	if !ok {
		return
	}
	if input.CloseID != "" && input.Protocol != api.BranchProtocol {
		writeError(writer, errorBranchProtocolMismatch)
		return
	}
	if api.ValidUUID(tmuxID) {
		if input.IdentityToken != "" || input.PaneID != "" || input.Managed == nil ||
			!api.ValidPeerForeground(*input.Managed) || !sessions.ValidBranchID(input.CloseID) {
			writeError(writer, errorInvalidRequest)
			return
		}
		if err := gateway.sessions.CloseManaged(ctx, tmuxID, input.CloseID, *input.Managed); err != nil {
			writeError(writer, terminalFailure(err))
			return
		}
		writer.WriteHeader(http.StatusNoContent)
		return
	}
	if input.IdentityToken == "" || input.CloseID != "" && !sessions.ValidBranchID(input.CloseID) {
		writeError(writer, errorInvalidRequest)
		return
	}
	mode := "terminal"
	if input.Managed != nil {
		if !api.ValidPeerForeground(*input.Managed) || input.PaneID == "" || input.CloseID == "" {
			writeError(writer, errorInvalidRequest)
			return
		}
		mode = "managed"
	} else if input.PaneID != "" {
		writeError(writer, errorInvalidRequest)
		return
	}
	closeID, err := gateway.sessions.BeginClose(ctx, tmuxID, input.IdentityToken, input.PaneID, "", mode, input.CloseID)
	if err != nil {
		writeError(writer, terminalFailure(err))
		return
	}
	err = gateway.closeSession(ctx, sessions.KillInput{TmuxID: tmuxID, IdentityToken: input.IdentityToken, CloseID: closeID, Managed: input.Managed})
	if err != nil {
		writeError(writer, terminalFailure(err))
		return
	}
	writer.WriteHeader(http.StatusNoContent)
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

func apiProfile(profile agentruntime.Profile) api.Profile {
	wire := api.Profile{Interfaces: profile.Interfaces(), Key: string(profile.Key), Label: profile.Label, Provider: profile.Provider.String(), NativeAssignment: profile.NativeAssignment}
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
