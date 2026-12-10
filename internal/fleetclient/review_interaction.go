package fleetclient

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// AnswerSession pins the enrolled route and store used to scope an answer key.
type AnswerSession struct {
	client  *Client
	host    peer
	address api.SavedAddress
	Store   api.StoreIncarnation
}

func (c *Client) OpenAnswerSession(ctx context.Context, saved api.SavedAddress) (AnswerSession, error) {
	if !saved.Valid() || !api.ValidUUID(saved.Conversation.Thread) {
		return AnswerSession{}, Failed(api.RequestInvalid, "not_sent").Error
	}
	host, ok := c.peerByMachine(saved.Host)
	if !ok {
		return AnswerSession{}, Failed("machine_unknown", "not_sent").Error
	}
	caps, err := c.HostAdvertisement(ctx, saved.Host, saved.Enrollment)
	if err != nil {
		var failure *Failure
		if errors.As(err, &failure) {
			return AnswerSession{}, failure
		}
		return AnswerSession{}, Failed("authority_changed", "not_sent").Error
	}
	enrolled, ok := c.lifecyclePeer(saved.Host, saved.Enrollment)
	if !ok || caps.Enrollment != saved.Enrollment || enrolled.route != host.route {
		return AnswerSession{}, Failed("machine_enrollment_changed", "not_sent").Error
	}
	if caps.Requests != api.RequestsCapability {
		name := api.RequestName(cmp.Or(host.Label, host.Machine))
		return AnswerSession{}, &Failure{Code: api.RequestsUnsupported, Dispatch: "not_sent", Message: "skid on " + name + " predates approvals · update skid there"}
	}
	return AnswerSession{client: c, host: host, address: saved, Store: caps.StoreIncarnation}, nil
}

func (s AnswerSession) ReadPage(ctx context.Context, requireRequests bool) (ManagedView, error) {
	saved := s.address
	ref := Reference{Machine: saved.Host, ConversationID: saved.Conversation.Thread}
	page, err := s.client.managedPageAt(ctx, s.host, ref, &saved.Conversation, "")
	if err != nil {
		return ManagedView{}, err
	}
	if requireRequests && !slices.Contains(page.Capabilities, api.RequestsCapability) {
		return ManagedView{}, &Failure{Code: api.RequestsUnsupported, Dispatch: "not_sent", Message: "this session predates approvals · restart it to answer"}
	}
	return page.ManagedView, nil
}

func (s AnswerSession) List(ctx context.Context) (api.AnswerListing, error) {
	page, err := s.ReadPage(ctx, true)
	if err != nil {
		return api.AnswerListing{}, err
	}
	saved := s.address
	list := api.AnswerListing{
		Offers:  make([]api.AnswerOffer, 0, len(page.Awaiting.Requests)+len(page.Awaiting.MessageQuestions)),
		Unshown: page.Awaiting.Unshown,
	}
	for _, request := range page.Awaiting.Requests {
		list.Offers = append(list.Offers, api.AnswerOffer{Kind: api.OfferRequest,
			Request: &api.RequestOffer{Ref: api.RequestRef{Conversation: saved, Handle: request.Handle}, Request: request}})
	}
	for _, question := range page.Awaiting.MessageQuestions {
		list.Offers = append(list.Offers, api.AnswerOffer{Kind: api.OfferMessageQuestion,
			MessageQuestion: &api.MessageQuestionOffer{
				Ref:      api.MessageQuestionRef{Conversation: saved, WriterEpoch: page.Epoch, InteractionID: question.ID},
				Question: question,
			}})
	}
	return list, nil
}

func (s AnswerSession) AnswerRequest(ctx context.Context, ref api.RequestRef, key api.OperationKey, answer api.Answer, origin api.AnswerOrigin) (api.Receipt, error) {
	in := api.RequestAnswer{Answer: answer, Origin: origin}
	if !in.Valid() || answer.Handle != ref.Handle || answer.Action != key.ID {
		return api.Receipt{}, Failed(api.RequestInvalid, "not_sent").Error
	}
	return s.requestReceipt(ctx, ref, key, api.RequestAnswerPath, in)
}

func (s AnswerSession) ObserveRequest(ctx context.Context, ref api.RequestRef, key api.OperationKey, origin api.AnswerOrigin) (api.Receipt, error) {
	in := api.RequestObserve{Handle: ref.Handle, Action: key.ID, Origin: origin}
	if !in.Valid() {
		return api.Receipt{}, Failed(api.RequestInvalid, "not_sent").Error
	}
	return s.requestReceipt(ctx, ref, key, api.RequestObservePath, in)
}

func (s AnswerSession) requestReceipt(ctx context.Context, ref api.RequestRef, key api.OperationKey, path string, in any) (api.Receipt, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var receipt api.Receipt
	if err := s.checkKey(ref.Conversation, key); err != nil {
		return receipt, err
	}
	path = strings.Replace(path, "{session}", ref.Conversation.Conversation.Thread, 1)
	if err := s.client.reviewAt(ctx, s.host, http.MethodPost, path, in, &receipt); err != nil {
		var failure *Failure
		if errors.As(err, &failure) && failure.Dispatch == "unknown" && !failure.fromGateway {
			return api.Receipt{}, Failed(api.RequestReplyLost, "unknown").Error
		}
		return api.Receipt{}, err
	}
	if receipt.Handle != ref.Handle || receipt.Action != key.ID {
		return api.Receipt{}, Failed(api.RequestReplyLost, "unknown").Error
	}
	return receipt, nil
}

func (s AnswerSession) AnswerMessageQuestion(ctx context.Context, ref api.MessageQuestionRef, key api.OperationKey, in api.MessageQuestionAnswer) (api.MessageQuestionReceipt, error) {
	if !in.Valid() || in.ActionID != key.ID || in.Epoch != ref.WriterEpoch {
		return api.MessageQuestionReceipt{}, Failed("invalid_input", "not_sent").Error
	}
	return s.messageQuestionReceipt(ctx, ref, key, in.Target, http.MethodPut, in)
}

func (s AnswerSession) ObserveMessageQuestion(ctx context.Context, ref api.MessageQuestionRef, key api.OperationKey, target api.ReviewTarget) (api.MessageQuestionReceipt, error) {
	in := api.MessageQuestionObserve{ActionID: key.ID, SessionProtocol: api.ManagedSessionProtocol, Target: target, Epoch: ref.WriterEpoch}
	if !in.Valid() {
		return api.MessageQuestionReceipt{}, Failed("invalid_input", "not_sent").Error
	}
	return s.messageQuestionReceipt(ctx, ref, key, target, http.MethodPost, in)
}

func (s AnswerSession) messageQuestionReceipt(ctx context.Context, ref api.MessageQuestionRef, key api.OperationKey, target api.ReviewTarget, method string, in any) (api.MessageQuestionReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var receipt api.MessageQuestionReceipt
	address := ref.Conversation
	r := Reference{Machine: address.Host, ConversationID: address.Conversation.Thread}
	if !ref.Valid() || !managedTargetMatches(r, target) || !sameConversation(target, &address.Conversation) {
		return receipt, Failed("invalid_input", "not_sent").Error
	}
	if err := s.checkKey(address, key); err != nil {
		return receipt, err
	}
	path := strings.NewReplacer("{session}", r.ConversationID, "{id}", ref.InteractionID).Replace(api.MessageQuestionAnswerPath)
	if err := s.client.reviewAt(ctx, s.host, method, path, in, &receipt); err != nil {
		return api.MessageQuestionReceipt{}, err
	}
	if !receipt.Valid() || receipt.ActionID != key.ID || receipt.QuestionID != ref.InteractionID || receipt.Epoch != ref.WriterEpoch {
		dispatch := "not_sent"
		if method == http.MethodPut {
			dispatch = "unknown"
		}
		return api.MessageQuestionReceipt{}, Failed("protocol_error", dispatch).Error
	}
	return receipt, nil
}

func (s AnswerSession) checkKey(address api.SavedAddress, key api.OperationKey) error {
	if !key.Valid() || address != s.address {
		return Failed("invalid_input", "not_sent").Error
	}
	if key.Incarnation != s.Store {
		return Failed("authority_changed", "not_sent").Error
	}
	host, ok := s.client.lifecyclePeer(address.Host, address.Enrollment)
	if !ok || host.route != s.host.route {
		return Failed("machine_enrollment_changed", "not_sent").Error
	}
	return nil
}

// RequestReceiptWords describes the journaled outcome. Each client adds its
// own recovery keys or commands.
func RequestReceiptWords(receipt api.Receipt, provider, selected string) string {
	provider = strings.ToLower(displaytext.SingleLine(provider))
	switch receipt.State {
	case api.ReceiptResponded:
		if selected != "" {
			return "sent · " + displaytext.SingleLine(selected)
		}
		return "sent"
	case api.ReceiptRecorded, api.ReceiptWriting:
		return "still sending"
	case api.ReceiptUnknown:
		return "unknown · the write was cut off · it may have reached " + provider
	case api.ReceiptVoid:
		return "not sent · it never arrived"
	case api.ReceiptClosed, api.ReceiptRefused:
		switch receipt.Reason {
		case api.ReasonSettled:
			winner := receipt.Winner
			where := "by " + displaytext.SingleLine(winner.Actor.Name)
			if winner.Actor.Kind == api.ReviewHarness {
				where = "by the skid standing grant"
			}
			if winner.Actor.Kind == api.ReviewOwner {
				if winner.Actor.Device == "phone" {
					where = "on android"
				} else {
					where = "on " + displaytext.SingleLine(winner.Actor.Name)
				}
			}
			if winner.Option != nil {
				where += " · " + winner.Option.Label
			}
			return "already answered " + where
		case api.ReasonWithdrawn:
			return "request withdrawn · check the current options"
		case api.ReasonEnded:
			return "not sent · " + provider + " no longer has this request"
		case api.ReasonInvalid:
			if receipt.Field != "" {
				return "not sent · field " + receipt.Field + " doesn't fit the request"
			}
			return "not sent · the answer doesn't fit the request"
		}
	}
	panic("unhandled request receipt")
}

func RequestReplyLostWords(provider string, observing bool) string {
	if observing {
		return "reply lost · check again"
	}
	return "reply lost · it may have reached " + strings.ToLower(displaytext.SingleLine(provider))
}
