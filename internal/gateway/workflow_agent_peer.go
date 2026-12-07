package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const workflowAgentPath = "/v1/host/workflow-agent/"

type workflowPeerInput struct {
	Source string          `json:"source"`
	Input  json.RawMessage `json:"input"`
}

func workflowEnvironment(op string, input json.RawMessage) (string, error) {
	var v struct {
		Environment string
		Turn        stepTurn
	}
	if json.Unmarshal(input, &v) != nil {
		return "", review.ErrInvalid
	}
	switch op {
	case "start", "interrupt":
		return v.Environment, nil
	case "result":
		return v.Turn.Environment, nil
	default:
		return "", review.ErrInvalid
	}
}

func (g *Gateway) linkedWorkflowAgent(ctx context.Context, environment, op string, input json.RawMessage) (any, error) {
	if _, err := machine.Parse(environment); err != nil || g.fleet == nil {
		return nil, errors.New("unknown linked workflow machine")
	}
	local, _ := g.fleet.Watch()
	member := local.Computer(environment)
	if member == "" || local.Computer(local.Machine) == "" {
		return nil, errors.New("the workflow machine is no longer linked")
	}
	body := workflowPeerInput{Source: local.Machine, Input: input}
	linked := func() (fleet.Target, bool) {
		current, _ := g.fleet.Watch()
		target := current.Target(environment)
		return target, target.Origin != "" && current.Computer(environment) == member && current.DeviceID == local.DeviceID && current.FleetID == local.FleetID
	}
	for attempt := 0; ; attempt++ {
		target, ok := linked()
		if !ok {
			return nil, errors.New("the workflow link changed")
		}
		var response json.RawMessage
		var result any
		err := fleet.Call(ctx, target, http.MethodPost, workflowAgentPath+op, body, &response)
		if err == nil {
			if target, ok = linked(); !ok {
				return nil, errors.New("the workflow link changed")
			}
			result, err = g.workflowPeerResponse(ctx, target, body, environment, op, response)
			if _, ok := linked(); !ok {
				return nil, errors.New("the workflow link changed")
			}
			if err == nil {
				return result, nil
			}
		}
		if attempt == 5 || !temporaryWorkflowPeerError(err) {
			return nil, fmt.Errorf("linked workflow %s on %s: %w", op, environment, err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second << attempt):
		}
	}
}

func temporaryWorkflowPeerError(err error) bool {
	var response *fleet.Error
	var page *fleetclient.Failure
	var network net.Error
	var host *sessions.Error
	transientStatus := func(code int) bool {
		switch code {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	switch {
	case errors.As(err, &response):
		return transientStatus(response.Status)
	case errors.As(err, &page):
		return page.Code == "unavailable" || transientStatus(page.HTTPStatus)
	case errors.As(err, &host):
		return host.Code == sessions.ErrorTerminalServiceUnavailable
	}
	return errors.Is(err, sessions.ErrConversationTransition) || errors.Is(err, review.ErrDeliveryUnknown) ||
		errors.Is(err, review.ErrResultPending) || errors.Is(err, context.Canceled) || errors.As(err, &network) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (g *Gateway) workflowPeerResponse(ctx context.Context, target fleet.Target, body workflowPeerInput, environment, op string, response json.RawMessage) (any, error) {
	input := body.Input
	switch op {
	case "start":
		var request struct{ Key, Thread string }
		var turn stepTurn
		if json.Unmarshal(input, &request) != nil || json.Unmarshal(response, &turn) != nil || turn.Environment != environment {
			return nil, review.ErrStale
		}
		key := body.Source + "\x00" + request.Key
		expected := request.Thread
		if expected == "" {
			expected = api.WorkflowID("birth", key)
		}
		if turn.Failed != "" {
			if turn.ThreadID != "" || turn.TurnID != "" {
				return nil, review.ErrStale
			}
		} else if turn.ThreadID != expected || turn.TurnID != api.WorkflowID("input", key) {
			return nil, review.ErrStale
		}
		return turn, nil
	case "interrupt":
		var ending string
		if json.Unmarshal(response, &ending) != nil || ending != "ended" && ending != "stopped" {
			return nil, review.ErrStale
		}
		return ending, nil
	default:
		var request struct{ Turn stepTurn }
		var reply workflowReply
		if json.Unmarshal(input, &request) != nil || json.Unmarshal(response, &reply) != nil ||
			reply.Reply != "" || reply.Ending != "completed" && reply.Ending != "failed" && reply.Ending != "stopped" {
			return nil, review.ErrStale
		}
		if reply.Seal == nil {
			if reply.Ending == "completed" {
				return nil, review.ErrStale
			}
			return reply, nil
		}
		// Use the paged result read for any size of answer. That route authenticates
		// every page and verifies the original input, byte count and sha256.
		result, err := g.peers.ReadManagedResult(ctx, target, request.Turn.TurnID)
		if err != nil {
			return nil, err
		}
		if result.ActualRoot != reply.Seal.ActualRoot || result.Length != reply.Seal.Length ||
			result.State != reply.Seal.State || result.SHA256 != reply.Seal.SHA256 || result.Reason != reply.Seal.Reason {
			return nil, review.ErrStale
		}
		reply.Reply, reply.Seal = result.Answer, nil
		return reply, nil
	}
}

// A peer operates only this machine. Its credential identifies the source and
// the ordinary managed delivery receipt identifies the exact input to observe or stop.
func (g *Gateway) hostWorkflowAgent(w http.ResponseWriter, r *http.Request) {
	member, err := g.fleet.Authenticate(r)
	if err != nil || member.Kind != "computer" || member.Machine == g.machine.String() {
		writeError(w, errorUnauthenticated)
		return
	}
	req, ok := decodeJSON[workflowPeerInput](w, r)
	if !ok {
		return
	}
	op := r.PathValue("operation")
	environment, err := workflowEnvironment(op, req.Input)
	if err != nil || req.Source != member.Machine || environment != g.machine.String() {
		reviewError(w, review.ErrInvalid)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	conn := g.register(member.DeviceID, "", "", cancel)
	if conn == nil {
		writeError(w, errorUnauthenticated)
		return
	}
	defer g.unregister(conn, nil)
	if op != "start" {
		var turn stepTurn
		if op == "result" {
			var input struct{ Turn stepTurn }
			if err = json.Unmarshal(req.Input, &input); err == nil {
				turn = input.Turn
			}
		} else {
			err = json.Unmarshal(req.Input, &turn)
		}
		if err != nil || !api.ValidUUID(turn.TurnID) || !api.ValidUUID(turn.ThreadID) {
			reviewError(w, review.ErrInvalid)
			return
		}
		claim, _, err := g.reviews.Input(turn.TurnID, false)
		if err != nil || claim.Receipt.Target.Thread != turn.ThreadID {
			reviewError(w, review.ErrStale)
			return
		}
		d, err := g.reviews.Delivery(claim.Receipt.Target.Session.Handle(), turn.TurnID)
		if err != nil || d.Input.Automatic != "workflow" || d.WorkflowSource.Machine != member.Machine {
			reviewError(w, review.ErrStale)
			return
		}
	}
	result, err := g.localWorkflowAgent(ctx, op, req.Input, member.Machine)
	if verified, e := g.fleet.Authenticate(r); e != nil || verified.DeviceID != member.DeviceID {
		writeError(w, errorUnauthenticated)
		return
	}
	if err != nil {
		status := http.StatusConflict
		if temporaryWorkflowPeerError(err) {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, api.Error{Code: "WorkflowAgentUnavailable", Message: err.Error()}, nil)
		return
	}
	if turn, ok := result.(stepTurn); ok {
		turn.Environment = environment
		result = turn
	}
	writeJSON(w, http.StatusOK, result, nil)
}
