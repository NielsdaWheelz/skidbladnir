package fleetclient

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// start owns one bounded create/readiness/input composition. It never retries a write.
func (client *Client) startTerminal(ctx context.Context, request Request) Result {
	host, found := client.LifecycleHost(request.Machine, request.MachineID.String())
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	if request.LiveParent == nil && (request.Parent != nil || request.ParentHandle != "") {
		return Failed("SessionIdentityMismatch", "not_sent")
	}
	caps, err := client.LifecycleCapabilities(ctx, host)
	if err != nil {
		return reviewFailure(err)
	}
	request.ID = (api.OperationKey{Incarnation: caps.StoreIncarnation, ID: api.NewUUID()}).String()
	return client.StartPreparedTerminal(ctx, caps, request)
}

// StartPreparedTerminal sends the scoped operation prepared by its caller.
// Observe recovery through GetLifecycleLaunch, never through this sender.
func (client *Client) StartPreparedTerminal(ctx context.Context, caps api.HostCapabilities, request Request) Result {
	key, scoped := api.ParseOperationKey(request.ID)
	host, found := client.LifecycleHost(request.Machine, request.MachineID.String())
	if !scoped || !found || caps.Host != host || key.Incarnation != caps.StoreIncarnation ||
		caps.Protocol != api.LifecycleProtocol || !api.ValidEnrollment(caps.Enrollment) ||
		request.Kind != LaunchTerminal || request.Observe || request.LiveParent == nil && (request.Parent != nil || request.ParentHandle != "") {
		return Failed("SessionIdentityMismatch", "not_sent")
	}
	command := api.ShellCreate{CWD: request.CWD, Name: request.Name, Group: request.Group.String()}
	if command.CWD == "" {
		command.CWD = "~"
	}
	if request.LiveParent != nil {
		a, err := client.lifecycleReserveChild(ctx, *request.LiveParent, caps, key)
		if err != nil {
			return reviewFailure(err)
		}
		command.Placement = &a
	}
	receipt, err := client.PutLifecycleLaunch(ctx, caps, key, command)
	selected, _ := client.peerByMachine(host)
	result := StartResult{Machine: host, Label: selected.Label, LaunchID: key.String(), Creation: "unknown", Prompt: "not_requested"}
	if err != nil {
		result.Failure = reviewFailure(err).Error
		return success(result)
	}
	if receipt.Phase == api.LaunchRefused || receipt.Phase == api.LaunchCanceled {
		result.Creation, result.LaunchReason = "refused", receipt.Reason
		result.Failure = Failed("launch_refused", "not_sent").Error
	} else if receipt.Phase == api.LaunchOpened {
		if _, native := receipt.Target.BindingTarget(); !native {
			result.Failure = Failed("protocol_error", "unknown").Error
			return success(result)
		}
		observed := ObservedLifecycleLaunch(*receipt.Target, request.Name, request.CWD, request.Group.String())
		result.Creation, result.Target, result.Terminal = "created", observed.Session.Ref, &observed
		result.Handle, _ = api.EncodeLifecycleReference(*receipt.Target)
	}
	if command.Placement != nil {
		if _, err := client.FinishChild(ctx, *command.Placement); err != nil {
			result.AdmissionFailure = reviewFailure(err).Error
		}
	}
	return success(result)
}

func ObservedLifecycleLaunch(target api.LiveTarget, name, workspace, group string) ObservedSession {
	if name == "" {
		name = "terminal"
		if _, managed := target.Binding.(api.ManagedBinding); managed {
			name = "conversation"
		}
	}
	now := time.Now()
	row, _ := currentSession(api.CurrentRow{Target: target, Name: name, Workspace: workspace, Group: group, ObservedAt: now})
	row.LiveTargets = []api.LiveTarget{target}
	return ObservedSession{Machine: target.Address.Host, ObservedAt: now.UTC().Format(time.RFC3339Nano), Session: row}
}

func (client *Client) startManaged(ctx context.Context, request Request) Result {
	host, found := client.managedPeer(request)
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	if request.Delegate {
		// The caller may name the task so it can observe it after a lost answer.
		if request.ID == "" {
			request.ID = newActionID()
		}
		return client.startDelegation(ctx, request, host)
	}
	if !request.validLaunchParent() {
		return Failed("SessionIdentityMismatch", "not_sent")
	}
	authority, err := client.launchHostCapabilities(ctx, host.Machine)
	if err != nil {
		return reviewFailure(err)
	}
	caps := authority.HostCapabilities
	request = request.withLaunchEnrollment(authority)
	request.ID = (api.OperationKey{Incarnation: caps.StoreIncarnation, ID: newActionID()}).String()
	if request.Interface == api.LaunchNative && request.Interactive {
		request.FirstInputID = api.WorkflowID("native first input", request.ID)
	}
	value := StartResult{Label: host.Label, Machine: host.Machine, LaunchID: request.ID, Creation: "not_sent", Prompt: "not_requested"}
	if request.Text != "" || request.FirstInputID != "" {
		value.Prompt, value.InputID = "not_sent", request.FirstInputID
	}
	text, included, failure := client.withReplyAddress(ctx, request)
	if failure != nil {
		value.Failure = failure
		return success(value)
	}
	var firstBody []byte
	var firstDigest string
	if request.FirstInputID != "" {
		if !api.ValidNativeFirstInputText(request.Text) || included && !api.ValidNativeFirstInputText(text) {
			value.Failure = Failed("native_first_input_refused", "not_sent").Error
			value.Failure.Message = "use a native prompt without commands, surrounding whitespace or control characters"
			return success(value)
		}
		firstBody, err = api.EncodeJSON(struct {
			Text string `json:"text"`
		}{text})
		if err != nil || len(firstBody) > api.PromptWireLimit {
			value.Failure = Failed("input_limit", "not_sent").Error
			return success(value)
		}
		firstDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	}
	launch := client.launchAt(ctx, caps, request)
	if !launch.OK {
		value.Failure = launch.Error
		if launch.Error.ActionID != "" {
			value.LaunchID = launch.Error.ActionID
		}
		if launch.Error.Dispatch == "unknown" {
			value.Creation = "unknown"
		}
		return success(value)
	}
	birth := launch.Value.(ManagedLaunch)
	for request.Text != "" && birth.State == "unknown" && birth.Operation.Valid() && ctx.Err() == nil {
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		observe := request
		observe.ID, observe.Observe = birth.Operation.String(), true
		if result := client.launchAt(ctx, caps, observe); result.OK {
			birth = result.Value.(ManagedLaunch)
		}
	}
	if birth.Operation.Valid() {
		value.LaunchID = birth.Operation.String()
	}
	value.Target, value.Handle, value.AdmissionFailure = birth.Ref, birth.Handle, birth.AdmissionFailure
	value.InspectionRef, value.LaunchReason, value.NativeArchiveRestored = birth.InspectionRef, birth.Reason, birth.NativeArchiveRestored
	switch birth.State {
	case "created", "reattached":
		value.Creation = "created"
	case "refused":
		value.Failure = birth.Refusal()
		return success(value)
	default:
		value.Creation = "unknown"
		value.Failure = Failed("launch_unresolved", "unknown").Error
		value.Failure.Message = birth.Message
		return success(value)
	}
	if value.AdmissionFailure != nil {
		value.Failure = value.AdmissionFailure
		return success(value)
	}
	if birth.Ref.IsZero() {
		if request.Text != "" {
			value.Failure = Failed("native_target_unverified", "not_sent").Error
		}
		return success(value)
	}
	ref := birth.Ref.Reference
	if birth.Live != nil {
		opened := ObservedLifecycleLaunch(*birth.Live, request.Name, request.CWD, request.Group.String())
		opened.Label = host.Label
		value.Terminal = &opened
	}
	if request.FirstInputID != "" {
		return client.sendNativeFirstInput(ctx, birth, value, firstBody, firstDigest, included)
	}
	if request.Text == "" && value.Terminal != nil {
		return success(value)
	}
	if birth.Interface == api.LaunchNative || value.Terminal == nil {
		selected, failure := client.resolve(ctx, Request{Operation: "info", Ref: ref})
		if failure != nil {
			value.Failure = failure
			return success(value)
		}
		value.Terminal = &selected.observed
		if request.Text == "" {
			return success(value)
		}
		if birth.Interface != api.LaunchNative {
			return client.sendManagedFirstInput(ctx, request, birth, value, text, included)
		}
		// Native startup may briefly show a shell. Poll the original generation;
		// only readiness refusals may be retried. Once text might have been pasted,
		// return the terminal disposition without a second submission.
		for {
			opened := selected.observed
			if opened.Session.Ref.Reference != ref || opened.Session.Open.Kind != "terminal" {
				value.Failure = Failed("TerminalTargetChanged", "not_sent").Error
				return success(value)
			}
			if opened.Session.Agent != nil {
				receipt := client.nativeSend(ctx, opened, text, request.Profile)
				if receipt.OK {
					value.Prompt = receipt.Value.(api.WriteResult).Outcome
					value.ReplyAddressIncluded = &included
					return success(value)
				}
				if receipt.Error.Dispatch != "not_sent" || receipt.Error.Code != "TerminalInputBlocked" || receipt.Error.Message != "terminal input blocked: initial_not_ready" && receipt.Error.Message != "terminal input blocked: unknown" {
					value.Failure = receipt.Error
					if receipt.Error.Dispatch == "unknown" {
						value.Prompt = "unknown"
					}
					return success(value)
				}
			}
			timer := time.NewTimer(300 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				value.Failure = Failed("readiness_timeout", "not_sent").Error
				return success(value)
			case <-timer.C:
			}
			selected, failure = client.resolve(ctx, Request{Operation: "info", Ref: ref})
			if failure != nil {
				value.Failure = failure
				return success(value)
			}
		}
	}
	return client.sendManagedFirstInput(ctx, request, birth, value, text, included)
}

func (client *Client) sendManagedFirstInput(ctx context.Context, request Request, birth ManagedLaunch, value StartResult, text string, included bool) Result {
	ref := birth.Ref.Reference
	value.InputID = newActionID()
	value.ReplyAddressIncluded = &included
	if birth.Live == nil {
		value.Failure = Failed("SessionIdentityMismatch", "not_sent").Error
		return success(value)
	}
	choice := request.AgentLaunch()
	for {
		target, epoch, err := client.DraftInputTarget(ctx, ref, choice, *birth.Live)
		if err == nil {
			input := client.managedWrite(ctx, Request{
				Operation: "send", ID: value.InputID, Mode: "direct", Epoch: epoch, Text: text, ReviewTarget: &target,
				Interactive: request.Interactive,
			}, ref)
			if input.OK {
				receipt := input.Value.(api.ReviewReceipt)
				value.Input, value.Prompt = &receipt, receipt.State
			} else {
				value.Failure = input.Error
				if input.Error.Dispatch == "unknown" {
					value.Prompt = "unknown"
				}
			}
			return success(value)
		}
		var failure *Failure
		if errors.As(err, &failure) && (failure.Code == "SessionIdentityMismatch" || failure.Code == "ReviewStale") {
			value.Failure = failure
			return success(value)
		}
		timer := time.NewTimer(300 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			value.Failure = Failed("readiness_timeout", "not_sent").Error
			return success(value)
		case <-timer.C:
		}
	}
}

// The parent gateway owns the task, including its result and exactly one return input.
func (client *Client) startDelegation(ctx context.Context, req Request, host peer) Result {
	if req.Parent == nil {
		return Failed("ParentUnavailable", "not_sent")
	}
	var task api.AgentDelegation
	if req.Observe {
		// The parent's own gateway owns the task record. Reading it starts nothing.
		if err := client.Review(ctx, req.Parent.Machine, "GET", api.AgentDelegationsPath+req.ID, nil, &task); err != nil {
			return reviewFailure(err)
		}
		return delegationResult(req, host, task)
	}
	mode := api.LaunchManaged
	if req.DelegatedAssignment != nil {
		mode = api.LaunchNative
	}
	profile, failure := client.CheckAgentLaunch(ctx, host.Machine, req.Profile, mode)
	if failure != nil {
		return Result{Error: failure}
	}
	// Normalize before transport: JSON quoting can exceed the actual turn size.
	if req.DelegatedAssignment == nil {
		req.Text = api.TrimPromptText(req.Text)
	} else {
		if profile.Provider != "Antigravity" || !profile.NativeAssignment {
			return Failed("native_profile_unavailable", "not_sent")
		}
		scope := profile.AccountScope
		if !api.ValidSHA256(scope) {
			return Failed("native_profile_unavailable", "not_sent")
		}
		if req.ExpectedAccount != "" && req.ExpectedAccount != scope {
			return Failed("account_changed", "not_sent")
		}
		req.ExpectedAccount = scope
	}
	selected, failure := client.resolve(ctx, Request{Operation: "info", Handle: req.Parent.Handle()})
	if failure != nil {
		return Result{Error: failure}
	}
	if selected.ref.SessionRef() != *req.Parent {
		return Failed("ParentUnavailable", "not_sent")
	}
	parent, err := client.managedView(ctx, selected.ref, nil, "")
	if err != nil {
		return reviewFailure(err)
	}
	if source := req.PeerSource; source.Foreground != nil &&
		(source.SessionRef() != parent.Target.Session || *source.Foreground != parent.Target.Foreground) {
		return Failed("ParentUnavailable", "not_sent")
	}
	if parent.CurrentRoot == "" {
		return Failed("ParentNotActive", "not_sent")
	}
	in := api.AgentDelegationRequest{SessionProtocol: api.ManagedSessionProtocol, Parent: *parent.Target, Epoch: parent.Epoch, Run: parent.CurrentRoot, Machine: host.Machine, CWD: req.CWD, Profile: req.Profile, Prompt: req.Text, Name: req.Name, Model: req.Model, Effort: req.Effort, NewWorktree: req.NewWorktree, Group: req.Group.String(), Scratch: req.Scratch, ExpectedAccount: req.ExpectedAccount, AdditionalDirectories: req.AdditionalDirectories, TrustAdditionalDirs: req.TrustAdditionalDirs, Assignment: req.DelegatedAssignment}
	err = client.Review(ctx, req.Parent.Machine, "PUT", api.AgentDelegationsPath+req.ID, in, &task)
	if err != nil {
		return reviewFailure(err)
	}
	return delegationResult(req, host, task)
}

func delegationResult(req Request, host peer, task api.AgentDelegation) Result {
	if task.ID != req.ID || task.Machine != host.Machine || task.Parent.Session != *req.Parent ||
		!req.Observe && (req.DelegatedAssignment != nil) != (task.Assignment != nil) ||
		task.Assignment != nil && task.InputID != api.WorkflowID("delegated input", req.ID) {
		if req.Observe {
			return Failed("DelegationMismatch", "not_sent")
		}
		return Failed("DelegationMismatch", "unknown")
	}
	value := StartResult{Label: host.Label, Machine: host.Machine, LaunchID: task.ID, InputID: task.InputID, Creation: "unknown", Prompt: "unknown", Input: task.Input, Task: task.State}
	if task.Child != nil {
		value.Target = Ref{Reference{Machine: host.Machine, ConversationID: task.Child.ConversationID, TmuxID: task.Child.TmuxID, IdentityToken: task.Child.IdentityToken, PaneID: task.Child.PaneID}}
		value.Handle, value.Creation = value.Target.Handle(), "created"
		// A native birth has no managed prompt receipt. The parent does record
		// the task and exact child before it advances to running.
		switch task.State {
		case "running", "returning", "waking", "delivered":
			value.NativeTaskAdmitted = task.Assignment != nil && task.InputAttempted && value.Target.valid()
		}
	}
	if task.Input != nil {
		value.Prompt = task.Input.State
	}
	if task.State == "failed" || task.State == "stopped" {
		value.Failure = &Failure{Code: "DelegationFailed", Dispatch: "unknown", Message: task.Reason}
	}
	return success(value)
}
