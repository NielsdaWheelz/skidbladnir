package sessionui

import (
	"net/http"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageControlAnswer struct {
	view *passageView
	err  error
}

func (p *passageView) interrupt() tea.Cmd {
	target := p.ref
	return func() tea.Msg {
		result := p.client.Execute(p.ctx, fleetclient.Request{Operation: "stop", Ref: target})
		if !result.OK {
			return passageControlAnswer{p, result.Error}
		}
		return passageControlAnswer{view: p}
	}
}

func (p *passageView) showInteraction() {
	current := p.latest.Interaction
	if current == nil || p.latest.Target == nil || p.latest.Epoch == "" {
		return
	}
	p.answer = current
	p.answerTarget, p.answerEpoch = *p.latest.Target, p.latest.Epoch
	p.answerText = ""
}

func (p *passageView) answerKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "esc":
		p.answer = nil
	case "backspace":
		p.answerText = p.answerText[:prevByte(p.answerText, len(p.answerText))]
	case "enter":
		if p.answerText == "" {
			return nil
		}
		path := "/v1/sessions/" + p.ref.TmuxID + "/managed/interactions/" + p.answer.ID + "/answer"
		answer := api.ReviewInteractionAnswer{Target: p.answerTarget, Epoch: p.answerEpoch, Answer: p.answerText}
		p.answer = nil
		return func() tea.Msg {
			err := p.client.Review(p.ctx, p.ref.Machine, http.MethodPut, path, answer, nil)
			return passageControlAnswer{p, err}
		}
	default:
		if key.Text != "" {
			p.answerText += key.Text
		}
	}
	return nil
}

func (p *passageView) cancelPending() tea.Cmd {
	page := p.latest
	if page.Target == nil || page.Editor == nil || page.Editor.Pending == "" || page.Editor.PendingClaimed {
		return nil
	}
	path := "/v1/sessions/" + p.ref.TmuxID + "/managed/pending/" + page.Editor.Pending
	input := api.ReviewPendingCancel{Target: *page.Target, Epoch: page.Epoch, EditorRevision: page.Editor.Revision}
	return func() tea.Msg {
		err := p.client.Review(p.ctx, p.ref.Machine, http.MethodDelete, path, input, nil)
		return passageControlAnswer{p, err}
	}
}

func (p *passageView) retryPending() tea.Cmd {
	page := p.latest
	if page.Target == nil || page.Editor == nil || page.Editor.Pending == "" || page.Editor.PendingClaimed || p.local.Delivery != nil {
		return nil
	}
	editor, target := page.Editor, *page.Target
	request := &api.ReviewDeliveryRequest{Target: target, Session: &target.Session, Scope: "main", Epoch: page.Epoch,
		Mode: editor.PendingMode, ObservedRoot: editor.PendingRoot, EditorRevision: editor.Revision}
	p.local.Delivery, p.local.DeliveryID = request, editor.Pending
	if !p.persist() {
		p.local.Delivery, p.local.DeliveryID = nil, ""
		return nil
	}
	return p.callDelivery(http.MethodPut, p.local.DeliveryID, request)
}
