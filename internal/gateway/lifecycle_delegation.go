package gateway

import (
	"context"
	"errors"
	"fmt"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func lifecycleSessionRef(target api.LiveTarget) api.SessionRef {
	if binding, ok := target.Binding.(api.ManagedBinding); ok {
		return api.SessionRef{Machine: target.Address.Host, ConversationID: binding.Conversation}
	}
	native, _ := target.BindingTarget()
	return native.SessionRef(target.Address.Host)
}

func (g *Gateway) startLifecycleDelegation(ctx context.Context, task *api.AgentDelegation) error {
	if task.Admission == nil {
		parent, err := g.lifecycle.ManageTarget(ctx, task.Parent.Session.ConversationID)
		if err != nil {
			return err
		}
		caps, err := g.peers.LifecycleCapabilities(ctx, task.Machine)
		if err != nil {
			return err
		}
		id := task.ID
		if task.Assignment != nil {
			id = api.AssignmentLaunchID(task.InputID)
		}
		admission := api.ChildAdmission{
			ID: api.NewUUID(), Parent: parent, ParentIncarnation: g.lifecycle.Incarnation(),
			DestinationHost: caps.Host, DestinationEnrollment: caps.Enrollment,
			Launch: api.OperationKey{Incarnation: caps.StoreIncarnation, ID: id},
		}
		task.Admission = &admission
		if err := g.saveDelegation(*task); err != nil {
			return err
		}
	}
	a := *task.Admission
	if _, err := g.closes.ReserveChild(ctx, a); err != nil {
		return err
	}
	in := api.AgentLaunchRequest{
		LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: api.ManagedSessionProtocol,
		Profile: task.Profile, CWD: task.LaunchCWD, Model: task.Model, Effort: task.Effort,
		ExpectedAccount: task.ExpectedAccount, EnrollmentScope: task.EnrollmentScope, Scratch: task.Scratch, NewWorktree: task.NewWorktree,
		DelegatedWorktree: task.Worktree, DelegationModes: &task.Modes,
		AdditionalDirectories: task.AdditionalDirectories, TrustAdditionalDirs: task.TrustAdditionalDirs,
	}
	if task.Name != "" {
		in.OptionalTmuxName = &task.Name
	}
	if task.Group != "" {
		in.Group = &task.Group
	}
	if a := task.Assignment; a != nil {
		in = api.AgentLaunchRequest{
			LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchNative, Profile: task.Profile, CWD: task.LaunchCWD,
			Model: task.Model, Effort: task.Effort, ExpectedAccount: task.ExpectedAccount, EnrollmentScope: task.EnrollmentScope,
			Assignment: &api.NativeAssignment{InputID: task.InputID, Brief: task.Prompt, Grant: task.Modes,
				OwnConversationTaskControl: a.OwnConversationTaskControl, Billing: a.Billing, Files: a.Files,
				Parent: &api.AssignmentTask{Session: task.Parent.Session, Task: task.ID}},
		}
		if !task.InputAttempted {
			task.InputAttempted = true
			if err := g.saveDelegation(*task); err != nil {
				return err
			}
		}
	}
	destination := api.HostCapabilities{Host: a.DestinationHost, Enrollment: a.DestinationEnrollment, StoreIncarnation: a.Launch.Incarnation}
	launch, err := g.peers.PutLifecycleLaunch(ctx, destination, a.Launch, api.AgentCreate{Options: in, Placement: &a})
	if err != nil {
		var failure *fleetclient.Failure
		if !errors.As(err, &failure) || failure.Dispatch != "unknown" {
			return err
		}
		launch, err = g.peers.GetLifecycleLaunch(ctx, destination, a.Launch)
		if err != nil {
			return err
		}
	}
	switch launch.Phase {
	case api.LaunchRefused, api.LaunchCanceled:
		if _, err := g.closes.FinishChild(ctx, a); err != nil {
			return err
		}
		task.State, task.Reason = "returning", launch.Reason
		task.Notice = fmt.Sprintf("delegated task %s failed to start: %s", task.ID, launch.Reason)
	case api.LaunchOpened:
		if launch.Effects == nil || launch.Effects.Target == nil {
			return errors.New("child launch returned no exact execution binding")
		}
		if _, err := g.closes.FinishChild(ctx, a); err != nil {
			return err
		}
		task.Child, task.State, task.Reason = launch.Effects.Target, "sending", ""
		if task.Assignment != nil {
			task.State = "running"
		}
	default:
		return errors.New("child launch unconfirmed")
	}
	return g.saveDelegation(*task)
}
