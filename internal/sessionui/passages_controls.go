package sessionui

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type passageControlAnswer struct {
	statusOperation
	view *passageView
	err  error
}

func (p *passageView) pageInteractions() []api.ReviewInteraction {
	if len(p.latest.PendingInteractions) != 0 {
		return p.latest.PendingInteractions
	}
	if p.latest.Interaction != nil {
		return []api.ReviewInteraction{*p.latest.Interaction}
	}
	return nil
}

func (p *passageView) hasBlockingInteraction() bool {
	return slices.ContainsFunc(p.pageInteractions(), func(q api.ReviewInteraction) bool { return q.ResponseMode != "message" })
}

func (p *passageView) showsPendingApproval() bool {
	return p.workCurrent && p.latest.Target != nil && p.latest.Epoch != "" && p.child == nil && p.window.WorkID == "" &&
		slices.ContainsFunc(p.pageInteractions(), func(q api.ReviewInteraction) bool { return q.Kind == "approval" && q.ResponseMode != "message" })
}

type passageAnswerAttempt struct {
	Prompt        *api.ReviewInteraction      `json:"prompt,omitempty"`
	Status        string                      `json:"status,omitempty"`
	InteractionID string                      `json:"interactionId"`
	RequestID     string                      `json:"requestId,omitempty"`
	Label         string                      `json:"label,omitempty"`
	WorkID        string                      `json:"workId,omitempty"`
	Answer        api.ReviewInteractionAnswer `json:"answer"`
	Recorded      bool                        `json:"recorded,omitempty"`
}

type passageAnswerResult struct {
	statusOperation
	view    *passageView
	attempt passageAnswerAttempt
	receipt api.ReviewInteractionReceipt
	submit  bool
	err     error
}

func sameAnswerConversation(original, current api.ReviewTarget) bool {
	return original.Thread != "" && original.Session == current.Session && original.PaneID == current.PaneID &&
		original.Thread == current.Thread && original.Account == current.Account && original.Profile == current.Profile &&
		original.Foreground.Provider == current.Foreground.Provider
}

func (p *passageView) answerPanels() []api.ReviewInteraction {
	var prompts []api.ReviewInteraction
	for _, entry := range p.waitingRequests() {
		prompts = append(prompts, *entry.request)
	}
	return prompts
}

func (p *passageView) selectAnswer(prompt api.ReviewInteraction) {
	if p.latest.Target != nil {
		p.focusAnswer(prompt, *p.latest.Target, p.latest.Epoch)
	}
}

func (p *passageView) focusAnswer(prompt api.ReviewInteraction, target api.ReviewTarget, epoch string) {
	p.browser.selectField(nil)
	p.answer = &prompt
	p.answerTop = -1
	p.noteField = false
	p.answerForm = nil
	p.answerTarget, p.answerEpoch = target, epoch
	p.answerManaged = p.workScope(target, epoch) && p.candidatePage() &&
		slices.ContainsFunc(p.pageInteractions(), func(q api.ReviewInteraction) bool { return reflect.DeepEqual(q, prompt) })
	if prompt.ResponseMode == "message" {
		p.answerManaged = p.currentMessageQuestion()
	}
	draft := p.questionDraft()
	p.answerField = min(max(0, draft.Field), max(0, len(prompt.Fields)-1))
	p.answerChoice, p.answerFeedback = draft.Choice, ""
	if prompt.ResponseMode == "message" {
		p.answerEditors = make([]field, len(draft.Fields))
		for i, value := range draft.Fields {
			p.answerEditors[i] = newField(value.Text, textedit.Lines, validAnswerText)
		}
	} else {
		p.answerEditors = []field{newField(draft.Text, textedit.Line, func(value string) bool {
			limit := api.ReviewTextLimit
			if p.editingChoiceNote() {
				limit -= len(p.answer.Choices[p.answerChoice])
			}
			return len(value) <= limit && !strings.ContainsRune(value, 0)
		})}
	}
	if p.answerChoice < 0 && len(prompt.Choices) > 0 {
		p.answerChoice = 0
	}

}

func (p *passageView) showInteraction(work string) {
	if work == "" {
		p.openWaiting()
		return
	}
	for _, entry := range p.waitingRequests() {
		if entry.request.WorkID == work {
			p.focusAnswer(*entry.request, entry.target, entry.epoch)
			return
		}
	}
}

func (p *passageView) answerAttempt() *passageAnswerAttempt {
	if p.answer != nil {
		for _, attempt := range p.local.AnswerAttempts {
			if attempt.matches(*p.answer, p.answerTarget, p.answerEpoch) {
				return &attempt
			}
		}
	}
	return nil
}

func (a passageAnswerAttempt) matches(prompt api.ReviewInteraction, target api.ReviewTarget, epoch string) bool {
	return a.Answer.Target == target && a.Answer.Epoch == epoch && a.InteractionID == prompt.ID &&
		a.WorkID == prompt.WorkID && a.Answer.ResponseMode == prompt.ResponseMode &&
		(a.RequestID == "" || a.RequestID == prompt.RequestID)
}

func (p *passageView) checkAnswer(attempt *passageAnswerAttempt) tea.Cmd {
	if attempt == nil || p.answerBusy != "" || !p.receiptInReader(attempt.Answer.Target) {
		return nil
	}
	return p.requestAnswer(*attempt, false)
}

func (p *passageView) requestAnswer(attempt passageAnswerAttempt, submit bool) tea.Cmd {
	p.answerBusy = attempt.Answer.ActionID
	method := http.MethodPut
	body := attempt.Answer
	if !submit {
		method = http.MethodPost
		// Only the transport address follows a replacement writer. The receipt
		// belongs to the original conversation, epoch, interaction and action.
		if body.ResponseMode != "message" && p.workCurrent && p.latest.Target != nil && sameAnswerConversation(body.Target, *p.latest.Target) {
			body.Target = *p.latest.Target
		}
		body.ReceiptOnly = true
		body.Answer, body.Note, body.Decision, body.Mode = "", "", "", ""
		body.Fields, body.Attachments = nil, nil
	}
	path := "/v1/sessions/" + body.Target.Session.Address() + "/managed/interactions/" + attempt.InteractionID + "/answer"
	operation := p.browser.status.begin()
	return func() tea.Msg {
		var receipt api.ReviewInteractionReceipt
		err := p.client.Review(p.ctx, body.Target.Session.Machine, method, path, body, &receipt)
		return passageAnswerResult{operation, p, attempt, receipt, submit, err}
	}
}

func (p *passageView) settleAnswer(result passageAnswerResult) {
	attempt := result.attempt
	if p.answerBusy != attempt.Answer.ActionID {
		return
	}
	p.answerBusy = ""
	receipt := result.receipt
	notice := ""
	resolved := false
	var failure *fleetclient.Failure
	if result.submit && errors.As(result.err, &failure) && failure.Dispatch == "not_sent" {
		notice, resolved = "answer refused · "+reviewError(result.err), true
		if failure.Code == "ManagedSessionProtocolMismatch" {
			notice = "update skid on the execution host before answering"
		}
		if attempt.Answer.ResponseMode == "message" {
			notice = "answer not sent · " + reviewError(result.err)
		}
	} else if result.err == nil && receipt.ActionID == attempt.Answer.ActionID &&
		receipt.InteractionID == attempt.InteractionID && receipt.Epoch == attempt.Answer.Epoch {
		switch {
		case attempt.Answer.ResponseMode == "message":
			if receipt.ResponseMode == "message" && receipt.NativeID == "" && (receipt.WinnerActionID == "" || api.ValidUUID(receipt.WinnerActionID)) {
				state := receipt.State
				if state == "sent" && (receipt.ActualRoot == "" || receipt.AcceptedItem == "") {
					state = "unknown"
				}
				attempt.Status = state
				notice = messageQuestionStatus(state)
				if receipt.WinnerActionID != "" && receipt.WinnerActionID != attempt.Answer.ActionID {
					notice += " · another action won"
				}
				reasonInLabel := state == "superseded" && receipt.Reason == "question_answer_edited" ||
					state == "removed" && (receipt.Reason == "queue_removed" || receipt.Reason == "queue_recalled")
				if receipt.Reason != "" && !reasonInLabel {
					notice += " · " + receipt.Reason
				}
				resolved = state == "sent" || state == "dismissed" || state == "refused" || questionQueueChanged(state)
			}
		case api.RecordedInteractionAnswer(receipt.State, receipt.NativeID) && receipt.Reason == "" &&
			(attempt.RequestID == "" || receipt.NativeID == attempt.RequestID):
			attempt.Recorded = true
			switch receipt.State {
			case "submitted":
				notice, resolved = "answer submitted · native response written", true
			case "closed":
				notice, resolved = "answer recorded · native request closed before submission", true
			}
		case receipt.State == "refused" && receipt.Reason != "":
			notice, resolved = "answer refused · "+receipt.Reason, true
		}
	}
	// Older journals used the interaction id as the map key.
	key := attempt.Answer.ActionID
	if old, ok := p.local.AnswerAttempts[attempt.InteractionID]; ok && old.Answer.ActionID == key {
		key = attempt.InteractionID
	}
	if resolved {
		delete(p.local.AnswerAttempts, key)
	} else {
		p.local.AnswerAttempts[key] = attempt
	}
	if !p.persist() && resolved {
		p.local.AnswerAttempts[key] = attempt
		p.fail("could not save answer receipt")
	}
	if p.answer != nil && attempt.matches(*p.answer, p.answerTarget, p.answerEpoch) {
		p.answerFeedback = notice
		p.answerFailed = result.err != nil || receipt.State == "refused" || receipt.State == "unknown" || attempt.Status == "unknown"
		// The receipt can arrive before the original card's saved answers.
		if resolved && questionQueueChanged(receipt.State) && receipt.WinnerActionID == attempt.Answer.ActionID {
			p.answer.Answers = attempt.Answer.Fields
		}
	}
}

func (p *passageView) answerKey(key tea.KeyPressMsg) tea.Cmd {
	prompt := p.answer
	if key.String() == "ctrl+c" {
		p.cancelAnswer()
		return nil
	}
	if p.answerForm != nil {
		if editor, input := p.answerForm.edit(p.answerFormOffer(), key); editor != nil && input.handled {
			return p.browser.fieldEffect(editor, input)
		}
		p.browser.selectField(nil)
		switch key.String() {
		case "esc":
			p.answerForm = nil
			return nil
		case "enter":
			return p.callbackAnswerKey(key)
		case "ctrl+n":
			p.answerForm = nil
		default:
			return nil
		}
	}
	if prompt.ResponseMode == "message" && key.String() == "esc" && p.messageQuestionWritable() {
		d := p.questionDraft()
		if d.Fields[p.answerField].Choice == -1 && p.answerEditor().collapse() {
			p.browser.selectField(nil)
			return nil
		}
	}
	if prompt.ResponseMode != "message" && p.editingAnswerText() {
		if input := p.editAnswerValue(func(f *field) fieldInput { return f.key(tea.Key(key)) }); input.handled {
			return p.browser.fieldEffect(p.answerEditor(), input)
		}
	}
	if key.String() == "f" && prompt.Form != nil && p.answerManaged && prompt.AnswerUnavailableReason == "" &&
		p.answerAttempt() == nil && p.answerFeedback == "" && p.answerBusy == "" {
		if offer := p.answerFormOffer(); actionFormSupported(offer) {
			p.answerForm = &passageActionForm{}
			for _, field := range prompt.Form.Fields {
				if len(field.Default) == 0 {
					continue
				}
				value := string(field.Default)
				if field.Nullable && value == "null" {
					p.answerForm.slot(field.Key).empty = formNull
					continue
				}
				if field.Kind == "text" || field.Kind == "choice" {
					if json.Unmarshal(field.Default, &value) != nil {
						continue
					}
				}
				p.answerForm.set(field.Key, value)
			}
		}
		return nil
	}
	switch key.String() {
	case imagePasteChord, attachmentChord:
		if problem := p.answerFileProblem(); problem != "" {
			p.fail(problem)
			return nil
		}
		if key.String() == imagePasteChord {
			return p.pasteClipboardImage()
		}
		picker := &passageAttachmentPicker{question: p.answer, choices: []string{"attach"}, imageReader: viewerImageReader()}
		if picker.imageReader != "" {
			picker.choices = append(picker.choices, "clipboard")
		}
		p.offerWindowCapture(picker)
		p.attachmentPicker = picker
	case "esc":
		p.closeAnswer()
	case "r":
		if attempt := p.answerAttempt(); attempt != nil {
			return p.checkAnswer(attempt)
		}
		if p.answerFeedback != "" {
			return nil
		}
		if p.answer.ResponseMode == "message" {
			return p.messageQuestionKey(key)
		}
		return p.callbackAnswerKey(key)
	case "ctrl+n":
		entries := p.waitingRequests()
		if n := len(entries); n > 0 {
			i := slices.IndexFunc(entries, func(e passageActivity) bool {
				return e.request.ID == p.answer.ID && e.target == p.answerTarget && e.epoch == p.answerEpoch
			})
			next := entries[(i+1)%n]
			p.focusAnswer(*next.request, next.target, next.epoch)
		}
	case "pgup":
		p.answerTop = max(0, p.answerTop-max(1, p.height/2-1))
	case "pgdown":
		p.answerTop += max(1, (p.height-8)/2)
	default:
		if p.answer.ResponseMode == "message" {
			return p.messageQuestionKey(key)
		}
		return p.callbackAnswerKey(key)
	}
	return nil
}

func (p *passageView) instantChoice(i int) tea.Cmd {
	if i < 0 || i >= len(p.answer.Choices) || p.answerBusy != "" || p.answerFeedback != "" || p.answerAttempt() != nil {
		return nil
	}
	p.answerChoice, p.noteField = i, false
	return p.confirmAnswer(false)
}

func (p *passageView) answerFormOffer() api.ReviewAvailableAction {
	return api.ReviewAvailableAction{Label: p.answer.Form.Label, Scope: p.answer.Message, Forms: []api.ReviewActionForm{*p.answer.Form}}
}

func (p *passageView) callbackAnswerKey(key tea.KeyPressMsg) tea.Cmd {
	choices := p.answer.Choices
	p.answerTop = -1
	if p.answer.Form == nil && !p.noteField && key.Mod == 0 && key.Code >= '1' && key.Code <= '9' && len(choices) > 0 {
		return p.instantChoice(int(key.Code - '1'))
	}
	prior, focused := p.answerChoice, p.noteField
	switch key.String() {
	case "tab":
		if len(choices) > 0 && (p.answer.AllowsNote || p.answer.Form == nil && p.answer.AllowsText) {
			p.noteField = !p.noteField
			if p.noteField && !p.answer.AllowsNote {
				p.answerChoice = len(choices)
			}
			if !p.noteField && p.answerChoice == len(choices) {
				p.answerChoice = 0
			}
		}
	case "up", "down":
		if len(choices) != 0 {
			if key.String() == "up" {
				p.answerChoice = max(0, p.answerChoice-1)
			} else {
				last := len(choices) - 1
				if p.answer.AllowsText && p.answer.Form == nil {
					last++
				}
				p.answerChoice = min(last, p.answerChoice+1)
			}
		}
	case "enter":
		return p.confirmAnswer(false)
	default:
		if key.Text != "" && p.focusCallbackText() {
			input := p.editAnswerValue(func(f *field) fieldInput { return f.key(tea.Key(key)) })
			if input.changed {
				return p.browser.fieldEffect(p.answerEditor(), input)
			}
			p.answerChoice, p.noteField = prior, focused
		}
	}
	if p.answerChoice != prior && p.answer.AllowsAttachments {
		d := p.questionDraft()
		d.Choice = p.answerChoice
		if !p.saveQuestion(d) {
			p.answerChoice, p.noteField = prior, focused
		}
	}
	return nil
}

func (p *passageView) confirmAnswer(skip bool) tea.Cmd {
	if p.answerBusy != "" || p.answerAttempt() != nil || p.answerFeedback != "" {
		return nil
	}
	if !p.workCurrent || p.latest.Target == nil || *p.latest.Target != p.answerTarget || p.latest.Epoch != p.answerEpoch ||
		p.candidatePage() != p.answerManaged ||
		!slices.ContainsFunc(p.pageInteractions(), func(prompt api.ReviewInteraction) bool { return reflect.DeepEqual(prompt, *p.answer) }) {
		p.closeAnswer()
		p.fail("request changed · review it again")
		if p.work != nil {
			p.workNotice, p.workNoticeFailed = p.resultText()
		}
		return nil
	}
	if !p.answerManaged || p.answer.AnswerUnavailableReason != "" {
		return nil
	}
	choices := p.answer.Choices
	files := p.questionDraft().Files
	var text, note string
	switch {
	case skip:
		if !p.answer.AllowsSkip {
			return nil
		}
		if p.answerForm != nil {
			p.fail("close the form to skip")
			return nil
		}
		if len(files) != 0 {
			p.fail("remove the files to skip")
			return nil
		}
	case p.answerForm != nil:
		args, problem := p.answerForm.arguments(p.answerFormOffer())
		if problem != "" {
			p.answerForm.problem = problem
			return nil
		}
		encoded, err := json.Marshal(args)
		if err != nil || len(encoded) > api.ReviewTextLimit {
			p.answerForm.problem = "form exceeds answer limit"
			return nil
		}
		text = string(encoded)
		p.answerForm = nil
	case p.answerChoice >= 0 && p.answerChoice < len(choices):
		text = choices[p.answerChoice]
		if p.answer.AllowsNote {
			note = p.answerEditor().text()
		}
	case p.editingAnswerText():
		text = p.answerEditor().text()
	}
	if len(files) != 0 && (!p.questionAllowsFiles() || p.answerChoice >= 0 && p.answerChoice < len(choices)) {
		p.fail("select custom answer to send the files, or remove them")
		return nil
	}
	if !skip && strings.TrimSpace(text) == "" && len(files) == 0 {
		return nil
	}
	label, _, _ := strings.Cut(p.answer.Message, "\n")
	attempt := passageAnswerAttempt{
		InteractionID: p.answer.ID, RequestID: p.answer.RequestID, Label: label, WorkID: p.answer.WorkID,
		Answer: api.ReviewInteractionAnswer{ActionID: newUUID(), SessionProtocol: api.ManagedSessionProtocol,
			Target: p.answerTarget, Epoch: p.answerEpoch, Answer: text, Note: note, Interactive: p.answerTarget.Foreground.Provider == "Antigravity"},
	}
	if len(files) > 0 {
		attempt.Answer.Attachments = attachmentDescriptors(files)
		return p.stageQuestion(attempt, p.questionDraft())
	}
	return p.sendAnswer(attempt)
}

func (p *passageView) sendAnswer(attempt passageAnswerAttempt) tea.Cmd {
	if p.local.AnswerAttempts == nil {
		p.local.AnswerAttempts = make(map[string]passageAnswerAttempt)
	}
	if p.answer != nil && attempt.matches(*p.answer, p.answerTarget, p.answerEpoch) {
		prompt := *p.answer
		attempt.Prompt = &prompt
	}
	p.local.AnswerAttempts[attempt.Answer.ActionID] = attempt
	if !p.persist() {
		delete(p.local.AnswerAttempts, attempt.Answer.ActionID)
		p.answerFeedback, p.answerFailed = "answer refused · could not save the original action", true
		if attempt.Answer.ResponseMode == "message" {
			p.answerFeedback = "answer not sent · could not save the original action"
		}
		return nil
	}
	return p.requestAnswer(attempt, true)
}

func (p *passageView) editingAnswerText() bool {
	if !p.answerManaged || p.answer.AnswerUnavailableReason != "" || p.answerAttempt() != nil || p.answerFeedback != "" {
		return false
	}
	choices := len(p.answer.Choices)
	return p.noteField && p.editingChoiceNote() || p.answer.Form == nil && p.answer.AllowsText && (choices == 0 || p.noteField && p.answerChoice == choices)
}

func (p *passageView) editingChoiceNote() bool {
	return p.answerManaged && p.answer.AllowsNote && p.answerChoice >= 0 && p.answerChoice < len(p.answer.Choices)
}

func (p *passageView) cancelPending() tea.Cmd {
	page := p.latest
	if !p.candidatePage() || page.Target == nil || page.Editor == nil || page.Editor.Pending == "" || page.Editor.PendingClaimed {
		return nil
	}
	path := "/v1/sessions/" + p.ref.TmuxID + "/managed/pending/" + page.Editor.Pending
	input := api.ReviewPendingCancel{SessionProtocol: api.ManagedSessionProtocol, Target: *page.Target, Epoch: page.Epoch, EditorRevision: page.Editor.Revision}
	operation := p.browser.status.begin()
	return func() tea.Msg {
		err := p.client.Review(p.ctx, p.ref.Machine, http.MethodDelete, path, input, nil)
		return passageControlAnswer{operation, p, err}
	}
}

func (p *passageView) retryPending() tea.Cmd {
	page := p.latest
	if !p.candidatePage() || page.Target == nil || page.Editor == nil || page.Editor.Pending == "" || page.Editor.PendingClaimed || p.local.Delivery != nil {
		return nil
	}
	p.fail("check delivery " + page.Editor.Pending + " before sending again")
	return nil
}
