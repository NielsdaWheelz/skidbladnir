package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

var errorBranchProtocolMismatch = apiError{
	api.Error{Code: "BranchProtocolMismatch", Dispatch: "not_sent", Message: "branch operations require the current skid release. upgrade the participating devices."},
	http.StatusConflict,
}

func (g *Gateway) sessionBranch(w http.ResponseWriter, r *http.Request) {
	encoded, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	// Old writers may still send fields removed from this version. Refuse their
	// version before checking the current request's exact schema.
	var envelope map[string]json.RawMessage
	var protocol int
	if strictjson.Decode(encoded, &envelope) != nil || envelope == nil ||
		envelope["protocol"] != nil && json.Unmarshal(envelope["protocol"], &protocol) != nil {
		writeError(w, errorInvalidRequest)
		return
	}
	if protocol != api.BranchProtocol {
		writeError(w, errorBranchProtocolMismatch)
		return
	}
	var req api.BranchRequest
	if strictjson.Decode(encoded, &req) != nil {
		writeError(w, errorInvalidRequest)
		return
	}
	id := r.PathValue("tmuxId")
	ref := api.SessionRef{Machine: g.machine.String(), IdentityToken: req.IdentityToken}
	if api.ValidUUID(id) {
		ref.ConversationID = id
	} else {
		ref.TmuxID = id
	}
	if !sessions.ValidSessionRef(ref) || !validBranchRequest(ref, req) {
		writeError(w, errorInvalidRequest)
		return
	}
	result, err := g.sessions.Branch(r.Context(), id, req, g.fleet.VerifyParentGrant)
	if err != nil {
		writeError(w, branchFailure(err))
		return
	}
	if result == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, result, nil)
}

func validBranchRequest(self api.SessionRef, req api.BranchRequest) bool {
	if req.ID != "" && !sessions.ValidBranchID(req.ID) || req.CloseID != "" && !sessions.ValidBranchID(req.CloseID) ||
		req.Registration != nil && !sessions.ValidBranchRegistration(*req.Registration) ||
		req.Grant != nil && !sessions.ValidParentGrant(*req.Grant) {
		return false
	}
	fields := api.BranchRequest{Protocol: api.BranchProtocol, Action: req.Action, IdentityToken: req.IdentityToken}
	switch req.Action {
	case "inspect":
	case "reserve":
		if _, err := machine.Parse(req.Machine); err != nil || req.ID == "" {
			return false
		}
		if grant := req.Grant; grant != nil &&
			(grant.Edit.ID != req.ID || *grant.Edit.Parent != self || grant.Edit.Child.Machine != req.Machine) {
			return false
		}
		fields.Machine, fields.ID, fields.Grant = req.Machine, req.ID, req.Grant
	case "complete":
		if req.ID == "" {
			return false
		}
		if req.Receipt != nil {
			if req.Registration != nil || !sessions.ValidParentEditReceipt(*req.Receipt) ||
				req.Receipt.Grant == nil || req.Receipt.Grant.Edit.ID != req.ID ||
				req.Receipt.Grant.Edit.Parent.Machine != self.Machine {
				return false
			}
		} else if req.Registration != nil {
			switch req.Registration.Revision {
			case req.ID:
			case api.BaseParentRevision:
				if req.Expected == nil || !sessions.ValidBranchRelationship(req.Expected.Relationship) {
					return false
				}
				fields.Expected = req.Expected
			default:
				return false
			}
		}
		fields.ID, fields.Receipt, fields.Registration = req.ID, req.Receipt, req.Registration
	case "prepare":
		if req.CloseID == "" || req.Mode != "interrupt" && req.Mode != "terminal" && req.Mode != "managed" || req.Expected == nil {
			return false
		}
		if self.ConversationID != "" && (req.Mode != "managed" || req.Expected.Target.ConversationID != self.ConversationID) ||
			self.ConversationID == "" && req.Mode != "terminal" && !tmux.ValidID(req.Expected.Target.PaneID, '%') {
			return false
		}
		if !sessions.ValidBranchRelationship(req.Expected.Relationship) {
			return false
		}
		fields.CloseID, fields.Mode, fields.Expected = req.CloseID, req.Mode, req.Expected
	case "release":
		if req.CloseID == "" {
			return false
		}
		fields.CloseID = req.CloseID
	case "set-parent", "abort-edit":
		if req.Edit == nil || !sessions.ValidParentEdit(*req.Edit) || req.Edit.Child.Machine != self.Machine ||
			(req.Grant == nil) != (req.Edit.Parent == nil) ||
			req.Grant != nil && !req.Grant.Edit.Equal(*req.Edit) {
			return false
		}
		fields.Edit, fields.Grant = req.Edit, req.Grant
		if req.Action == "set-parent" && req.Grant != nil {
			if req.Reservation == nil || !sessions.ValidBranchReservation(*req.Reservation) {
				return false
			}
			fields.Reservation = req.Reservation
		}
	case "edit-status":
		if req.ID == "" {
			return false
		}
		fields.ID = req.ID
	case "unlink":
		if req.Registration == nil {
			return false
		}
		fields.Registration, fields.CloseID = req.Registration, req.CloseID
	default:
		return false
	}
	return fields == req
}

func branchFailure(err error) apiError {
	if errors.Is(err, sessions.ErrBranchWriteUnknown) {
		e := errorInternal
		e.Dispatch = "unknown"
		return e
	}
	return sessionFailure(err)
}

// finishClose can outlive a disconnected HTTP request. Once tmux has replied,
// cleanup must preserve its established outcome.
func (g *Gateway) finishClose(ctx context.Context, token, closeID string, closed bool) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := g.sessions.FinishClose(cleanup, token, closeID, closed); err != nil {
		g.logger.Error("Session.CloseFenceCleanupFailed")
	}
}
