package fleetclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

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
	caps, err := lifecycleCall[api.HostCapabilities](ctx, c, host, "", http.MethodGet, "/v2/capabilities", nil)
	if err != nil {
		return caps, err
	}
	_, exact := c.lifecyclePeer(host, caps.Enrollment)
	if caps.Host != host || caps.Protocol != api.LifecycleProtocol || !exact || !api.ValidUUID(string(caps.StoreIncarnation)) {
		return caps, errors.New("host capabilities changed · select the machine again")
	}
	return caps, nil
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

func (c *Client) LifecycleClose(ctx context.Context, dest api.LiveAddress, key api.OperationKey, command api.CloseCommand) (api.LifecycleCloseResult, error) {
	return lifecycleJSON[api.LifecycleCloseResult](ctx, c, dest.Host, dest.Enrollment, http.MethodPut,
		"/v2/closes/"+key.String(), command)
}

func (c *Client) ObserveLifecycleClose(ctx context.Context, dest api.LiveAddress, key api.OperationKey) (api.LifecycleCloseResult, error) {
	return lifecycleCall[api.LifecycleCloseResult](ctx, c, dest.Host, dest.Enrollment, http.MethodGet, "/v2/closes/"+key.String(), nil)
}

func (c *Client) RunLifecyclePlan(ctx context.Context, attempt api.CloseAttempt, plan api.ClosePlan) (api.LifecycleCloseResult, error) {
	decision, err := c.Decision(ctx, attempt)
	if err != nil {
		return api.LifecycleCloseResult{}, err
	}
	if decision.Historical || decision.Attempt != attempt || decision.Plan.Digest != plan.Digest {
		return api.LifecycleCloseResult{}, errors.New("close plan changed · review again")
	}
	members := decision.Plan.Members
	if decision.Decision == "preparing" {
		prepareErr := error(nil)
		for _, member := range members {
			_, prepareErr = c.lifecycleParticipant(ctx, attempt, member, "prepare")
			if prepareErr != nil {
				break
			}
		}
		choice := "commit"
		if prepareErr != nil {
			choice = "abort"
		}
		decision, err = lifecycleJSON[api.CloseDecision](ctx, c, attempt.Root.Host, attempt.Root.Enrollment, http.MethodPut,
			"/v2/plans/"+attempt.Plan.String()+"/attempts/"+attempt.ID+"/decision", struct {
				Attempt  api.CloseAttempt `json:"attempt"`
				Decision string           `json:"decision"`
			}{attempt, choice})
		if err != nil {
			return api.LifecycleCloseResult{}, errors.Join(prepareErr, err)
		}
	}
	switch decision.Decision {
	case "abort":
		for _, member := range members {
			_, _ = c.lifecycleParticipant(ctx, attempt, member, "abort")
		}
	case "commit":
		// Participants independently verify direct child receipts. Independent
		// siblings can finish and ancestors can record a confirmed refusal.
		for i := len(members) - 1; i >= 0; i-- {
			_, _ = c.lifecycleParticipant(ctx, attempt, members[i], "execute")
		}
	default:
		return api.LifecycleCloseResult{}, errors.New("close decision remains pending")
	}
	return c.ObserveLifecycleClose(ctx, attempt.Root, api.OperationKey{Incarnation: attempt.Plan.Incarnation, ID: attempt.ID})
}

func (c *Client) lifecycleParticipant(ctx context.Context, attempt api.CloseAttempt, member api.CloseMember, action string) (api.MemberReceipt, error) {
	dest := member.Target.Address
	participant := api.CloseParticipant{Attempt: attempt, Instance: dest.Instance, Incarnation: member.Incarnation}
	return lifecycleJSON[api.MemberReceipt](ctx, c, dest.Host, dest.Enrollment, http.MethodPut, participantPath(participant),
		struct {
			Participant api.CloseParticipant `json:"participant"`
			Action      string               `json:"action"`
		}{participant, action})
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

func (c *Client) launchIndependent(ctx context.Context, host peer, id string, in api.AgentLaunchRequest, observe bool) Result {
	caps, err := c.LifecycleCapabilities(ctx, host.Machine)
	if err != nil {
		return reviewFailure(err)
	}
	key, scoped := api.ParseOperationKey(id)
	if !scoped {
		if !api.ValidUUID(id) {
			return Failed("invalid_launch_id", "not_sent")
		}
		token := host.Machine + "\x00" + id
		if observe {
			saved, known := c.launchOperations.Load(token)
			if !known {
				return Failed("select_original_operation", "not_sent")
			}
			key = saved.(api.OperationKey)
		} else {
			saved, _ := c.launchOperations.LoadOrStore(token, api.OperationKey{Incarnation: caps.StoreIncarnation, ID: id})
			key = saved.(api.OperationKey)
		}
	}
	var reply api.LifecycleLaunchReceipt
	if observe {
		reply, err = c.GetLifecycleLaunch(ctx, caps, key)
	} else {
		var cmd api.CreateCommand = api.AgentCreate{Options: in}
		if in.Conversation != nil {
			chosen := api.SavedAddress{Host: caps.Host, Enrollment: caps.Enrollment, Conversation: *in.Conversation}
			in.Conversation = nil
			if in.ResumeFrom != "" {
				prior, ok := api.ParseOperationKey(in.ResumeFrom)
				if !ok {
					return Failed("select_original_operation", "not_sent")
				}
				if prior == key {
					return Failed("invalid_launch_id", "not_sent")
				}
				cmd = api.ExactResumeCreate{Prior: prior, Expected: chosen, Interactive: in.Interactive}
			} else {
				cmd = api.ResumeCreate{Saved: chosen, Options: in}
			}
		}
		reply, err = c.PutLifecycleLaunch(ctx, caps, key, cmd)
	}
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
	default:
		out.State = "unknown"
	}
	return success(out)
}
