package sessionui

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageControlAnswer struct {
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

type passageAnswerAttempt struct {
	Status        string                      `json:"status,omitempty"`
	InteractionID string                      `json:"interactionId"`
	RequestID     string                      `json:"requestId,omitempty"`
	Label         string                      `json:"label,omitempty"`
	WorkID        string                      `json:"workId,omitempty"`
	Answer        api.ReviewInteractionAnswer `json:"answer"`
	Recorded      bool                        `json:"recorded,omitempty"`
}

type passageAnswerResult struct {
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
	prompts := slices.Clone(p.pageInteractions())
	for _, id := range slices.Sorted(maps.Keys(p.local.AnswerAttempts)) {
		attempt := p.local.AnswerAttempts[id]
		if p.latest.Target != nil && sameAnswerConversation(attempt.Answer.Target, *p.latest.Target) &&
			!slices.ContainsFunc(prompts, func(prompt api.ReviewInteraction) bool { return prompt.ID == attempt.InteractionID }) {
			prompt := api.ReviewInteraction{ID: attempt.InteractionID, WorkID: attempt.WorkID, Message: attempt.Label, ResponseMode: attempt.Answer.ResponseMode}
			if prompt.ResponseMode == "message" {
				for _, block := range p.latest.Blocks {
					if q := block.MessageQuestion; q != nil && q.ID == prompt.ID {
						prompt = *q
						break
					}
				}
			}
			prompts = append(prompts, prompt)
		}
	}
	return prompts
}

func (p *passageView) selectAnswer(prompt api.ReviewInteraction) {
	p.answer = &prompt
	p.answerTop = -1
	p.noteField = false
	p.answerForm = nil
	p.answerTarget, p.answerEpoch = *p.latest.Target, p.latest.Epoch
	p.answerManaged = p.candidatePage()
	if prompt.ResponseMode == "message" {
		p.answerManaged = p.currentMessageQuestion()
	}
	draft := p.questionDraft()
	p.answerField = min(max(0, draft.Field), max(0, len(prompt.Fields)-1))
	p.answerText, p.answerChoice, p.answerFeedback = draft.Text, draft.Choice, ""
	if p.answerChoice < 0 && len(prompt.Choices) > 0 {
		p.answerChoice = 0
	}
	p.notice = ""
}

func (p *passageView) showInteraction(work string) {
	if !p.workCurrent || p.latest.Target == nil || p.latest.Epoch == "" {
		return
	}
	if work == "" && p.focus == passageConversation {
		if block := p.selectedLiveBlock(); block != nil && block.MessageQuestion != nil {
			question := *block.MessageQuestion
			for _, offer := range p.latest.PendingInteractions {
				if offer.ID == question.ID && offer.ResponseMode == "message" {
					question = offer
					break
				}
			}
			p.selectAnswer(question)
			return
		}
	}
	if work == "" {
		for _, q := range p.pageInteractions() {
			if q.ResponseMode != "message" {
				p.selectAnswer(q)
				return
			}
		}
	}
	for _, prompt := range p.answerPanels() {
		if work == "" || prompt.WorkID == work {
			p.selectAnswer(prompt)
			return
		}
	}
}

func (p *passageView) answerAttempt() *passageAnswerAttempt {
	if p.answer != nil {
		if attempt, ok := p.local.AnswerAttempts[p.answer.ID]; ok && sameAnswerConversation(attempt.Answer.Target, p.answerTarget) {
			return &attempt
		}
	}
	return nil
}

func (p *passageView) checkAnswer(attempt *passageAnswerAttempt) tea.Cmd {
	if attempt == nil || p.answerBusy != "" {
		return nil
	}
	if attempt.Answer.ResponseMode != "message" && (!p.workCurrent || !p.candidatePage() ||
		p.latest.Target == nil || !sameAnswerConversation(attempt.Answer.Target, *p.latest.Target)) {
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
		// The live actor may have reopened the same conversation. The receipt still
		// matches the original epoch, action, interaction, choice and note.
		if body.ResponseMode == "message" {
			body.ReceiptOnly = true
			body.Fields, body.Mode, body.Decision = nil, "", ""
		} else {
			body.Target = *p.latest.Target
		}
	}
	path := "/v1/sessions/" + body.Target.Session.TmuxID + "/managed/interactions/" + attempt.InteractionID + "/answer"
	return func() tea.Msg {
		var receipt api.ReviewInteractionReceipt
		err := p.client.Review(p.ctx, body.Target.Session.Machine, method, path, body, &receipt)
		return passageAnswerResult{p, attempt, receipt, submit, err}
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
	if resolved {
		delete(p.local.AnswerAttempts, attempt.InteractionID)
	} else {
		p.local.AnswerAttempts[attempt.InteractionID] = attempt
	}
	if !p.persist() && resolved {
		p.local.AnswerAttempts[attempt.InteractionID] = attempt
		p.notice = "could not save answer receipt"
	}
	if p.answer != nil && p.answer.ID == attempt.InteractionID && sameAnswerConversation(attempt.Answer.Target, p.answerTarget) {
		p.answerFeedback = notice
		// The receipt can arrive before the original card's saved answers.
		if resolved && questionQueueChanged(receipt.State) && receipt.WinnerActionID == attempt.Answer.ActionID {
			p.answer.Answers = attempt.Answer.Fields
		}
	}
}

func (p *passageView) answerKey(key tea.KeyPressMsg) tea.Cmd {
	prompt := p.answer
	before, choice := p.answerText, p.answerChoice
	defer func() {
		if p.answer == prompt && prompt.ResponseMode != "message" && p.answer.AllowsAttachments && p.answerAttempt() == nil && (choice != p.answerChoice || before != p.answerText) {
			d := p.questionDraft()
			d.Text, d.Choice = p.answerText, p.answerChoice
			if !p.saveQuestion(d) {
				p.answerText, p.answerChoice = before, choice
			}
		}
	}()
	if p.answerForm != nil {
		switch key.String() {
		case "esc":
			p.answerForm = nil
			return nil
		case "enter":
			return p.callbackAnswerKey(key)
		case "ctrl+n", "alt+i":
			p.answerForm = nil
		default:
			p.answerForm.edit(p.answerFormOffer(), key)
			return nil
		}
	}
	if key.String() == "f" && prompt.Form != nil && p.answerManaged && prompt.AnswerUnavailableReason == "" &&
		p.answerAttempt() == nil && p.answerFeedback == "" && p.answerBusy == "" {
		if offer := p.answerFormOffer(); actionFormSupported(offer) {
			p.answerForm = &passageActionForm{values: make(map[string]string)}
			for _, field := range prompt.Form.Fields {
				if len(field.Default) == 0 {
					continue
				}
				value := string(field.Default)
				if field.Kind == "text" || field.Kind == "choice" {
					if json.Unmarshal(field.Default, &value) != nil {
						continue
					}
				}
				p.answerForm.values[field.Key] = value
			}
			if len(prompt.Form.Fields) > 0 {
				p.answerForm.caret = len(p.answerForm.values[prompt.Form.Fields[0].Key])
			}
		}
		return nil
	}
	switch key.String() {
	case "ctrl+v":
		p.plainPaste = true
		p.notice = "next paste stays inline"
	case "alt+f":
		if p.questionAllowsFiles() && p.answerBusy == "" {
			picker := &passageAttachmentPicker{question: p.answer, choices: []string{"attach"}, imageReader: viewerImageReader()}
			if picker.imageReader != "" {
				picker.choices = append(picker.choices, "clipboard")
			}
			p.offerWindowCapture(picker)
			p.attachmentPicker = picker
			p.notice = ""
		}
	case "alt+i":
		p.answer = nil
		p.answerText, p.answerFeedback = "", ""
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
		p.insertAnswerText(key.Text)
	case "ctrl+n":
		prompts := p.answerPanels()
		if n := len(prompts); n != 0 && p.latest.Target != nil && *p.latest.Target == p.answerTarget && p.latest.Epoch == p.answerEpoch {
			i := slices.IndexFunc(prompts, func(prompt api.ReviewInteraction) bool { return prompt.ID == p.answer.ID })
			p.selectAnswer(prompts[(i+1)%n])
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
	p.answerChoice, p.answerText, p.noteField = i, "", false
	return p.callbackAnswerKey(tea.KeyPressMsg{Code: tea.KeyEnter})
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
	case "up":
		if len(choices) != 0 {
			next := max(0, p.answerChoice-1)
			if next != p.answerChoice {
				p.answerText, p.answerChoice = "", next
			}
		}
	case "down":
		if len(choices) != 0 {
			last := len(choices) - 1
			if p.answer.AllowsText && p.answer.Form == nil {
				last++
			}
			next := min(last, p.answerChoice+1)
			if next != p.answerChoice {
				p.answerText, p.answerChoice = "", next
			}
		}
	case "backspace":
		if p.editingAnswerText() {
			p.answerText = p.answerText[:prevByte(p.answerText, len(p.answerText))]
		}
	case "enter", "alt+s":
		if p.answerBusy != "" || p.answerAttempt() != nil || p.answerFeedback != "" {
			return nil
		}
		if !p.workCurrent || p.latest.Target == nil || *p.latest.Target != p.answerTarget || p.latest.Epoch != p.answerEpoch ||
			p.candidatePage() != p.answerManaged ||
			!slices.ContainsFunc(p.pageInteractions(), func(prompt api.ReviewInteraction) bool { return reflect.DeepEqual(prompt, *p.answer) }) {
			p.answer = nil
			p.notice = "request changed · review it again"
			if p.work != nil {
				p.workNotice = p.notice
			}
			return nil
		}
		if !p.answerManaged || p.answer.AnswerUnavailableReason != "" {
			return nil
		}
		var text, note string
		if key.String() == "alt+s" {
			if !p.answer.AllowsSkip {
				return nil
			}
		} else if p.answerForm != nil {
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
		} else if p.answerChoice >= 0 && p.answerChoice < len(choices) {
			text = choices[p.answerChoice]
			if p.answer.AllowsNote {
				note = p.answerText
			}
		} else if p.editingAnswerText() {
			text = p.answerText
		}
		files := p.questionDraft().Files
		if len(files) != 0 && (key.String() == "alt+s" || !p.questionAllowsFiles() || p.answerChoice >= 0 && p.answerChoice < len(choices)) {
			p.notice = "select custom answer to send the files, or remove them"
			return nil
		}
		if key.String() == "enter" && strings.TrimSpace(text) == "" && len(files) == 0 {
			return nil
		}
		label, _, _ := strings.Cut(p.answer.Message, "\n")
		attempt := passageAnswerAttempt{
			InteractionID: p.answer.ID, RequestID: p.answer.RequestID, Label: label, WorkID: p.answer.WorkID,
			Answer: api.ReviewInteractionAnswer{ActionID: newUUID(), SessionProtocol: api.ManagedSessionProtocol,
				Target: p.answerTarget, Epoch: p.answerEpoch, Answer: text, Note: note},
		}
		if len(files) > 0 {
			for _, file := range files {
				attempt.Answer.Attachments = append(attempt.Answer.Attachments, file.Descriptor)
			}
			return p.stageQuestion(attempt, p.questionDraft())
		}
		return p.sendAnswer(attempt)
	default:
		p.insertAnswerText(key.Text)
	}
	return nil
}

func (p *passageView) sendAnswer(attempt passageAnswerAttempt) tea.Cmd {
	if p.local.AnswerAttempts == nil {
		p.local.AnswerAttempts = make(map[string]passageAnswerAttempt)
	}
	p.local.AnswerAttempts[attempt.InteractionID] = attempt
	if !p.persist() {
		delete(p.local.AnswerAttempts, attempt.InteractionID)
		p.answerFeedback = "answer refused · could not save the original action"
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

func (p *passageView) insertAnswerText(text string) {
	if text == "" {
		return
	}
	if !p.noteField && len(p.answer.Choices) > 0 {
		if p.answer.AllowsNote {
			p.noteField = true
		} else if p.answer.Form == nil && p.answer.AllowsText {
			p.noteField = true
			p.answerChoice = len(p.answer.Choices)
		}
	}
	limit := api.ReviewTextLimit
	if p.editingChoiceNote() {
		limit -= len(p.answer.Choices[p.answerChoice])
	}
	if p.editingAnswerText() && len(p.answerText)+len(text) <= limit && !strings.ContainsRune(text, 0) {
		p.answerText += text
	}
}

func (p *passageView) cancelPending() tea.Cmd {
	page := p.latest
	if !p.candidatePage() || page.Target == nil || page.Editor == nil || page.Editor.Pending == "" || page.Editor.PendingClaimed {
		return nil
	}
	path := "/v1/sessions/" + p.ref.TmuxID + "/managed/pending/" + page.Editor.Pending
	input := api.ReviewPendingCancel{SessionProtocol: api.ManagedSessionProtocol, Target: *page.Target, Epoch: page.Epoch, EditorRevision: page.Editor.Revision}
	return func() tea.Msg {
		err := p.client.Review(p.ctx, p.ref.Machine, http.MethodDelete, path, input, nil)
		return passageControlAnswer{p, err}
	}
}

func (p *passageView) retryPending() tea.Cmd {
	page := p.latest
	if !p.candidatePage() || page.Target == nil || page.Editor == nil || page.Editor.Pending == "" || page.Editor.PendingClaimed || p.local.Delivery != nil {
		return nil
	}
	p.notice = "check delivery " + page.Editor.Pending + " before sending again"
	return nil
}
