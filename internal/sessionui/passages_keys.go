package sessionui

import tea "charm.land/bubbletea/v2"

const (
	attachmentChord = "ctrl+o"
	compactChord    = "ctrl+t"
	withdrawChord   = "ctrl+x"
	selectionsChord = "ctrl+p"
	imagePasteChord = "ctrl+v"
)

func (p *passageView) cancelComposer() tea.Cmd {
	p.sendAfterEdit = nil
	if p.note || p.child != nil || p.activeComposer().segments == &p.local.FollowUp {
		if p.focus == passageEditor && (p.child == nil || p.child.field == childQuestion && !p.child.preview) {
			segments, _ := p.editorText()
			if len(*segments) != 0 {
				return p.clearComposer()
			}
		}
		if p.child != nil {
			p.receipt("not closed · child draft remains")
			return nil
		}
		if p.note {
			if len(p.local.NoteAttachments) != 0 {
				p.receipt("not closed · files remain")
				return nil
			}
			p.note = false
			return nil
		}
	}
	if p.latest.CurrentRoot != "" {
		return p.stopTurn()
	}
	if len(p.local.Draft) != 0 || len(p.local.MainThreads) != 0 {
		return p.requestCancelStash()
	}
	if !p.unsettledAction() && p.browser.status.pressCancel(p.browser.statusSurface(), "ctrl+c again detaches") {
		return p.detach()
	}
	return nil
}
