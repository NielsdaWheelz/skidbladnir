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
	// Another view can advance the shared answer before this view refreshes.
	// A different item cannot authorize compaction of the draft on this page.
	return answer.item != item || answer.keep || !answer.chosen && p.keepOnCompactionAppearance
}

func (p *passageView) observeCompaction(previous *api.ReviewResumeCompaction) {
	offer := p.latest.ResumeCompaction
	if p.browser == nil || !p.workCurrent || offer == nil || previous != nil && previous.Item == offer.Item ||
		p.latest.EnvironmentID == "" || p.latest.Conversation == nil {
		return
	}
	thread := api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread}
	begun := len(p.local.Draft)+len(p.local.FollowUp)+len(p.local.Note)+len(p.local.MainAttachments)+len(p.local.NoteAttachments) != 0 ||
		p.local.Edit != nil && len(p.local.Edit.Files) != 0 ||
		p.historyCycle != nil && len(p.historyCycle.draft) != 0
	if editor := p.latest.Editor; editor != nil {
		begun = begun || len(editor.Segments)+len(editor.RestoredFiles) != 0
	}
	p.keepOnCompactionAppearance = begun
	answer := p.browser.compactionAnswers[thread]
	if answer.item != offer.Item || !answer.chosen && !answer.keep && begun {
		p.recordCompaction(thread, compactionAnswer{item: offer.Item, keep: begun})
	}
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
