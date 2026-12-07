package gateway

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// The claiming member is part of the claim. A managed parent's task must name
// this exact input, brief, grant and corpus before its gateway may claim it.
func (g *Gateway) putAssignment(w http.ResponseWriter, r *http.Request, id string, input api.AgentLaunchRequest) {
	member, err := g.fleet.Authenticate(r)
	if err != nil {
		writeError(w, errorUnauthenticated)
		return
	}
	if !input.ValidAssignment(id) {
		writeError(w, errorInvalidRequest)
		return
	}
	receipt, found, err := g.sessions.AssignmentReplay(r.Context(), id, input, member.DeviceID)
	if !found {
		if parent := input.Assignment.Parent; parent != nil && !g.delegatedAssignment(r.Context(), member.Machine, input) {
			reviewError(w, review.ErrStale)
			return
		}
		receipt, err = g.sessions.LaunchAssignment(r.Context(), id, input, member.DeviceID)
	}
	switch {
	case errors.Is(err, sessions.ErrAgentLaunchConflict):
		writeError(w, apiError{api.Error{Code: "AgentLaunchConflict", Message: err.Error()}, http.StatusConflict})
	case err != nil:
		failure := errorInternal
		failure.Dispatch = "unknown" // the claim may already be recorded; repeat its id
		writeError(w, failure)
	default:
		writeAgentLaunch(w, receipt)
	}
}

func (g *Gateway) delegatedAssignment(ctx context.Context, caller string, in api.AgentLaunchRequest) bool {
	a := in.Assignment
	if caller != a.Parent.Session.Machine {
		return false
	}
	var task api.AgentDelegation
	if err := g.peers.Review(ctx, a.Parent.Session.Machine, http.MethodGet, api.AgentDelegationsPath+a.Parent.Task, nil, &task); err != nil {
		return false
	}
	return task.State == "starting" && task.InputAttempted && task.ID == a.Parent.Task && task.InputID == a.InputID && task.Machine == g.machine.String() && task.Parent.Session == a.Parent.Session &&
		task.Profile == in.Profile && task.ExpectedAccount == in.ExpectedAccount && task.Modes == a.Grant && task.Prompt == a.Brief && task.LaunchCWD == in.CWD && reflect.DeepEqual(task.Model, in.Model) && reflect.DeepEqual(task.Effort, in.Effort) &&
		task.Assignment != nil && task.Assignment.OwnConversationTaskControl == a.OwnConversationTaskControl && task.Assignment.Billing == a.Billing && reflect.DeepEqual(task.Assignment.Files, a.Files)
}

// Stock agy offers only a terminal interrupt with no target turn, which a
// successor turn could receive. Refuse every assignment stop before sending.
func (g *Gateway) putAssignmentStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("launchId")
	if !api.ValidUUID(id) || !api.ValidUUID(r.PathValue("stopId")) {
		writeError(w, errorInvalidRequest)
		return
	}
	if _, ok := decodeJSON[struct{}](w, r); !ok {
		return
	}
	member, err := g.fleet.Authenticate(r)
	if err != nil {
		writeError(w, errorUnauthenticated)
		return
	}
	caller, err := g.sessions.AssignmentCaller(id)
	switch {
	case errors.Is(err, os.ErrNotExist):
		writeError(w, apiError{api.Error{Code: "AgentLaunchNotFound", Message: "no assignment with that id is recorded here."}, http.StatusNotFound})
	case err != nil:
		writeError(w, errorInternal)
	case caller != member.DeviceID:
		writeError(w, apiError{api.Error{Code: "AssignmentCallerMismatch", Message: "only the member that started this assignment can stop it."}, http.StatusForbidden})
	default:
		writeError(w, apiError{api.Error{Code: "AssignmentStopUnsupported", Message: "agy has no turn-scoped interrupt. nothing was sent.", Dispatch: "not_sent"}, http.StatusConflict})
	}
}

// assignment settles a read: refused and unresolved assignments never seal.
func (g *Gateway) assignment(ctx context.Context, w http.ResponseWriter, input string) (sessions.Assignment, bool) {
	_, _, err := g.sessions.AssignmentClaim(input)
	if errors.Is(err, os.ErrNotExist) {
		reviewError(w, review.ErrMissing)
		return sessions.Assignment{}, false
	}
	if err != nil {
		reviewError(w, err)
		return sessions.Assignment{}, false
	}
	receipt, err := g.sessions.AgentLaunch(ctx, api.AssignmentLaunchID(input))
	if err != nil {
		reviewError(w, err)
		return sessions.Assignment{}, false
	}
	switch receipt.State {
	case "refused":
		writeError(w, apiError{api.Error{Code: "AssignmentRefused", Message: receipt.Reason, ActionID: input, Reason: receipt.Reason, Dispatch: "not_sent"}, http.StatusConflict})
		return sessions.Assignment{}, false
	case "unknown":
		writeError(w, apiError{api.Error{Code: "AssignmentUnresolved", Message: "launch_unconfirmed", ActionID: input, Reason: "launch_unconfirmed", Dispatch: "unknown"}, http.StatusConflict})
		return sessions.Assignment{}, false
	}
	a, err := g.sessions.ReconcileAssignment(ctx, input)
	if err != nil && (a.InputID == "" || a.Terminal == nil) {
		reviewError(w, err)
		return a, false
	}
	if a.InputStage == "refused" {
		writeError(w, apiError{api.Error{Code: "AssignmentRefused", Message: a.Unresolved, Reason: a.Unresolved, ActionID: input, Dispatch: "not_sent"}, http.StatusConflict})
		return a, false
	}
	return a, true
}

func (g *Gateway) assignmentResult(w http.ResponseWriter, r *http.Request, input string, offset int, ack api.ReviewInputResultAck) {
	if r.Method == http.MethodDelete {
		member, authErr := g.fleet.Authenticate(r)
		if authErr != nil {
			writeError(w, errorUnauthenticated)
			return
		}
		caller, err := g.sessions.AssignmentCaller(api.AssignmentLaunchID(input))
		if err != nil {
			reviewError(w, err)
			return
		}
		if caller != member.DeviceID {
			writeError(w, apiError{api.Error{Code: "AssignmentCallerMismatch", Message: "only the claiming member can retire this assignment."}, http.StatusForbidden})
			return
		}
		if err := g.sessions.AckAssignment(r.Context(), input, ack); err != nil {
			reviewError(w, review.ErrStale)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	a, ok := g.assignment(r.Context(), w, input)
	if !ok {
		return
	}
	if a.Result == nil {
		if a.Unresolved != "" {
			writeError(w, apiError{api.Error{Code: "AssignmentUnresolved", Message: a.Unresolved, ActionID: input, Reason: a.Unresolved, Dispatch: "unknown"}, http.StatusConflict})
			return
		}
		reviewError(w, review.ErrResultPending)
		return
	}
	answer, err := g.sessions.AssignmentAnswer(input, a)
	if errors.Is(err, sessions.ErrAssignmentAcknowledged) {
		err = review.ErrResultAcknowledged
	}
	if err == nil && offset > len(answer) {
		err = review.ErrInvalid
	}
	if err != nil {
		reviewError(w, err)
		return
	}
	page := answer[offset:min(len(answer), offset+api.ReviewPageSize)]
	writeJSON(w, http.StatusOK, api.ReviewAsidePage{
		Assignment: a.Binding, NoticeCount: new(len(a.Notices)), FinalItem: a.FinalOccurrence, ActionID: input, ActualRoot: a.Result.ActualRoot, State: a.Result.State, Reason: a.Result.Reason,
		Length: a.Result.Length, SHA256: a.Result.SHA256, Offset: offset, Page: base64.StdEncoding.EncodeToString(page),
	}, nil)
}

// assignmentAttention pages proven dialogs after the caller's committed cursor.
func (g *Gateway) assignmentAttention(w http.ResponseWriter, r *http.Request) {
	input := r.PathValue("input")
	text, found := strings.CutPrefix(r.URL.RawQuery, "after=")
	after, err := strconv.Atoi(text)
	if !api.ValidUUID(input) || !found || err != nil || strconv.Itoa(after) != text || after < 0 {
		reviewError(w, review.ErrInvalid)
		return
	}
	a, ok := g.assignment(r.Context(), w, input)
	if !ok {
		return
	}
	if after > len(a.Notices) {
		reviewError(w, review.ErrInvalid)
		return
	}
	progress := api.AssignmentProgress{State: "progress", Notices: []api.AssignmentNotice{}, Next: after}
	ref := fleetclient.Reference{Machine: g.machine.String(), TmuxID: a.Terminal.TmuxID, IdentityToken: a.Terminal.IdentityToken, PaneID: a.Terminal.PaneID}.Encode()
	for i := progress.Next; i < len(a.Notices) && len(progress.Notices) < api.AssignmentNoticePage; i++ {
		progress.Notices = append(progress.Notices, api.AssignmentNotice{Seq: i + 1, ID: a.Notices[i].ID, PaneRef: ref, Pending: a.Notices[i].Pending})
		progress.Next = i + 1
	}
	writeJSON(w, http.StatusOK, progress, nil)
}

// A close followed by new input turns completion into unknown, so reconcile promptly.
func (g *Gateway) runAssignments(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		inputs, _ := g.sessions.ActiveAssignments()
		for _, input := range inputs {
			attempt, cancel := context.WithTimeout(ctx, 40*time.Second)
			_, _ = g.sessions.ReconcileAssignment(attempt, input)
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
