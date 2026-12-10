package sessionui

import (
	"net/http"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type passageControlAnswer struct {
	statusOperation
	view *passageView
	err  error
}

type passageAnswerAttempt struct {
	QuestionID string                    `json:"questionId"`
	Status     api.MessageQuestionState  `json:"status,omitempty"`
	Answer     api.MessageQuestionAnswer `json:"answer"`
}

type passageAnswerResult struct {
	view    *passageView
	attempt passageAnswerAttempt
	receipt api.MessageQuestionReceipt
	err     error
}

func sameAnswerConversation(original, current api.ReviewTarget) bool {
	return original.Thread != "" && original.Session == current.Session && original.PaneID == current.PaneID &&
		original.Thread == current.Thread && original.Account == current.Account && original.Profile == current.Profile &&
		original.Foreground.Provider == current.Foreground.Provider
}

func (p *passageView) focusMessageQuestion(prompt api.MessageQuestion, target api.ReviewTarget, epoch string) {
	p.browser.selectField(nil)
	p.answer, p.answerTarget, p.answerEpoch = &prompt, target, epoch
	draft := p.questionDraft()
	p.answerTop, p.answerField = -1, min(max(0, draft.Field), max(0, len(draft.Fields)-1))
	p.answerEditors = make([]field, len(draft.Fields))
	for i, value := range draft.Fields {
		p.answerEditors[i] = newField(value.Text, textedit.Lines, validAnswerText)
	}
	p.answerFeedback, p.answerFailed = "", false
}

func (p *passageView) answerAttempt() *passageAnswerAttempt {
	if p.answer == nil {
		return nil
	}
	for _, attempt := range p.local.MessageAnswers {
		if attempt.QuestionID == p.answer.ID && sameAnswerConversation(attempt.Answer.Target, p.answerTarget) {
			return &attempt
		}
	}
	return nil
}

func (p *passageView) sendAnswer(attempt passageAnswerAttempt) tea.Cmd {
	if p.local.MessageAnswers == nil {
		p.local.MessageAnswers = make(map[string]passageAnswerAttempt)
	}
	id := attempt.Answer.ActionID
	p.local.MessageAnswers[id] = attempt
	if !p.persist() {
		delete(p.local.MessageAnswers, id)
		return nil
	}
	return p.requestAnswer(attempt, true)
}

func (p *passageView) requestAnswer(attempt passageAnswerAttempt, submit bool) tea.Cmd {
	if p.answerBusy != "" {
		return nil
	}
	a := attempt.Answer
	p.answerBusy = a.ActionID
	method, body := http.MethodPut, any(a)
	if !submit {
		method, body = http.MethodPost, api.MessageQuestionObserve{
			ActionID: a.ActionID, SessionProtocol: api.ManagedSessionProtocol, Target: a.Target, Epoch: a.Epoch,
		}
	}
	path := strings.NewReplacer("{session}", a.Target.Thread, "{id}", attempt.QuestionID).Replace(api.MessageQuestionAnswerPath)
	return func() tea.Msg {
		var receipt api.MessageQuestionReceipt
		err := p.client.Review(p.ctx, a.Target.Session.Machine, method, path, body, &receipt)
		return passageAnswerResult{p, attempt, receipt, err}
	}
}

func (p *passageView) settleAnswer(result passageAnswerResult) {
	a := result.attempt
	id := a.Answer.ActionID
	if p.answerBusy != id {
		return
	}
	p.answerBusy = ""
	receipt := result.receipt
	notice := "reply lost · r check"
	failed := true
	if result.err == nil && receipt.Valid() && receipt.QuestionID == a.QuestionID && receipt.ActionID == id && receipt.Epoch == a.Answer.Epoch {
		a.Status = receipt.State
		notice = messageQuestionStatus(string(receipt.State))
		failed = receipt.State == api.MessageQuestionRefused || receipt.State == api.MessageQuestionUnknown
		switch receipt.State {
		case api.MessageQuestionClaimed, api.MessageQuestionQueued, api.MessageQuestionUnknown:
			p.local.MessageAnswers[id] = a
		default:
			delete(p.local.MessageAnswers, id)
		}
		if receipt.Reason != "" {
			notice += " · " + receipt.Reason
		}
	}
	if !p.persist() {
		p.local.MessageAnswers[id] = a
	}
	if p.answer != nil && p.answer.ID == a.QuestionID && sameAnswerConversation(p.answerTarget, a.Answer.Target) {
		p.answerFeedback, p.answerFailed = notice, failed
	}
}

func (p *passageView) answerKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "ctrl+c":
		p.cancelAnswer()
		return nil
	case "esc":
		if p.messageQuestionWritable() && p.questionDraft().Fields[p.answerField].Choice == -1 && p.answerEditor().collapse() {
			p.browser.selectField(nil)
			return nil
		}
		p.closeAnswer()
		return nil
	case "r":
		if attempt := p.answerAttempt(); attempt != nil {
			return p.requestAnswer(*attempt, false)
		}
	case imagePasteChord, attachmentChord:
		if problem := p.answerFileProblem(); problem != "" {
			p.fail(problem)
			return nil
		}
		if key.String() == imagePasteChord {
			return p.pasteClipboardImage()
		}
		p.openMessageQuestionFiles()
		return nil
	case "pgup":
		p.answerTop = max(0, p.answerTop-max(1, p.height/2-1))
		return nil
	case "pgdown":
		p.answerTop += max(1, (p.height-8)/2)
		return nil
	}
	return p.messageQuestionKey(key)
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
