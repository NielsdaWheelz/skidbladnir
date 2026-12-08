package fleetclient

import (
	"context"
	"encoding/json"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// start owns one bounded create/readiness/input composition. It never retries a write.
func (client *Client) startTerminal(ctx context.Context, request Request) Result {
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
	finish := func() Result {
		result := success(value)
		if _, err := result.Encode("start"); err != nil {
			value.Terminal = nil
			value.Failure = Failed("output_limit", "unknown").Error
			result = success(value)
		}
		return result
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
	body, _ := json.Marshal(struct {
		Profile         string          `json:"profile,omitempty"`
		ExpectedAccount string          `json:"expectedAccount,omitempty"`
		Model           *string         `json:"model,omitempty"`
		Effort          *string         `json:"effort,omitempty"`
		Kind            LaunchKind      `json:"kind"`
		CWD             string          `json:"cwd"`
		Name            string          `json:"optionalTmuxName,omitempty"`
		Group           string          `json:"group,omitempty"`
		Parent          *api.SessionRef `json:"parent,omitempty"`
		Admission       string          `json:"admission,omitempty"`
		Protocol        int             `json:"protocol,omitempty"`
	}{request.Profile, request.ExpectedAccount, request.Model, request.Effort, LaunchTerminal, cwd, request.Name, request.Group.String(), parent, admission, protocol})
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
	return finish()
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
	request.ID = newActionID()
	value := StartResult{Label: host.Label, Machine: host.Machine, LaunchID: request.ID, Creation: "not_sent", Prompt: "not_requested"}
	if request.Text != "" {
		value.Prompt = "not_sent"
	}
	text, included, failure := client.withReplyAddress(ctx, request)
	if failure != nil {
		value.Failure = failure
		return success(value)
	}
	launch := client.managedStart(ctx, request)
	if !launch.OK {
		value.Failure = launch.Error
		if launch.Error.Dispatch == "unknown" {
			value.Creation = "unknown"
		}
		return success(value)
	}
	birth := launch.Value.(ManagedLaunch)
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
	opened, failure := client.ObserveSession(ctx, ref)
	if failure != nil {
		value.Failure = failure
		return success(value)
	}
	if opened.Session.Ref.Reference != ref {
		value.Failure = Failed("TerminalTargetChanged", "not_sent").Error
		return success(value)
	}
	value.Terminal = &opened
	if request.Text == "" {
		return success(value)
	}
	if birth.Interface == api.LaunchNative {
		// Native startup may briefly show a shell. Poll the original generation;
		// only readiness refusals may be retried. Once text might have been pasted,
		// return the terminal disposition without a second submission.
		for {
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
			opened, failure = client.ObserveSession(ctx, ref)
			if failure != nil {
				value.Failure = failure
				return success(value)
			}
		}
	}
	value.InputID = newActionID()
	value.ReplyAddressIncluded = &included
	// Readiness may lag birth. Only a live matching view authorizes the one submission.
	for {
		view, err := client.managedView(ctx, ref, request.Conversation, "")
		if err == nil {
			input := client.managedWrite(ctx, Request{
				Operation: "send", ID: value.InputID, Mode: "direct", Epoch: view.Epoch, Text: text, Conversation: request.Conversation, Interactive: request.Interactive,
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
