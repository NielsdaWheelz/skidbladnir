package sessionui

import (
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (p *passageView) returnCompaction() (api.ReviewThreadRef, *api.ReviewResumeCompaction) {
	if p.browser == nil || p.child != nil || !p.workCurrent || p.freshArm().id != "" ||
		p.latest.EnvironmentID == "" || p.latest.Conversation == nil || p.latest.ResumeCompaction == nil {
		return api.ReviewThreadRef{}, nil
	}
	if words, _ := p.editorText(); len(*words) != 0 && (*words)[0].Text != nil {
		first := strings.Fields(*(*words)[0].Text)
		if len(first) > 0 && strings.EqualFold(first[0], "/compact") {
			return api.ReviewThreadRef{}, nil
		}
	}
	return api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread}, p.latest.ResumeCompaction
}

func (p *passageView) compactBeforeSend() string {
	thread, offer := p.returnCompaction()
	if offer != nil && !p.browser.keepFullHistory[thread] {
		return offer.Item
	}
	return ""
}

func (p *passageView) toggleKeepHistory() {
	thread, offer := p.returnCompaction()
	if offer == nil || p.sending || p.local.Delivery != nil {
		return
	}
	if p.browser.keepFullHistory == nil {
		p.browser.keepFullHistory = make(map[api.ReviewThreadRef]bool)
	}
	if p.browser.keepFullHistory[thread] {
		delete(p.browser.keepFullHistory, thread)
		p.notice = "next send compacts this conversation first"
	} else {
		p.browser.keepFullHistory[thread] = true
		p.notice = "next send keeps the full history"
	}
}
