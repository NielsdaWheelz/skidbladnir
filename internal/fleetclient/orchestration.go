package fleetclient

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func orchestrationPath(subject api.OrchestrationSubject) string {
	ref, _ := api.EncodeLifecycleReference(subject.Address())
	return "/v2/orchestration/" + ref + "/" + subject.Kind() + "/" + subject.Key().String()
}

func (c *Client) observeOrchestration(ctx context.Context, subject api.OrchestrationSubject, budget time.Duration) (api.OrchestrationWait, error) {
	var wait api.OrchestrationWait
	a := subject.Address()
	host, ok := c.lifecyclePeer(a.Host, a.Enrollment)
	if !ok {
		return wait, Failed("machine_enrollment_changed", "not_sent").Error
	}
	ctx, cancel := context.WithTimeout(ctx, budget+Timeout)
	defer cancel()
	err := c.reviewAt(ctx, host, http.MethodGet, orchestrationPath(subject)+"?timeoutMs="+strconv.FormatInt(budget.Milliseconds(), 10), nil, &wait)
	if err == nil && wait.Subject() != subject {
		err = Failed("protocol_error", "not_sent").Error
	}
	return wait, err
}

// WaitOrchestration observes once when immediate is true. Otherwise a zero
// timeout leaves the overall deadline to ctx.
func (c *Client) WaitOrchestration(ctx context.Context, subject api.OrchestrationSubject, timeout time.Duration, immediate bool) (api.OrchestrationWait, error) {
	if !subject.Valid() {
		return api.OrchestrationWait{}, Failed("invalid_input", "not_sent").Error
	}
	if !immediate && timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	out, err := c.observeOrchestration(ctx, subject, 0)
	if err != nil {
		return out, err
	}
	for !immediate && out.Kind() == "pending" {
		budget := 30 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			budget = min(budget, max(0, time.Until(deadline)))
		}
		latest, err := c.observeOrchestration(ctx, subject, budget)
		if err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				break
			}
			return api.OrchestrationWait{}, err
		}
		out = latest
	}
	if out.Kind() == "pending" {
		last, _ := out.Last()
		return api.TimedOutWait(subject, last), nil
	}
	return out, nil
}

type OrchestrationResult struct {
	Manifest api.OrchestrationManifest `json:"manifest"`
	Answer   string                    `json:"answer"`
}

func (c *Client) ReadOrchestrationResult(ctx context.Context, subject api.OrchestrationSubject) (OrchestrationResult, error) {
	if !subject.Valid() {
		return OrchestrationResult{}, Failed("invalid_input", "not_sent").Error
	}
	address := subject.Address()
	host, ok := c.lifecyclePeer(address.Host, address.Enrollment)
	if !ok {
		return OrchestrationResult{}, Failed("machine_enrollment_changed", "not_sent").Error
	}
	path := orchestrationPath(subject) + "/result?offset="
	var manifest api.OrchestrationManifest
	result, err := readManagedResult("", func(offset int) (api.ReviewAsidePage, error) {
		var received api.OrchestrationResultPage
		sample, cancel := context.WithTimeout(ctx, Timeout)
		defer cancel()
		if err := c.reviewAt(sample, host, http.MethodGet, path+strconv.Itoa(offset), nil, &received); err != nil {
			return api.ReviewAsidePage{}, err
		}
		if received.Manifest.Subject != subject || offset > 0 && manifest != received.Manifest {
			return api.ReviewAsidePage{}, Failed("result_invalid", "not_sent").Error
		}
		manifest = received.Manifest
		m := manifest.Result
		return api.ReviewAsidePage{
			ActionID: manifest.Input.Key().ID, ActualRoot: m.ActualRoot, State: m.State, Reason: m.Reason,
			Length: m.Length, SHA256: m.SHA256, Offset: received.Offset, Page: received.Page,
		}, nil
	})
	if err != nil {
		return OrchestrationResult{}, err
	}
	return OrchestrationResult{Manifest: manifest, Answer: result.Answer}, nil
}

func (c *Client) AckOrchestrationResult(ctx context.Context, subject api.OrchestrationSubject, verified api.OrchestrationManifest) error {
	if !verified.Valid() || verified.Subject != subject {
		return Failed("result_invalid", "not_sent").Error
	}
	a := subject.Address()
	target, ok := c.lifecyclePeer(a.Host, a.Enrollment)
	if !ok {
		return Failed("machine_enrollment_changed", "not_sent").Error
	}
	return c.reviewAt(ctx, target, http.MethodDelete, orchestrationPath(subject)+"/result", verified, nil)
}

func (c *Client) SubmitOrchestration(ctx context.Context, subject api.OrchestrationSubject, steer *api.OrchestrationTurn, wantReturn bool, request Request) (api.OrchestrationReceipt, error) {
	if !subject.Valid() || subject.Kind() != "input" || request.FreshContext || request.CompactBeforeSend != "" ||
		api.IsCompactCommand(request.Text) || api.IsGoalCommand(request.Text) {
		return api.OrchestrationReceipt{}, Failed("orchestration_operation_unavailable", "not_sent").Error
	}
	address := subject.Address()
	if _, ok := c.lifecyclePeer(address.Host, address.Enrollment); !ok {
		return api.OrchestrationReceipt{}, Failed("machine_enrollment_changed", "not_sent").Error
	}
	if err := c.requireManagedOrchestration(ctx, address); err != nil {
		return api.OrchestrationReceipt{}, err
	}
	request.Operation, request.ID, request.Mode = "send", subject.Key().ID, "queue"
	request.WantResult, request.Conversation = true, &address.Conversation
	exact := api.ReviewOrchestration{Key: subject.Key(), Mode: api.OrchestrationIndependent, Return: wantReturn}
	origin, caller, err := c.orchestrationCaller(ctx)
	if err != nil {
		return api.OrchestrationReceipt{}, err
	}
	if caller != nil {
		exact.Origin, exact.OriginIncarnation, exact.OriginTurn = &origin.Address, origin.Incarnation, origin.Turn
		request.OrchestrationCaller = caller
	}
	if wantReturn && exact.Origin == nil {
		return api.OrchestrationReceipt{}, Failed("managed_return_origin_unproved", "not_sent").Error
	}
	if steer != nil {
		if steer.Conversation != address || !api.ValidUUID(steer.WriterEpoch) || !api.ValidReviewWorkID(steer.ReceivingTurn) {
			return api.OrchestrationReceipt{}, Failed("invalid_input", "not_sent").Error
		}
		request.Mode, request.Epoch, request.SteerTurn = "direct", steer.WriterEpoch, steer.ReceivingTurn
		exact.Mode = api.OrchestrationSteer
	}
	request.Orchestration = &exact
	out := c.managedWrite(ctx, request, Reference{Machine: address.Host, ConversationID: address.Conversation.Thread})
	if !out.OK {
		return api.OrchestrationReceipt{}, out.Error
	}
	receipt := out.Value.(api.ReviewReceipt)
	admission := receipt.OrchestrationAdmission(address)
	if steer != nil && receipt.ActualRoot != "" && (receipt.DispatchEpoch != steer.WriterEpoch || receipt.ActualRoot != steer.ReceivingTurn) {
		admission = api.UncertainAdmission("receiving_binding_unproved")
	}
	if task := out.OrchestrationTask; task != nil {
		if exact.Origin == nil || task.Kind() != "task" || task.Address() != *exact.Origin || steer != nil {
			return api.OrchestrationReceipt{}, Failed("task_subject_unproved", "unknown").Error
		}
		subject = *task
	}
	return api.OrchestrationReceipt{Subject: subject, Admission: admission}, nil
}

func (c *Client) orchestrationCaller(ctx context.Context) (api.OrchestrationSender, *api.OrchestrationCaller, error) {
	c.mu.RLock()
	local := c.self
	c.mu.RUnlock()
	if local.Machine == "" || local.Bearer == "" {
		return api.OrchestrationSender{}, nil, nil
	}
	observed, err := process.Observe(process.PID(os.Getpid()))
	if err != nil {
		return api.OrchestrationSender{}, nil, err
	}
	caller := api.OrchestrationCaller{PID: int64(observed.PID), Started: string(observed.StartIdentity)}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var origin api.OrchestrationSender
	path := "/v2/orchestration/callers/" + strconv.FormatInt(caller.PID, 10) + "/" + caller.Started
	if err := c.reviewAt(ctx, peer{Target: local}, http.MethodGet, path, nil, &origin); err != nil {
		if asideFailure(err, "ManagedCallerUnavailable") {
			return api.OrchestrationSender{}, nil, nil
		}
		return api.OrchestrationSender{}, nil, err
	}
	if !origin.Address.Valid() || !api.ValidUUID(string(origin.Incarnation)) || origin.Address.Host != local.Machine ||
		origin.Turn != nil && (origin.Turn.Conversation != origin.Address || !api.ValidUUID(origin.Turn.WriterEpoch) ||
			!api.ValidReviewWorkID(origin.Turn.ReceivingTurn)) {
		return api.OrchestrationSender{}, nil, Failed("managed_caller_unproved", "not_sent").Error
	}
	return origin, &caller, nil
}

func (c *Client) ReadOrchestrationPage(ctx context.Context, address api.SavedAddress, view, cursor string) (api.OrchestrationPage, error) {
	var page api.OrchestrationPage
	query := api.OrchestrationReadRequest{Conversation: address, View: view, Cursor: cursor}
	host, ok := c.lifecyclePeer(address.Host, address.Enrollment)
	if !ok || !query.Valid() {
		return page, Failed("invalid_input", "not_sent").Error
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	err := c.reviewAt(ctx, host, http.MethodPost, "/v2/orchestration/history", query, &page)
	return page, err
}

func (c *Client) StopOrchestration(ctx context.Context, scope api.OrchestrationStopScope, key api.OperationKey) (api.OrchestrationStop, error) {
	var stopped api.OrchestrationStop
	owner, enrollment := scope.Owner()
	host, ok := c.lifecyclePeer(owner, enrollment)
	if !ok || !key.Valid() {
		return stopped, Failed("invalid_input", "not_sent").Error
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	err := c.reviewAt(ctx, host, http.MethodPut, "/v2/orchestration/stops/"+key.String(), scope, &stopped)
	if err != nil {
		return stopped, err
	}
	if original, target, requested := stopped.Request(); requested {
		got, _ := target.Ref()
		want, _ := scope.Ref()
		if original != key || got != want {
			return api.OrchestrationStop{}, Failed("protocol_error", "unknown").Error
		}
	}
	if original, _, ok := stopped.Confirmed(); ok && original != key {
		return api.OrchestrationStop{}, Failed("protocol_error", "unknown").Error
	}
	if original, _, ok := stopped.Unresolved(); ok && original != key {
		return api.OrchestrationStop{}, Failed("protocol_error", "unknown").Error
	}
	return stopped, nil
}

func (c *Client) AnswerOrchestration(ctx context.Context, question api.OrchestrationQuestion, key api.OperationKey, request Request) (api.ReviewInteractionReceipt, error) {
	address := question.Conversation
	if _, err := question.Ref(); err != nil || !key.Valid() {
		return api.ReviewInteractionReceipt{}, Failed("invalid_input", "not_sent").Error
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	caps, err := c.launchHostCapabilities(ctx, address.Host)
	if err != nil {
		return api.ReviewInteractionReceipt{}, err
	}
	if caps.ManagedOrchestration != api.ManagedOrchestrationProtocol {
		return api.ReviewInteractionReceipt{}, Failed("OrchestrationProtocolMismatch", "not_sent").Error
	}
	if caps.Enrollment != address.Enrollment || caps.StoreIncarnation != key.Incarnation {
		return api.ReviewInteractionReceipt{}, Failed("authority_changed", "not_sent").Error
	}
	request.Operation, request.ID, request.AnswerActionID = "answer", question.InteractionID, key.ID
	request.Epoch, request.Conversation = question.WriterEpoch, &address.Conversation
	out := c.answerInteraction(ctx, Reference{Machine: address.Host, ConversationID: address.Conversation.Thread}, request)
	if !out.OK {
		return api.ReviewInteractionReceipt{}, out.Error
	}
	return out.Value.(api.ReviewInteractionReceipt), nil
}

func (c *Client) ReplyOrchestration(ctx context.Context, subject api.OrchestrationSubject, key api.OperationKey, text string) (api.OrchestrationReceipt, error) {
	var receipt api.OrchestrationReceipt
	if !subject.Valid() || subject.Kind() != "input" || !key.Valid() || text == "" || !api.ValidPromptText(text) {
		return receipt, Failed("invalid_input", "not_sent").Error
	}
	address := subject.Address()
	origin, caller, err := c.orchestrationCaller(ctx)
	if err != nil {
		return receipt, err
	}
	host, ok := c.lifecyclePeer(address.Host, address.Enrollment)
	if !ok || caller == nil || origin.Address != address {
		return receipt, Failed("replying_conversation_unproved", "not_sent").Error
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	err = c.reviewAt(ctx, host, http.MethodPut, orchestrationPath(subject)+"/replies/"+key.String(),
		api.OrchestrationReplyRequest{Caller: *caller, Text: text}, &receipt)
	return receipt, err
}
