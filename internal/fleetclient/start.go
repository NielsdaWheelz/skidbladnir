package fleetclient

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// start owns one bounded create/readiness/input composition. It never retries a write.
func (client *Client) start(ctx context.Context, request Request) Result {
	var selected peer
	var found bool
	if id := request.MachineID.String(); id != "" {
		selected, found = client.peerByMachine(id)
	} else {
		selected, found = client.peerByLabel(request.Machine)
	}
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	value := StartResult{Label: selected.Label, Machine: selected.Machine, Creation: "not_sent", Prompt: "not_requested"}
	if request.Text != "" {
		value.Prompt = "not_sent"
	}
	finish := func() Result {
		result := success(value)
		if _, err := result.Encode("start"); err != nil {
			// A bounded receipt must retain the captured identity even if the
			// optional full observation cannot fit its transport envelope.
			value.Terminal = nil
			value.Failure = &Failure{Code: "output_limit", Dispatch: "unknown"}
			result = success(value)
		}
		return result
	}
	text, included, failure := client.withReplyAddress(ctx, request)
	if failure != nil {
		value.Failure = failure
		return finish()
	}
	inputTarget := struct {
		IdentityToken  string `json:"identityToken"`
		PaneID         string `json:"paneId"`
		Text           string `json:"text"`
		InitialProfile string `json:"initialProfile"`
	}{
		// Reserve the widest tmux id, pid and start time before creation.
		IdentityToken:  "v1-00000000000000000000000000000000.2147483647.9223372036854775807.4294967295",
		PaneID:         "%4294967295",
		Text:           text,
		InitialProfile: request.Profile,
	}
	if request.Text != "" {
		maximumInput, _ := json.Marshal(inputTarget)
		if len(maximumInput) > MaximumInputBytes {
			value.Failure = &Failure{Code: "input_limit", Dispatch: "not_sent"}
			return finish()
		}
	}
	cwd := request.CWD
	if cwd == "" {
		cwd = "~"
	}
	parent := request.Parent
	if request.ParentHandle != "" {
		resolved, failure := client.resolve(ctx, Request{Operation: "parent", Handle: request.ParentHandle})
		if failure != nil {
			value.Failure = failure
			return finish()
		}
		exact := resolved.ref.SessionRef()
		parent = &exact
	}
	admission := ""
	protocol := 0
	if request.Kind == LaunchAgent {
		if err := client.CheckPassageProtocol(ctx, selected.Machine); err != nil {
			var failure *Failure
			if errors.As(err, &failure) {
				value.Failure = failure
			} else {
				value.Failure = Failed("unavailable", "not_sent").Error
			}
			return finish()
		}
	}
	if parent != nil {
		value.Failure = client.checkBranchWriter(ctx, parent.Machine)
		if value.Failure == nil && parent.Machine != selected.Machine {
			value.Failure = client.checkBranchWriter(ctx, selected.Machine)
		}
		if value.Failure != nil {
			return finish()
		}
		protocol = api.BranchProtocol
		admission = NewBranchID()
	}
	if request.Kind == LaunchAgent && request.Interface == "" {
		request.Interface = api.InterfaceAuto
	}
	body, _ := json.Marshal(struct {
		Kind      LaunchKind         `json:"kind"`
		CWD       string             `json:"cwd"`
		Profile   string             `json:"profile,omitempty"`
		Interface api.AgentInterface `json:"interface,omitempty"`
		Name      string             `json:"optionalTmuxName,omitempty"`
		Group     string             `json:"group,omitempty"`
		Model     *string            `json:"model,omitempty"`
		Effort    *string            `json:"effort,omitempty"`
		Parent    *api.SessionRef    `json:"parent,omitempty"`
		Admission string             `json:"admission,omitempty"`
		Protocol  int                `json:"protocol,omitempty"`
	}{request.Kind, cwd, request.Profile, request.Interface, request.Name, request.Group.String(), request.Model, request.Effort, parent, admission, protocol})
	if len(body) > MaximumInputBytes {
		value.Failure = &Failure{Code: "input_limit", Dispatch: "not_sent"}
		return finish()
	}
	if parent != nil {
		reservation := client.branch(ctx, *parent, api.BranchRequest{Action: "reserve", ID: admission, Machine: selected.Machine})
		if !reservation.OK {
			value.Failure = reservation.Error
			if reservation.Error.Dispatch == "unknown" {
				value.AdmissionFailure = client.completeAdmission(ctx, *parent, admission, nil)
			}
			return finish()
		}
	}
	created := client.callMachine(ctx, value.Machine, "start", "", body)
	if !created.OK {
		failure := *created.Error
		value.Target, failure.Target = failure.Target, Ref{}
		value.Failure = &failure
		if !value.Target.IsZero() {
			value.Creation = "created"
			value.Handle = value.Target.Handle()
		} else if failure.Dispatch == "unknown" {
			value.Creation = "unknown"
		}
		if parent != nil && value.Creation != "unknown" {
			var child *api.SessionRef
			if value.Creation == "created" {
				exact := value.Target.SessionRef()
				child = &exact
			}
			value.AdmissionFailure = client.completeAdmission(ctx, *parent, admission, child)
		}
		return finish()
	}
	observed := created.Value.(ObservedSession)
	value.Creation, value.Target, value.Handle, value.Terminal = "created", observed.Session.Ref, observed.Session.TerminalHandle, &observed
	if parent != nil {
		child := value.Target.SessionRef()
		value.AdmissionFailure = client.completeAdmission(ctx, *parent, admission, &child)
	}
	if request.Text == "" || value.AdmissionFailure != nil {
		return finish()
	}
	ref := value.Target.Reference
	inputTarget.IdentityToken, inputTarget.PaneID = ref.IdentityToken, ref.PaneID
	input, _ := json.Marshal(inputTarget)
	if len(input) > MaximumInputBytes {
		value.Failure = &Failure{Code: "input_limit", Dispatch: "not_sent"}
		return finish()
	}
	target := map[string]any{"identityToken": ref.IdentityToken, "paneId": ref.PaneID}
	inspectBody, _ := json.Marshal(target)
	// justify-polling: one start observes only its captured terminal, every
	// 500 ms after the previous request, until the original 15-second deadline.
	for {
		if ctx.Err() != nil {
			value.Failure = &Failure{Code: "readiness_timeout", Dispatch: "not_sent"}
			return finish()
		}
		inspected := client.callMachine(ctx, ref.Machine, "terminal_inspect", ref.TmuxID, inspectBody)
		if !inspected.OK && ctx.Err() != nil {
			value.Failure = &Failure{Code: "readiness_timeout", Dispatch: "not_sent"}
			return finish()
		}
		if !inspected.OK {
			value.Failure = inspected.Error
			return finish()
		}
		status := inspected.Value.(api.Inspect).TerminalStatus
		if status.Source == api.SourceUnavailable {
			value.Failure = &Failure{Code: "TerminalUnavailable", Dispatch: "not_sent"}
			return finish()
		}
		if status.Notice != api.NoticeNone || status.Interaction != api.InteractionNone && status.Interaction != api.InteractionUnknown {
			value.Failure = &Failure{Code: "TerminalInputBlocked", Dispatch: "not_sent", TerminalInputMessage: api.InputBlockedNotReady}
			if status.Interaction.Request() {
				value.Failure.TerminalInputMessage = api.InputBlockedDialog
			}
			return finish()
		}
		if status.Activity == api.ActivityIdle && status.Interaction == api.InteractionNone {
			sent := client.callMachine(ctx, ref.Machine, "terminal_send", ref.TmuxID, input)
			value.ReplyAddressIncluded = &included
			if !sent.OK {
				value.Failure = sent.Error
				if sent.Error.Dispatch == "unknown" {
					value.Prompt = "unknown"
				}
			} else {
				value.Prompt = sent.Value.(api.WriteResult).Outcome
			}
			return finish()
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

// Completion is a distinct mutation from creation and runs once even if the
// creation deadline elapsed. An uncertain creation keeps the admission pending.
func (client *Client) completeAdmission(ctx context.Context, parent api.SessionRef, id string, child *api.SessionRef) *Failure {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	input := api.BranchRequest{Action: "complete", ID: id}
	if child != nil {
		input.Registration = &api.BranchRegistration{Child: *child, Revision: id}
	}
	return client.settleBranch(ctx, parent, input).Error
}
