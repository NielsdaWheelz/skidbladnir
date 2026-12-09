package sessionui

import "github.com/NielsdaWheelz/skidbladnir/internal/api"

type compactionAnswer struct {
	item         string
	keep, chosen bool
}

func (p *passageView) returnCompaction(command draftCommand) (api.ReviewThreadRef, *api.ReviewResumeCompaction) {
	if p.browser == nil || p.child != nil || !p.workCurrent || p.freshArm().id != "" ||
		command == commandCompact || command == commandGoal || p.latest.CurrentRoot != "" ||
		p.latest.EnvironmentID == "" || p.latest.Conversation == nil || p.latest.ResumeCompaction == nil {
		return api.ReviewThreadRef{}, nil
	}
	return api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread}, p.latest.ResumeCompaction
}

func (p *passageView) keepsHistory(thread api.ReviewThreadRef, item string) bool {
	answer := p.browser.compactionAnswers[thread]
	return answer.item == item && answer.keep
}

func (p *passageView) observeCompaction(previous *api.ReviewResumeCompaction) {
	offer := p.latest.ResumeCompaction
	if p.browser == nil || !p.workCurrent || offer == nil || previous != nil && previous.Item == offer.Item ||
		p.latest.EnvironmentID == "" || p.latest.Conversation == nil {
		return
	}
	thread := api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread}
	if answer := p.browser.compactionAnswers[thread]; answer.item == offer.Item && answer.chosen {
		return
	}
	begun := len(p.local.Draft)+len(p.local.FollowUp)+len(p.local.Note)+len(p.local.MainAttachments)+len(p.local.NoteAttachments) != 0 ||
		p.historyCycle != nil && len(p.historyCycle.draft) != 0
	if editor := p.latest.Editor; editor != nil {
		begun = begun || len(editor.Segments)+len(editor.RestoredFiles) != 0
	}
	p.recordCompaction(thread, compactionAnswer{item: offer.Item, keep: begun})
}

func (p *passageView) answerCompaction(keep bool) {
	thread := api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread}
	p.recordCompaction(thread, compactionAnswer{item: p.latest.ResumeCompaction.Item, keep: keep, chosen: true})
}

func (p *passageView) recordCompaction(thread api.ReviewThreadRef, answer compactionAnswer) {
	if p.browser.compactionAnswers == nil {
		p.browser.compactionAnswers = make(map[api.ReviewThreadRef]compactionAnswer)
	}
	p.browser.compactionAnswers[thread] = answer
}
