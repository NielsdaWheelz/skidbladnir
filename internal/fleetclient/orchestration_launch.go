package fleetclient

import (
	"context"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (c *Client) requireManagedOrchestration(ctx context.Context, saved api.SavedAddress) error {
	caps, err := c.launchHostCapabilities(ctx, saved.Host)
	if err != nil {
		return err
	}
	if caps.Enrollment != saved.Enrollment {
		return Failed("machine_enrollment_changed", "not_sent").Error
	}
	if caps.ManagedOrchestration != api.ManagedOrchestrationProtocol {
		return Failed("OrchestrationProtocolMismatch", "not_sent").Error
	}
	return nil
}

// StartOrchestration preserves the creation and input dispositions as separate
// facts. Emit the scoped key before a request could possibly create its writer.
func (c *Client) StartOrchestration(ctx context.Context, request Request, notice func(string, api.OperationKey)) Result {
	host, ok := c.managedPeer(request)
	if !ok {
		return Failed("machine_unknown", "not_sent")
	}
	if !request.validLaunchParent() {
		return Failed("SessionIdentityMismatch", "not_sent")
	}
	caps, err := c.launchHostCapabilities(ctx, host.Machine)
	if err != nil {
		return reviewFailure(err)
	}
	if caps.ManagedOrchestration != api.ManagedOrchestrationProtocol {
		return Failed("OrchestrationProtocolMismatch", "not_sent")
	}
	key, valid := api.ParseOperationKey(request.ID)
	if !valid {
		if request.Observe || request.ID != "" {
			return Failed("select_original_operation", "not_sent")
		}
		key = api.OperationKey{Incarnation: caps.StoreIncarnation, ID: api.NewUUID()}
		request.ID = key.String()
	}
	if notice != nil {
		notice(host.Machine, key)
	}
	request = request.withLaunchEnrollment(caps)
	out := c.launchAt(ctx, caps.HostCapabilities, request)
	if !out.OK {
		return out
	}
	// Some providers expose a birth before they expose its bound writer. Observe
	// the existing launch until the owner can qualify (or refuse) that binding.
	// A repeated PUT can spend only the already frozen, still-reserved first input.
	if !request.Observe && request.Text != "" {
		view := out.Value.(ManagedLaunch).Lifecycle
		for view.Phase == api.LaunchReserved || view.Phase == api.LaunchDispatching {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return Failed("launch_observation_cancelled", "unknown")
			case <-timer.C:
			}
			observe := request
			observe.Observe = true
			out = c.launchAt(ctx, caps.HostCapabilities, observe)
			if !out.OK {
				return out
			}
			view = out.Value.(ManagedLaunch).Lifecycle
		}
		if view.Phase == api.LaunchOpened && view.FirstInput != nil && view.FirstInput.Admission.Kind() == "reserved" {
			out = c.launchAt(ctx, caps.HostCapabilities, request)
			if !out.OK {
				return out
			}
		}
	}
	launch := out.Value.(ManagedLaunch)
	r := launch.Lifecycle
	// Observation also serves existing native, raw and assignment launches.
	if request.Observe && r.Saved == nil && r.Effects != nil && r.Effects.Interface == api.LaunchNative {
		return out
	}
	if r.Phase == api.LaunchOpened && r.Saved == nil {
		return Failed("saved_identity_unavailable", "not_sent")
	}
	saved, first := r.Saved, r.FirstInput
	r.Saved, r.FirstInput = nil, nil
	if launch.AdmissionFailure != nil {
		r.Phase, r.Reason = api.LaunchPartial, launch.AdmissionFailure.Code
	}
	birth := api.OrchestrationBirth{Receipt: r, Saved: saved}
	if first != nil {
		if saved == nil || first.Subject != api.InputSubject(*saved, api.ManagedLaunchInputKey(key)) {
			return Failed("first_input_identity_mismatch", "unknown")
		}
		return success(api.PromptedStart(birth, *first))
	}
	return success(api.LaunchOnly(birth))
}

func (c *Client) managedDelegationLaunch(ctx context.Context, host, owner peer, subject api.OrchestrationSubject, task api.AgentDelegation, observe bool) Result {
	address, key := subject.Address(), subject.Key()
	parent := api.SessionRef{Machine: address.Host, ConversationID: address.Conversation.Thread}
	ref, _ := subject.Ref()
	for {
		if task.ID != key.ID || task.Machine != host.Machine || task.Parent.Session != parent ||
			!sameConversation(task.Parent, &address.Conversation) || task.Assignment != nil {
			dispatch := "unknown"
			if observe {
				dispatch = "not_sent"
			}
			result := Failed("DelegationMismatch", dispatch)
			result.Error.ActionID = ref
			return result
		}
		if task.TaskRef == nil || *task.TaskRef != subject {
			result := Failed("task_subject_unproved", "unknown")
			result.Error.ActionID = ref
			return result
		}
		if task.ChildLive != nil && task.FirstInput != nil && task.Admission != nil {
			saved := task.FirstInput.Address()
			target := *task.ChildLive
			binding, managed := target.Binding.(api.ManagedBinding)
			placement := task.Admission.Parent
			placed, parentManaged := placement.Binding.(api.ManagedBinding)
			input := task.Input
			parentMatches := parentManaged && placement.Valid() && placement.Address.Host == address.Host &&
				placement.Address.Enrollment == address.Enrollment && placed.Conversation == address.Conversation.Thread &&
				placed.Account.Scope() == address.Conversation.Account && task.Admission.ParentIncarnation == key.Incarnation
			childMatches := managed && target.Valid() && saved.Host == host.Machine && target.Address.Host == saved.Host &&
				target.Address.Enrollment == saved.Enrollment && task.Admission.DestinationHost == saved.Host &&
				task.Admission.DestinationEnrollment == saved.Enrollment && task.Admission.Launch.ID == key.ID &&
				binding.Account.Scope() == saved.Conversation.Account && binding.Conversation == key.ID && saved.Conversation.Thread == key.ID
			inputKey := api.OperationKey{Incarnation: task.Admission.Launch.Incarnation, ID: api.WorkflowID("delegated input", key.ID)}
			inputMatches := *task.FirstInput == api.InputSubject(saved, inputKey) && task.InputID == inputKey.ID &&
				(input == nil || input.ActionID == task.InputID && input.Target.Session.Machine == saved.Host &&
					input.Target.Session.ConversationID == saved.Conversation.Thread && sameConversation(input.Target, &saved.Conversation))
			if !parentMatches || !childMatches || !inputMatches {
				result := Failed("delegated_birth_unproved", "unknown")
				result.Error.ActionID = ref
				return result
			}
			admission := api.ReservedAdmission()
			if input != nil {
				admission = input.OrchestrationAdmission(saved)
			} else if task.InputAttempted {
				admission = api.UncertainAdmission("first_input_acceptance_unproved")
			}
			birth := api.OrchestrationBirth{Saved: &saved, Receipt: api.LifecycleLaunchReceipt{
				Operation: task.Admission.Launch, Phase: api.LaunchOpened, Target: &target,
			}}
			return success(api.DelegatedStart(birth, api.OrchestrationReceipt{Subject: *task.FirstInput, Admission: admission}, *task.TaskRef))
		}
		if observe || task.State == "failed" || task.State == "returning" || task.State == "disposed" || ctx.Err() != nil {
			result := Failed("delegated_birth_unconfirmed", "unknown")
			result.Error.ActionID = ref
			return result
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
			if err := c.reviewAt(ctx, owner, http.MethodGet, api.AgentDelegationsPath+key.ID, nil, &task); err != nil {
				result := reviewFailure(err)
				result.Error.Dispatch, result.Error.ActionID = "unknown", ref
				return result
			}
		}
	}
}
