package fleetclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (c *Client) lifecyclePeer(host, enrollment string) (peer, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	i, ok := c.firstByMachine[host]
	if !ok || enrollment != "" && enrollment != c.quotaLocal.Computer(host) {
		return peer{}, false
	}
	return c.peers[i], true
}

func lifecycleCall[T any](ctx context.Context, c *Client, host, enrollment, method, path string, body []byte) (T, error) {
	var result T
	p, ok := c.lifecyclePeer(host, enrollment)
	if !ok {
		return result, Failed("machine_enrollment_changed", "not_sent").Error
	}
	mutation := method == http.MethodPut
	b, failure := c.exchange(ctx, p, "lifecycle", wireRoute{method: method, path: path, write: mutation, status: http.StatusOK}, body, MaximumInventoryBytes)
	if failure != nil {
		return result, failure
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return result, Failed("protocol_error", wireRoute{write: mutation}.dispatch()).Error
	}
	return result, nil
}

func lifecycleJSON[T any](ctx context.Context, c *Client, host, enrollment, method, path string, value any) (T, error) {
	var output T
	body, err := api.EncodeJSON(value)
	if err != nil {
		return output, err
	}
	if method == http.MethodGet {
		path += "?query=" + base64.RawURLEncoding.EncodeToString(body)
		body = nil
	}
	return lifecycleCall[T](ctx, c, host, enrollment, method, path, body)
}

func (c *Client) LifecycleCapabilities(ctx context.Context, host string) (api.HostCapabilities, error) {
	caps, err := c.launchHostCapabilities(ctx, host)
	return caps.HostCapabilities, err
}

func (c *Client) launchHostCapabilities(ctx context.Context, host string) (api.LaunchHostCapabilities, error) {
	caps, err := lifecycleCall[api.LaunchHostCapabilities](ctx, c, host, "", http.MethodGet, "/v2/capabilities", nil)
	if err != nil {
		return caps, err
	}
	_, exact := c.lifecyclePeer(host, caps.Enrollment)
	if caps.Host != host || caps.Protocol != api.LifecycleProtocol || !api.ValidEnrollment(caps.Enrollment) || !exact || !api.ValidUUID(string(caps.StoreIncarnation)) {
		return caps, errors.New("host capabilities changed · select the machine again")
	}
	return caps, nil
}

func (c *Client) RequireLiveTarget(ctx context.Context, target api.LiveTarget) error {
	if !target.Valid() {
		return Failed("SessionIdentityMismatch", "not_sent").Error
	}
	a := target.Address
	observed, err := lifecycleCall[api.LiveTarget](ctx, c, a.Host, a.Enrollment, http.MethodGet, "/v2/instances/"+string(a.Instance), nil)
	if err == nil && observed != target {
		err = Failed("SessionIdentityMismatch", "not_sent").Error
	}
	return err
}

func (c *Client) PutLifecycleLaunch(ctx context.Context, caps api.HostCapabilities, key api.OperationKey, cmd api.CreateCommand) (api.LifecycleLaunchReceipt, error) {
	body, err := api.EncodeCreateCommand(cmd)
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	reply, err := lifecycleCall[api.LifecycleLaunchReceipt](ctx, c, caps.Host, caps.Enrollment, http.MethodPut, "/v2/launches/"+key.String(), body)
	if err == nil && !matchingLifecycleLaunch(reply, caps, key) {
		err = Failed("protocol_error", "unknown").Error
	}
	return reply, err
}

func (c *Client) GetLifecycleLaunch(ctx context.Context, caps api.HostCapabilities, key api.OperationKey) (api.LifecycleLaunchReceipt, error) {
	reply, err := lifecycleCall[api.LifecycleLaunchReceipt](ctx, c, caps.Host, caps.Enrollment, http.MethodGet, "/v2/launches/"+key.String(), nil)
	if err == nil && !matchingLifecycleLaunch(reply, caps, key) {
		err = Failed("protocol_error", "not_sent").Error
	}
	return reply, err
}

// ShellFrom issues one launch or reads the original launch when given its key.
func (c *Client) ShellFrom(ctx context.Context, source api.LiveTarget, key api.OperationKey) (api.OperationKey, api.LifecycleLaunchReceipt, error) {
	if key.Valid() {
		caps := api.HostCapabilities{Host: source.Address.Host, Enrollment: source.Address.Enrollment}
		receipt, err := c.GetLifecycleLaunch(ctx, caps, key)
		return key, receipt, err
	}
	caps, err := c.LifecycleCapabilities(ctx, source.Address.Host)
	if err != nil {
		return key, api.LifecycleLaunchReceipt{}, err
	}
	if caps.Enrollment != source.Address.Enrollment {
		return key, api.LifecycleLaunchReceipt{}, Failed("machine_enrollment_changed", "not_sent").Error
	}
	key = api.OperationKey{Incarnation: caps.StoreIncarnation, ID: api.NewUUID()}
	receipt, err := c.PutLifecycleLaunch(ctx, caps, key, api.ShellFromCreate{Source: source})
	return key, receipt, err
}

func matchingLifecycleLaunch(reply api.LifecycleLaunchReceipt, caps api.HostCapabilities, key api.OperationKey) bool {
	if reply.Operation != key {
		return false
	}
	if reply.Target == nil {
		return reply.Phase != api.LaunchOpened
	}
	return reply.Target.Address.Host == caps.Host && reply.Target.Address.Enrollment == caps.Enrollment
}

func (c *Client) Family(ctx context.Context, target api.LiveTarget) (api.CloseMember, error) {
	ref, err := api.EncodeLifecycleReference(target)
	if err != nil {
		return api.CloseMember{}, err
	}
	dest := target.Address
	return lifecycleCall[api.CloseMember](ctx, c, dest.Host, dest.Enrollment, http.MethodGet,
		"/v2/instances/"+string(dest.Instance)+"/family?target="+url.QueryEscape(ref), nil)
}

func (c *Client) Decision(ctx context.Context, attempt api.CloseAttempt) (api.CloseDecision, error) {
	return lifecycleJSON[api.CloseDecision](ctx, c, attempt.Root.Host, attempt.Root.Enrollment, http.MethodGet,
		"/v2/plans/"+attempt.Plan.String(), attempt)
}

func (c *Client) ParticipantStatus(ctx context.Context, dest api.LiveAddress, member api.CloseParticipant) (api.MemberReceipt, error) {
	return lifecycleJSON[api.MemberReceipt](ctx, c, dest.Host, dest.Enrollment, http.MethodGet, participantPath(member), member)
}

func participantPath(m api.CloseParticipant) string {
	return "/v2/plans/" + m.Attempt.Plan.String() + "/participants/" + string(m.Instance)
}

func (c *Client) BirthStatus(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	return lifecycleJSON[api.ChildDisposition](ctx, c, a.DestinationHost, a.DestinationEnrollment, http.MethodGet,
		"/v2/admissions/"+a.ID, a)
}

func (c *Client) LifecycleParentStatus(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	return lifecycleJSON[api.ChildDisposition](ctx, c, a.Parent.Address.Host, a.Parent.Address.Enrollment, http.MethodGet, parentAdmissionPath(a), a)
}

func parentAdmissionPath(a api.ChildAdmission) string {
	return "/v2/instances/" + string(a.Parent.Address.Instance) + "/admissions/" + a.ID
}

// ProvedClose admits only a positive exact-target result from the effect owner.
func ProvedClose(effect *api.CloseEffect, requireWriter bool) bool {
	return effect != nil && effect.Phase == api.EffectClosed && effect.ExitProof != "" &&
		(effect.Writer == "provider_released" || !requireWriter && effect.Terminal == "closed")
}

// PreviewClose cannot dispatch an effect. Only its exact, rooted plan is safe
// to present for confirmation, including when several members share a name.
func (c *Client) PreviewClose(ctx context.Context, target api.LiveTarget, key api.OperationKey, mode string, runAs api.CloseAuthority) (*api.ClosePlan, error) {
	r, err := c.LifecycleClose(ctx, target.Address, key, api.CloseCommand{Kind: "preview", Target: &target, Mode: mode, RunAs: runAs})
	if err != nil {
		return nil, err
	}
	if r.Phase == api.CloseRefused && r.Reason != "" {
		return nil, fmt.Errorf("close preview unavailable · %s", strings.ReplaceAll(r.Reason, "_", " "))
	}
	p := r.Plan
	changed := errors.New("close preview changed · review again")
	if r.Historical || r.Phase != api.CloseNeedsConfirmation || p == nil || p.ID != key.ID || p.RunAs != runAs || len(p.Members) == 0 || p.Members[0].Incarnation != key.Incarnation || p.Members[0].Mode != mode {
		return nil, changed
	}
	digest, err := p.ScopeDigest()
	if err != nil || p.Digest != digest {
		return nil, changed
	}
	expected := []api.LiveTarget{target}
	seen := map[api.LiveAddress]bool{target.Address: true}
	for i, m := range p.Members {
		if i >= len(expected) || m.Target != expected[i] || m.Revision < 0 || !api.ValidUUID(string(m.Incarnation)) {
			return nil, changed
		}
		if _, managed := m.Target.Binding.(api.ManagedBinding); managed {
			if m.Mode != "managed" {
				return nil, changed
			}
		} else if mode == "terminal" && m.Mode != "terminal" || mode != "terminal" && m.Mode != "interrupt" {
			return nil, changed
		}
		for _, child := range m.Children {
			if seen[child.Address] {
				return nil, changed
			}
			seen[child.Address] = true
			expected = append(expected, child)
		}
	}
	if len(expected) != len(p.Members) {
		return nil, changed
	}
	return p, nil
}

func (c *Client) LifecycleClose(ctx context.Context, dest api.LiveAddress, key api.OperationKey, command api.CloseCommand) (api.LifecycleCloseResult, error) {
	r, err := lifecycleJSON[api.LifecycleCloseResult](ctx, c, dest.Host, dest.Enrollment, http.MethodPut,
		"/v2/closes/"+key.String(), command)
	if err == nil && r.Root == dest {
		return r, nil
	}
	if err == nil {
		err = Failed("close_receipt_target_changed", "unknown").Error
	}
	if failure, ok := errors.AsType[*Failure](err); ok {
		// A conflict may point at an existing successful operation with a
		// different command. Its receipt cannot accept this submission.
		if failure.Dispatch == "not_sent" || failure.fromGateway && (failure.Code == "LifecycleConflict" || failure.Code == "OperationNotOwned") {
			return r, err
		}
	}
	checked, observeErr := c.ObserveLifecycleClose(ctx, dest, key)
	if observeErr != nil {
		return checked, errors.Join(err, observeErr)
	}
	return checked, nil
}

func (c *Client) ObserveLifecycleClose(ctx context.Context, dest api.LiveAddress, key api.OperationKey) (api.LifecycleCloseResult, error) {
	r, err := lifecycleCall[api.LifecycleCloseResult](ctx, c, dest.Host, dest.Enrollment, http.MethodGet, "/v2/closes/"+key.String(), nil)
	if err == nil && r.Root != dest {
		return api.LifecycleCloseResult{}, errors.New("this operation belongs to another session")
	}
	return r, err
}

// PutCloseParticipant carries a host-owned branch decision to one participant.
func (c *Client) PutCloseParticipant(ctx context.Context, dest api.LiveAddress, member api.CloseParticipant, action string) (api.MemberReceipt, error) {
	return lifecycleJSON[api.MemberReceipt](ctx, c, dest.Host, dest.Enrollment, http.MethodPut, participantPath(member),
		struct {
			Participant api.CloseParticipant `json:"participant"`
			Action      string               `json:"action"`
		}{member, action})
}

func (c *Client) LifecycleHost(label, handle string) (string, bool) {
	if handle != "" {
		p, ok := c.peerByMachine(handle)
		return p.Machine, ok
	}
	p, ok := c.peerByLabel(label)
	return p.Machine, ok
}

func (c *Client) FinishChild(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	return lifecycleJSON[api.ChildDisposition](ctx, c, a.Parent.Address.Host, a.Parent.Address.Enrollment, http.MethodPut, parentAdmissionPath(a),
		struct {
			Admission api.ChildAdmission `json:"admission"`
			Action    string             `json:"action"`
		}{a, "settle"})
}

func (c *Client) ReserveChild(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	return lifecycleJSON[api.ChildDisposition](ctx, c, a.Parent.Address.Host, a.Parent.Address.Enrollment, http.MethodPut, parentAdmissionPath(a),
		struct {
			Admission api.ChildAdmission `json:"admission"`
			Action    string             `json:"action"`
		}{a, "reserve"})
}

func (c *Client) lifecycleReserveChild(ctx context.Context, parent api.LiveTarget, destination api.HostCapabilities, key api.OperationKey) (api.ChildAdmission, error) {
	admission, err := c.ChildAdmission(ctx, parent, destination, key, api.NewUUID())
	if err != nil {
		return admission, err
	}
	r, err := c.ReserveChild(ctx, admission)
	if err == nil && (r.Historical || r.Admission != admission || r.Phase != "reserved") {
		err = errors.New("the parent did not confirm the child reservation")
	}
	return admission, err
}

func (c *Client) ChildAdmission(ctx context.Context, parent api.LiveTarget, destination api.HostCapabilities, key api.OperationKey, id string) (api.ChildAdmission, error) {
	caps, err := c.LifecycleCapabilities(ctx, parent.Address.Host)
	if err != nil {
		return api.ChildAdmission{}, err
	}
	if caps.Enrollment != parent.Address.Enrollment {
		return api.ChildAdmission{}, errors.New("parent enrollment changed · select again")
	}
	admission := api.ChildAdmission{
		ID: id, Parent: parent, ParentIncarnation: caps.StoreIncarnation,
		DestinationHost: destination.Host, DestinationEnrollment: destination.Enrollment, Launch: key,
	}
	return admission, nil
}

func (c *Client) launchAt(ctx context.Context, caps api.HostCapabilities, request Request) Result {
	in, parent := request.AgentLaunch(), request.LiveParent
	key, scoped := api.ParseOperationKey(request.ID)
	if !scoped {
		return Failed("select_original_operation", "not_sent")
	}
	if request.Observe {
		receipt, err := c.GetLifecycleLaunch(ctx, caps, key)
		if err == nil && parent != nil && (receipt.Placement == nil || receipt.Placement.Parent != *parent) {
			return Failed("SessionIdentityMismatch", "not_sent")
		}
		result := c.presentLifecycleLaunch(ctx, caps, key, in, receipt, err)
		if result.OK && receipt.Phase == api.LaunchOpened && receipt.Effects != nil && api.ValidUUID(receipt.Effects.FirstInputID) {
			value := result.Value.(ManagedLaunch)
			if value.Live == nil {
				return Failed("SessionIdentityMismatch", "not_sent")
			}
			input, failure := c.nativeFirstInput(ctx, *value.Live,
				api.OperationKey{Incarnation: key.Incarnation, ID: receipt.Effects.FirstInputID}, nil)
			if failure == nil {
				value.FirstInput = &input
			}
			return success(value)
		}
		return result
	}
	var placement *api.ChildAdmission
	if parent != nil {
		if key.Incarnation != caps.StoreIncarnation {
			return Failed("select_original_operation", "not_sent")
		}
		observed, err := c.GetLifecycleLaunch(ctx, caps, key)
		if err == nil && (observed.Placement == nil || observed.Placement.Parent != *parent) {
			return Failed("SessionIdentityMismatch", "not_sent")
		}
		if err != nil && !asideFailure(err, "OperationUnobserved") {
			return reviewFailure(err)
		}
		placement = observed.Placement
		if placement == nil {
			a, err := c.ChildAdmission(ctx, *parent, caps, key, api.WorkflowID("attached launch admission", key.String()))
			if err != nil {
				return reviewFailure(err)
			}
			placement = &a
		}
	}
	in.Parent = nil
	return c.LaunchSelected(ctx, caps, key, in, placement)
}

// LaunchSelected can retry the same sealed selection. Placement always names
// the original parent and destination incarnations.
func (c *Client) LaunchSelected(ctx context.Context, caps api.HostCapabilities, key api.OperationKey, in api.AgentLaunchRequest, placement *api.ChildAdmission) Result {
	if !key.Valid() || in.Parent != nil || in.Admission != "" {
		return Failed("invalid_launch_id", "not_sent")
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var cmd api.CreateCommand = api.AgentCreate{Options: in, Placement: placement}
	if in.Conversation != nil {
		chosen := api.SavedAddress{Host: caps.Host, Enrollment: caps.Enrollment, Conversation: *in.Conversation}
		in.Conversation = nil
		if in.ResumeFrom != "" {
			prior, ok := api.ParseOperationKey(in.ResumeFrom)
			if !ok || prior == key || placement != nil {
				return Failed("select_original_operation", "not_sent")
			}
			cmd = api.ExactResumeCreate{Prior: prior, Expected: chosen, RunAs: in.RunAs}
		} else {
			if in.RunAs.UsesSelectedLogin() {
				if in.ExpectedAccount != "" && in.ExpectedAccount != chosen.Conversation.Account {
					return Failed("account_changed", "not_sent")
				}
				in.ExpectedAccount = ""
			}
			cmd = api.ResumeCreate{Saved: chosen, Options: in, Placement: placement}
		}
	}
	if placement != nil {
		if placement.Launch != key || placement.DestinationHost != caps.Host ||
			placement.DestinationEnrollment != caps.Enrollment || caps.StoreIncarnation != key.Incarnation {
			return Failed("SessionIdentityMismatch", "not_sent")
		}
		current, err := c.LifecycleCapabilities(ctx, caps.Host)
		if err != nil {
			return reviewFailure(err)
		}
		if current != caps {
			return Failed("select_original_operation", "not_sent")
		}
		admission, err := c.ReserveChild(ctx, *placement)
		if err != nil {
			return reviewFailure(err)
		}
		if admission.Historical || admission.Admission != *placement || admission.Phase == "canceled" || admission.Phase == "retired" {
			return Failed("BranchChanged", "not_sent")
		}
	}
	reply, err := c.PutLifecycleLaunch(ctx, caps, key, cmd)
	return c.presentLifecycleLaunch(ctx, caps, key, in, reply, err)
}

func (c *Client) presentLifecycleLaunch(ctx context.Context, caps api.HostCapabilities, key api.OperationKey, in api.AgentLaunchRequest, reply api.LifecycleLaunchReceipt, err error) Result {
	if err != nil {
		failure := reviewFailure(err)
		failure.Error.ActionID = key.String()
		return failure
	}
	out := ManagedLaunch{Machine: caps.Host, Operation: key, Live: reply.Target}
	if reply.Effects != nil {
		out.AgentLaunchReceipt = *reply.Effects
	}
	out.LaunchID = key.String()
	out.Reason = reply.Reason
	if reply.Reason == api.WorkspacePlacementUnavailable {
		out.Message = api.ProfileUnavailableText(reply.Reason)
	}
	if out.Interface == "" {
		out.Interface = in.Interface
	}
	switch reply.Phase {
	case api.LaunchOpened:
		if reply.Target == nil {
			return Failed("protocol_error", "unknown")
		}
		out.State = "created"
		if raw, ok := RawTerminalForLive(*reply.Target); ok {
			out.Ref = Ref{raw.Reference}
		} else if managed, ok := reply.Target.Binding.(api.ManagedBinding); ok {
			out.Ref = Ref{Reference{Machine: reply.Target.Address.Host, ConversationID: managed.Conversation}}
		} else {
			return Failed("protocol_error", "unknown")
		}
		out.Handle, _ = api.EncodeLifecycleReference(*reply.Target)
	case api.LaunchRefused, api.LaunchCanceled:
		out.State = "refused"
		if reply.Reason == api.LaunchWriterInUse && reply.Target != nil {
			out.Handle, _ = api.EncodeLifecycleReference(*reply.Target)
			out.Message = "the conversation is already open"
		}
	default:
		out.State = "unknown"
	}
	if a := reply.Placement; a != nil && (out.State == "created" || out.State == "refused") {
		if a.Launch != key || a.DestinationHost != caps.Host || a.DestinationEnrollment != caps.Enrollment {
			return Failed("protocol_error", "unknown")
		}
		if key.Incarnation == caps.StoreIncarnation {
			if _, err := c.FinishChild(ctx, *a); err != nil {
				out.AdmissionFailure = reviewFailure(err).Error
			}
		}
	}
	return success(out)
}
