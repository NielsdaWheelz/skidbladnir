package sessionui

import (
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (p *passageView) plainComposerText() string {
	words, _ := p.editorText()
	if len(*p.composerAttachments(p.note)) != 0 || len(*p.threadReferences(p.note)) != 0 {
		return ""
	}
	var text strings.Builder
	for _, segment := range *words {
		if segment.Text == nil {
			return ""
		}
		text.WriteString(*segment.Text)
	}
	return text.String()
}

func (p *passageView) explicitCompactCommand() bool {
	return api.IsCompactCommand(p.plainComposerText())
}

func (p *passageView) returnCompaction() (api.ReviewThreadRef, *api.ReviewResumeCompaction) {
	if p.browser == nil || p.child != nil || !p.workCurrent || p.freshArm().id != "" ||
		p.latest.EnvironmentID == "" || p.latest.Conversation == nil || p.latest.ResumeCompaction == nil {
		return api.ReviewThreadRef{}, nil
	}
	if plain := p.plainComposerText(); api.IsCompactCommand(plain) || api.IsGoalCommand(plain) {
		return api.ReviewThreadRef{}, nil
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
		p.receipt("next send compacts this conversation first")
	} else {
		p.browser.keepFullHistory[thread] = true
		p.receipt("next send keeps the full history")
	}
}
