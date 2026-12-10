package fleetclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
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

// enrolledRoute captures the destination and its credentials in the same roster
// snapshot that checks the observed machine and route.
func (c *Client) enrolledRoute(authority api.HostIdentity, route string) (peer, *Failure) {
	if !api.ValidEnrollment(authority.Enrollment) {
		return peer{}, Failed("machine_enrollment_unconfirmed", "not_sent").Error
	}
	p, ok := c.lifecyclePeer(authority.Host, authority.Enrollment)
	if !ok || p.enrollment != authority.Enrollment || route == "" || p.route != route {
		return peer{}, Failed("machine_enrollment_changed", "not_sent").Error
	}
	return p, nil
}

func lifecycleCall[T any](ctx context.Context, c *Client, host, enrollment, method, path string, body []byte) (T, error) {
	var result T
	p, ok := c.lifecyclePeer(host, "")
	if !ok {
		return result, Failed("machine_unknown", "not_sent").Error
	}
	if enrollment != "" && p.enrollment == "" {
		return result, Failed("machine_enrollment_unconfirmed", "not_sent").Error
	}
	if enrollment != "" && enrollment != p.enrollment {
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

func (c *Client) HostIdentity(ctx context.Context, host string) (api.HostIdentity, error) {
	caps, err := c.HostAdvertisement(ctx, host, "")
	return caps.HostIdentity, err
}

func (c *Client) HostAdvertisement(ctx context.Context, host, enrollment string) (api.HostAdvertisement, error) {
	caps, err := lifecycleCall[api.HostAdvertisement](ctx, c, host, enrollment, http.MethodGet, "/v2/capabilities", nil)
	if err != nil {
		return caps, err
	}
	if caps.Host != host || caps.Protocol != api.LifecycleProtocol || caps.CurrentProtocol != api.CurrentProtocol || !api.ValidEnrollment(caps.Enrollment) || !api.ValidUUID(string(caps.StoreIncarnation)) {
		return caps, errors.New("host capabilities changed · select the machine again")
	}
	if enrollment != "" && caps.Enrollment != enrollment {
		return caps, Failed("machine_enrollment_changed", "not_sent").Error
	}
	if _, exact := c.lifecyclePeer(host, caps.Enrollment); !exact {
		return caps, errors.New("host enrollment unconfirmed · select the machine again")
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

func (c *Client) PutLifecycleLaunch(ctx context.Context, caps api.HostIdentity, key api.OperationKey, cmd api.CreateCommand) (api.LifecycleLaunchReceipt, error) {
	body, err := api.EncodeCreateCommand(cmd)
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	return c.PutLaunchBytes(ctx, caps, key, body)
}

func (c *Client) PutLaunchBytes(ctx context.Context, caps api.HostIdentity, key api.OperationKey, body []byte) (api.LifecycleLaunchReceipt, error) {
	reply, err := lifecycleCall[api.LifecycleLaunchReceipt](ctx, c, caps.Host, caps.Enrollment, http.MethodPut, "/v2/launches/"+key.String(), body)
	if err == nil && !matchingLifecycleLaunch(reply, caps, key) {
		err = Failed("protocol_error", "unknown").Error
	}
	return reply, err
}

func (c *Client) GetLifecycleLaunch(ctx context.Context, caps api.HostIdentity, key api.OperationKey) (api.LifecycleLaunchReceipt, error) {
	reply, err := lifecycleCall[api.LifecycleLaunchReceipt](ctx, c, caps.Host, caps.Enrollment, http.MethodGet, "/v2/launches/"+key.String(), nil)
	if err == nil && !matchingLifecycleLaunch(reply, caps, key) {
		err = Failed("protocol_error", "not_sent").Error
	}
	return reply, err
}

// ShellFrom issues one launch or reads the original launch when given its key.
func (c *Client) ShellFrom(ctx context.Context, source api.LiveTarget, key api.OperationKey) (api.OperationKey, api.LifecycleLaunchReceipt, error) {
	if key.Valid() {
		caps := api.HostIdentity{Host: source.Address.Host, Enrollment: source.Address.Enrollment}
		receipt, err := c.GetLifecycleLaunch(ctx, caps, key)
		return key, receipt, err
	}
	caps, err := c.HostIdentity(ctx, source.Address.Host)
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

func matchingLifecycleLaunch(reply api.LifecycleLaunchReceipt, caps api.HostIdentity, key api.OperationKey) bool {
	if reply.Operation != key {
		return false
	}
	if reply.Target == nil {
		return reply.Phase != api.LaunchOpened
	}
	return reply.Target.Address.Host == caps.Host && reply.Target.Address.Enrollment == caps.Enrollment
}

func (c *Client) Family(ctx context.Context, slot api.SessionAddress) (api.CloseMember, error) {
	return lifecycleJSON[api.CloseMember](ctx, c, slot.Host, slot.Enrollment, http.MethodGet, "/v2/family", slot)
}

func (c *Client) VerifiedFamily(ctx context.Context, slot api.SessionAddress) (api.CloseMember, error) {
	return lifecycleJSON[api.CloseMember](ctx, c, slot.Host, slot.Enrollment, http.MethodGet, "/v2/family/verified", slot)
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

func (c *Client) ChildAdmission(ctx context.Context, parent api.LiveTarget, destination api.HostIdentity, key api.OperationKey, id string) (api.ChildAdmission, error) {
	caps, err := c.HostIdentity(ctx, parent.Address.Host)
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

func (c *Client) launchAt(ctx context.Context, caps api.HostIdentity, request Request) Result {
	in, parent := request.AgentLaunch(), request.LiveParent
	if request.Operation == "start" && !request.Delegate && request.Interface == api.LaunchManaged {
		in.ManagedBrief = request.Text
	}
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
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd, err := SelectedCommand(caps, key, in, placement)
	if err != nil {
		return reviewFailure(err)
	}
	if placement != nil {
		current, err := c.HostIdentity(ctx, caps.Host)
		if err != nil {
			return reviewFailure(err)
		}
		if current != caps {
			return Failed("select_original_operation", "not_sent")
		}
		if err := c.ReserveLaunchChild(ctx, *placement); err != nil {
			return reviewFailure(err)
		}
	}
	reply, err := c.PutLifecycleLaunch(ctx, caps, key, cmd)
	return c.presentLifecycleLaunch(ctx, caps, key, in, reply, err)
}

func (c *Client) ReserveLaunchChild(ctx context.Context, placement api.ChildAdmission) error {
	d, err := c.ReserveChild(ctx, placement)
	if err != nil {
		return err
	}
	if d.Admission != placement {
		return Failed("protocol_error", "unknown").Error
	}
	if d.Historical || d.Phase == "canceled" || d.Phase == "retired" {
		return Failed("BranchChanged", "not_sent").Error
	}
	if d.Phase != "reserved" && d.Phase != "linked" {
		return Failed("launch_parent_unconfirmed", "unknown").Error
	}
	return nil
}

func SelectedCommand(caps api.HostIdentity, key api.OperationKey, in api.AgentLaunchRequest, placement *api.ChildAdmission) (api.CreateCommand, error) {
	if !key.Valid() || in.Parent != nil || in.Admission != "" {
		return nil, Failed("invalid_launch_id", "not_sent").Error
	}
	if placement != nil && (placement.Launch != key || placement.DestinationHost != caps.Host ||
		placement.DestinationEnrollment != caps.Enrollment || caps.StoreIncarnation != key.Incarnation) {
		return nil, Failed("SessionIdentityMismatch", "not_sent").Error
	}
	var cmd api.CreateCommand = api.AgentCreate{Options: in, Placement: placement}
	if in.Conversation != nil {
		chosen := api.SavedAddress{Host: caps.Host, Enrollment: caps.Enrollment, Conversation: *in.Conversation}
		in.Conversation = nil
		if in.ResumeFrom != "" {
			prior, ok := api.ParseOperationKey(in.ResumeFrom)
			if !ok || prior == key || placement != nil {
				return nil, Failed("select_original_operation", "not_sent").Error
			}
			cmd = api.ExactResumeCreate{Prior: prior, Expected: chosen, RunAs: in.RunAs}
		} else {
			if in.RunAs.UsesSelectedLogin() {
				if in.ExpectedAccount != "" && in.ExpectedAccount != chosen.Conversation.Account {
					return nil, Failed("account_changed", "not_sent").Error
				}
				in.ExpectedAccount = ""
			}
			cmd = api.ResumeCreate{Saved: chosen, Options: in, Placement: placement}
		}
	}
	return cmd, nil
}

func (c *Client) presentLifecycleLaunch(ctx context.Context, caps api.HostIdentity, key api.OperationKey, request api.AgentLaunchRequest, reply api.LifecycleLaunchReceipt, err error) Result {
	if err != nil {
		failure := reviewFailure(err)
		failure.Error.ActionID = key.String()
		return failure
	}
	out := ManagedLaunch{Machine: caps.Host, Operation: key, Live: reply.Target, Lifecycle: reply}
	if reply.Effects != nil {
		out.AgentLaunchReceipt = *reply.Effects
	}
	out.LaunchID = key.String()
	out.Reason = reply.Reason
	if reply.Reason == api.WorkspacePlacementUnavailable {
		out.Message = api.ProfileUnavailableText(reply.Reason)
	}
	if out.Interface == "" {
		out.Interface = request.Interface
	}
	if request.Conversation != nil && strings.EqualFold(request.Conversation.Provider, "Codex") && reply.Target != nil && out.Interface == api.LaunchNative && !reply.ConfirmsNativeOpen() {
		return Failed("protocol_error", "unknown")
	}
	switch reply.Phase {
	case api.LaunchOpened:
		if reply.Target == nil {
			return Failed("protocol_error", "unknown")
		}
		out.State = "created"
		if raw, ok := RawTerminalForLive(*reply.Target); ok {
			out.Ref = raw.cliRef()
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
