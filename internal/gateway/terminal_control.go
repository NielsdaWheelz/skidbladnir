package gateway

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentcontrol"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

var (
	errorManagedSessionProtocol  = apiError{api.Error{Code: "ManagedSessionProtocolMismatch", Message: api.ManagedSessionProtocol + " is required for this operation."}, http.StatusConflict}
	errorTerminalTargetChanged   = apiError{api.Error{Code: "TerminalTargetChanged", Message: "the terminal changed. refresh before trying again."}, http.StatusConflict}
	errorTerminalUnavailable     = apiError{api.Error{Code: "TerminalUnavailable", Message: "the terminal is unavailable. open it to inspect before trying again."}, http.StatusConflict}
	errorReplyAddressUnavailable = apiError{api.Error{Code: "ReplyAddressUnavailable", Message: "the original terminal process is unavailable."}, http.StatusConflict}
)

type terminalRequest struct {
	Workspace      string              `json:"workspace,omitempty"`
	InitialProfile string              `json:"initialProfile,omitempty"`
	Listener       string              `json:"listener,omitempty"`
	Root           string              `json:"root,omitempty"`
	Generation     string              `json:"generation,omitempty"`
	Review         *bool               `json:"review"`
	IdentityToken  string              `json:"identityToken"`
	PaneID         string              `json:"paneId"`
	Text           *string             `json:"text"`
	Keys           []string            `json:"keys"`
	MaxBytes       *int                `json:"maxBytes"`
	Explain        *bool               `json:"explain"`
	Foreground     *api.PeerForeground `json:"foreground"`
}

// shaped reports whether input names a target and only the members operation
// admits, each within its bounds. It is the only check of those bounds:
// agentcontrol, sessions and tmux take the values as given. Key names are admitted by tmux.
func (input terminalRequest) shaped(operation string) bool {
	listeners := operation == "listeners" || operation == "stop-listener"
	if (operation == "stop-listener") != (input.Listener != "") {
		return false
	}
	if input.Listener != "" {
		if _, err := hex.DecodeString(input.Listener); err != nil || len(input.Listener) != 64 {
			return false
		}
	}
	if input.Workspace != "" && (operation != "send" || !filepath.IsAbs(input.Workspace) || strings.ContainsRune(input.Workspace, 0)) ||
		input.InitialProfile != "" && operation != "send" || input.Review != nil && operation != "inspect" ||
		input.IdentityToken == "" || !tmux.ValidID(input.PaneID, '%') {
		return false
	}
	if input.Foreground != nil && (operation != "address" && operation != "send" && operation != "stop" || !api.ValidPeerForeground(*input.Foreground)) {
		return false
	}
	if input.Generation != "" && (!api.ValidUUID(input.Generation) || input.Root != "" ||
		operation != "grid" && !listeners && operation != "send" && operation != "inspect" && operation != "stop" && operation != "read") {
		return false
	}
	if operation == "send" && input.Foreground == nil ||
		(operation == "send" || operation == "stop" && input.Foreground != nil) && input.Generation == "" && input.Root == "" {
		return false
	}

	switch operation {
	case "grid", "listeners", "stop-listener":
		return api.ValidUUID(input.Generation) && input.Text == nil && input.Keys == nil && input.MaxBytes == nil && input.Explain == nil
	case "inspect":
		return input.Text == nil && input.Keys == nil && input.MaxBytes == nil
	case "address", "stop":
		return input.Text == nil && input.Keys == nil && input.MaxBytes == nil && input.Explain == nil
	case "read":
		return input.Text == nil && input.Keys == nil && input.Explain == nil &&
			(input.MaxBytes == nil || api.ValidTerminalReadLimit(*input.MaxBytes))
	case "text", "send":
		return input.Keys == nil && input.MaxBytes == nil && input.Explain == nil && input.Text != nil &&
			api.ValidTerminalText(*input.Text)
	case "keys":
		return input.Text == nil && input.MaxBytes == nil && input.Explain == nil && api.ValidTerminalKeyCount(len(input.Keys))
	}
	return false
}

func (gateway *Gateway) managedPeerAddress(w http.ResponseWriter, r *http.Request) {
	thread := r.PathValue("session")
	input, ok := decodeJSON[struct {
		Foreground *api.PeerForeground `json:"foreground,omitempty"`
	}](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(thread) || input.Foreground != nil && !api.ValidPeerForeground(*input.Foreground) {
		writeError(w, errorInvalidRequest)
		return
	}
	address, err := gateway.agents.ManagedAddress(r.Context(), gateway.machine.String(), thread, input.Foreground)
	if err != nil {
		writeError(w, terminalFailure(err))
		return
	}
	writeJSON(w, http.StatusOK, address, nil)
}

func (gateway *Gateway) terminalOperation(writer http.ResponseWriter, request *http.Request) {
	ctx, cancel := context.WithTimeout(request.Context(), 10*time.Second)
	defer cancel()
	id, operation := request.PathValue("tmuxId"), request.PathValue("operation")
	if !tmux.ValidID(id, '$') {
		writeError(writer, errorInvalidRequest)
		return
	}
	input, ok := decodeJSON[terminalRequest](writer, request)
	if !ok {
		return
	}
	if !input.shaped(operation) {
		writeError(writer, errorInvalidRequest)
		return
	}
	if ctx.Err() != nil {
		writeError(writer, terminalFailure(ctx.Err()))
		return
	}
	target := sessions.TerminalTarget{Generation: input.Generation, Root: input.Root, TmuxID: id, IdentityToken: input.IdentityToken, PaneID: input.PaneID}
	var result any
	var err error
	switch operation {
	case "listeners", "stop-listener":
		// Fleet members may share a loopback proxy. Only the installed local
		// bearer receives the synthetic local device identity from Authenticate.
		device, _ := ctx.Value(deviceContextKey{}).(string)
		if !strings.HasPrefix(device, "local-") {
			writeError(writer, apiError{api.Error{Code: "Forbidden", Message: "open this terminal on its host to manage listeners"}, http.StatusForbidden})
			return
		}
		result, err = gateway.sessions.ShellListeners(ctx, target, input.Generation, input.Listener)
	case "grid":
		result, err = gateway.sessions.ReadShellGrid(ctx, target, input.Generation)
	case "inspect":
		// TerminalInspect resolves the target itself, so a failure's duration includes resolution.
		startedAt := time.Now()
		var inspected api.Inspect
		inspected, err = gateway.agents.TerminalInspect(ctx, target, gateway.machine.String(),
			input.Review != nil && *input.Review, input.Explain != nil && *input.Explain)
		if status := inspected.TerminalStatus; status.Source == api.SourceUnavailable {
			gateway.logObservationFailure(id, status.Reason, time.Since(startedAt))
		}
		if err == nil {
			err = gateway.supplementReviewControls(ctx, inspected.Review)
		}
		inspected.TerminalStatus = inspected.TerminalStatus.ForProtocol(request.Header.Get(api.StatusProtocolHeader))
		result = inspected
	case "read":
		limit := 16384
		if input.MaxBytes != nil {
			limit = *input.MaxBytes
		}
		var read api.ReadResult
		if input.Generation == "" {
			_, read, err = gateway.sessions.ReadTerminal(ctx, target, limit)
		} else {
			binding := api.NewOwnedBinding(api.Target{TmuxID: id, IdentityToken: input.IdentityToken, PaneID: input.PaneID}, input.Generation)
			active, lookup := gateway.lifecycle.OwnsTerminal(ctx, binding)
			switch {
			case lookup != nil:
				err = lookup
			case !active:
				err = sessions.ErrTerminalTargetChanged
			default:
				_, read, err = gateway.sessions.ReadOwnedTerminal(ctx, binding, limit)
			}
		}
		if err == nil {
			writeJSONBytes(writer, http.StatusOK, read.EncodeWithin(int(MaximumBodyBytes), func(r api.ReadResult) any { return r }))
			return
		}
	case "address":
		result, err = gateway.agents.TerminalAddress(ctx, gateway.machine.String(), target, input.Foreground)
	case "stop":
		result, err = gateway.agents.StopNative(ctx, target, input.Foreground)
	case "send":
		result, err = gateway.agents.TerminalSend(ctx, target, valueOf(input.Text), input.InitialProfile, input.Workspace, *input.Foreground)
	case "text":
		result, err = gateway.agents.Text(ctx, target, valueOf(input.Text))
	case "keys":
		result, err = gateway.agents.Keys(ctx, target, input.Keys)
	}
	if err != nil {
		writeError(writer, terminalFailure(err))
		return
	}
	writeJSON(writer, http.StatusOK, result, nil)
}

func terminalFailure(err error) apiError {
	var failure apiError
	var blocked *agentcontrol.TerminalInputBlockedError
	switch {
	case errors.As(err, &blocked):
		failure = apiError{api.Error{Code: "TerminalInputBlocked", Message: blocked.Error(), Dispatch: "not_sent"}, http.StatusConflict}
	case errors.Is(err, sessions.ErrBranchWriteUnknown):
		failure = branchFailure(err)
	case errors.Is(err, agentcontrol.ErrReplyUnavailable):
		failure = errorReplyAddressUnavailable
	case errors.Is(err, managedworker.ErrSessionProtocol):
		failure = errorManagedSessionProtocol
	case errors.Is(err, sessions.ErrTerminalTargetChanged):
		failure = errorTerminalTargetChanged
	case errors.Is(err, sessions.ErrTerminalUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		failure = errorTerminalUnavailable
	case errors.Is(err, sessions.ErrTerminalWriteUnknown):
		failure = errorTerminalUnavailable
		failure.Message = "could not confirm terminal input. inspect the terminal before trying again."
		failure.Dispatch = "unknown"
	case errors.Is(err, agentcontrol.ErrInvalidInput):
		failure = errorInvalidRequest
	default:
		failure = sessionFailure(err)
	}
	return failure
}

func (gateway *Gateway) supplementReviewControls(ctx context.Context, controls *api.ReviewControls) error {
	if controls == nil || controls.SessionProtocol != api.ManagedSessionProtocol || !api.ValidUUID(controls.Epoch) || controls.Target.Thread == "" {
		return nil
	}
	offers, err := gateway.currentQuestionOffers(ctx, controls.Target, controls.PendingInteractions)
	if err != nil {
		return err
	}
	tasks, err := gateway.scheduledTasks(ctx, controls.Target)
	if err != nil {
		return err
	}
	controls.Awaiting, err = gateway.currentAwaiting(ctx, controls.Target, controls.Awaiting)
	if err != nil {
		return err
	}
	controls.PendingInteractions = offers
	work, actions := scheduleOffers(controls.Target, tasks)
	menu := gateway.workflowOffers(ctx, controls.Target)
	controls.Work = append(controls.Work, work...)
	controls.Work = append(controls.Work, menu.work...)
	controls.AvailableActions, _ = gateway.memoryEditorActions(ctx, controls.AvailableActions)
	controls.AvailableActions = append(controls.AvailableActions, actions...)
	controls.AvailableActions = append(controls.AvailableActions, menu.actions...)
	return nil
}
