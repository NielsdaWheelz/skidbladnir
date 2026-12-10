package sessionui

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type requestAttempt struct {
	Request api.Request      `json:"request"`
	Target  api.ReviewTarget `json:"target"`
	Action  string           `json:"action"`
	Label   string           `json:"label,omitempty"`
	Index   int              `json:"index"`
	Receipt *api.Receipt     `json:"receipt,omitempty"`
}

type requestAttempts map[string]requestAttempt

func (a *requestAttempts) UnmarshalJSON(data []byte) error {
	var entries map[string]json.RawMessage
	_ = json.Unmarshal(data, &entries)
	*a = make(requestAttempts, len(entries))
	for handle, data := range entries {
		var e requestAttempt
		if json.Unmarshal(data, &e) == nil && e.Request.Handle == handle && e.Request.Valid() &&
			api.ValidUUID(e.Action) && api.ValidUUID(e.Target.Thread) && e.Index >= 0 &&
			(e.Receipt == nil || e.Receipt.Handle == handle && e.Receipt.Action == e.Action) {
			(*a)[handle] = e
		}
	}
	return nil
}

type requestResult struct {
	view    *passageView
	attempt requestAttempt
	receipt api.Receipt
	observe bool
	err     error
}

func (p *passageView) openCardRequests() []api.Request {
	var open []api.Request
	if p.pendingPageCurrent() {
		open = slices.Clone(p.latest.Awaiting.Requests)
	}
	var settled []requestAttempt
	for handle, a := range p.local.RequestAttempts {
		if p.receiptInReader(a.Target) && !slices.ContainsFunc(open, func(r api.Request) bool { return r.Handle == handle }) {
			settled = append(settled, a)
		}
	}
	slices.SortFunc(settled, func(a, b requestAttempt) int {
		if a.Index != b.Index {
			return a.Index - b.Index
		}
		return strings.Compare(a.Action, b.Action)
	})
	for _, a := range settled {
		open = slices.Insert(open, min(a.Index, len(open)), a.Request)
	}
	return open
}

func (p *passageView) answerCard(request api.Request, answer api.Answer, label string) tea.Cmd {
	if p.requestFlight != "" || !p.pendingPageCurrent() {
		return nil
	}
	i := slices.IndexFunc(p.latest.Awaiting.Requests, func(r api.Request) bool { return r.Handle == request.Handle })
	if i == -1 {
		return nil
	}
	answer.Handle, answer.Action = request.Handle, newUUID()
	if !answer.Valid() {
		p.fail("not sent · the answer doesn't fit the request")
		return nil
	}
	a := requestAttempt{Request: request, Target: *p.latest.Target, Action: answer.Action, Label: label, Index: i}
	if p.local.RequestAttempts == nil {
		p.local.RequestAttempts = make(requestAttempts)
	}
	p.local.RequestAttempts[request.Handle] = a
	if !p.persist() {
		delete(p.local.RequestAttempts, request.Handle)
		return nil
	}
	delete(p.requestFailure, request.Handle)
	return p.callCard(a, &answer)
}

func (p *passageView) observeCard(handle string) tea.Cmd {
	a, ok := p.local.RequestAttempts[handle]
	if !ok || p.requestFlight != "" || !p.receiptInReader(a.Target) {
		return nil
	}
	return p.callCard(a, nil)
}

func (p *passageView) callCard(a requestAttempt, answer *api.Answer) tea.Cmd {
	origin := api.AnswerOrigin{Kind: api.OriginDevice, Device: &api.DeviceOrigin{}}
	route, in := api.RequestObservePath, any(api.RequestObserve{Handle: a.Request.Handle, Action: a.Action, Origin: origin})
	if answer != nil {
		route, in = api.RequestAnswerPath, api.RequestAnswer{Answer: *answer, Origin: origin}
	}
	p.requestFlight, p.requestChecking = a.Action, answer == nil
	path := strings.Replace(route, "{session}", a.Target.Thread, 1)
	epoch := p.latest.Epoch
	var files map[string][]string
	if answer != nil && answer.Kind == api.AnswerFields {
		if draft := p.requestForms[a.Request.Handle]; draft != nil {
			files = maps.Clone(draft.files)
		}
	}
	return func() tea.Msg {
		var receipt api.Receipt
		if len(files) != 0 {
			if err := p.stageRequestFiles(a, epoch, answer, files); err != nil {
				return requestResult{view: p, attempt: a, err: err}
			}
			in = api.RequestAnswer{Answer: *answer, Origin: origin}
		}
		err := p.client.Review(p.ctx, a.Target.Session.Machine, http.MethodPost, path, in, &receipt)
		if err == nil && (receipt.Handle != a.Request.Handle || receipt.Action != a.Action || !receipt.Valid()) {
			err = fleetclient.Failed(api.RequestReplyLost, "unknown").Error
		}
		return requestResult{p, a, receipt, answer == nil, err}
	}
}

func (p *passageView) settleRequestCard(result requestResult) {
	a := result.attempt
	handle := a.Request.Handle
	if p.requestFlight != a.Action || p.local.RequestAttempts[handle].Action != a.Action {
		return
	}
	p.requestFlight, p.requestChecking = "", false
	if result.err == nil {
		a.Receipt = &result.receipt
		p.local.RequestAttempts[handle] = a
		if a.Receipt.State == api.ReceiptResponded {
			delete(p.requestForms, handle)
		}
	} else {
		var failure *fleetclient.Failure
		if !result.observe && errors.As(result.err, &failure) && failure.Dispatch == "not_sent" {
			delete(p.local.RequestAttempts, handle)
			if p.requestFailure == nil {
				p.requestFailure = make(map[string]string)
			}
			p.requestFailure[handle] = "not sent · " + reviewError(result.err)
		}
	}
	p.persist()
}

func (p *passageView) answerInFlight() bool { return p.requestFlight != "" }

func (a requestAttempt) receiptFinal() bool {
	return a.Receipt != nil && a.Receipt.State != api.ReceiptRecorded && a.Receipt.State != api.ReceiptWriting
}

func (p *passageView) clearPaintedRequest() {
	if p.focus != passagePending || p.item.id != p.requestEdit.handle {
		p.requestEdit = requestCardEdit{}
	}
	handle := p.paintedReceipt
	if handle == "" || !p.pendingPageCurrent() ||
		slices.ContainsFunc(p.latest.Awaiting.Requests, func(request api.Request) bool { return request.Handle == handle }) {
		return
	}
	p.paintedReceipt = ""
	a := p.local.RequestAttempts[handle]
	if a.receiptFinal() {
		delete(p.local.RequestAttempts, handle)
		if !p.persist() {
			p.local.RequestAttempts[handle] = a
		}
	}
}

func (p *passageView) stageRequestFiles(a requestAttempt, epoch string, answer *api.Answer, files map[string][]string) error {
	fields := slices.Sorted(maps.Keys(files))
	count := 0
	for _, paths := range files {
		count += len(paths)
	}
	if count > api.QuestionAttachmentCount {
		return fleetclient.Failed("too many question attachments", "not_sent").Error
	}
	index := 0
	for _, field := range fields {
		q := api.AttachmentQuestion{
			Kind: api.AttachmentRequest, Request: &api.RequestFile{Handle: a.Request.Handle, Field: field},
		}
		part := (*answer.Fields)[field]
		if part.Text != nil {
			value := *part.Text
			value.Attachments = slices.Clone(value.Attachments)
			part.Text = &value
		}
		if part.Choice != nil {
			value := *part.Choice
			value.Attachments = slices.Clone(value.Attachments)
			part.Choice = &value
		}
		(*answer.Fields)[field] = part
		for _, path := range files[field] {
			err := func() error {
				file, err := fleetclient.OpenQuestionAttachment(path)
				if err != nil {
					return err
				}
				defer file.Close()
				switch {
				case part.Text != nil:
					part.Text.Attachments = append(part.Text.Attachments, file.Descriptor)
				case part.Choice != nil:
					part.Choice.Attachments = append(part.Choice.Attachments, file.Descriptor)
				default:
					return errors.New("this field has no file answer")
				}
				if !answer.Valid() {
					return errors.New("the attachments do not fit this answer")
				}
				return p.client.UploadAnswerAttachment(p.ctx, a.Target, epoch, a.Action, index, q, file)
			}()
			if err != nil {
				return &fleetclient.Failure{Code: "attachment_failed", Dispatch: "not_sent", Message: "could not attach " + filepath.Base(path) + " · " + err.Error()}
			}
			index++
		}
	}
	return nil
}
