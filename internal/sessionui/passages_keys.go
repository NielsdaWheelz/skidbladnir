package sessionui

import tea "charm.land/bubbletea/v2"

const (
	attachmentChord = "ctrl+o"
	compactChord    = "ctrl+t"
	withdrawChord   = "ctrl+x"
	imagePasteChord = "ctrl+v"
)

func (p *passageView) cancelComposer() tea.Cmd {
	p.sendAfterEdit = nil
	if child := p.child; child != nil {
		if p.focus == passageEditor && child.editable() && len(child.Segments) != 0 {
			return p.clearComposer()
		}
		p.receipt("esc closes")
		return nil
	}
	if p.note {
		if p.focus == passageEditor && len(p.local.Note) != 0 {
			return p.clearComposer()
		}
		if len(p.local.NoteAttachments) != 0 {
			p.receipt("not closed · files remain")
			return nil
		}
		p.note = false
		return nil
	}
	if offer, ok := p.stopOffer(); ok {
		return p.stopCurrentOffer(offer)
	}
	if p.latest.CurrentRoot != "" {
		if offer, ok := p.stopOffer(); ok {
			return p.stopCurrentOffer(offer)
		}
		return nil
	}
	if p.activeComposer().segments == &p.local.FollowUp {
		if p.focus == passageEditor && len(p.local.FollowUp) != 0 {
			return p.clearComposer()
		}
		if len(p.local.FollowAttachments) != 0 {
			p.receipt("esc closes")
			return nil
		}
	}
	if len(p.local.Draft) != 0 || len(p.local.MainThreads) != 0 {
		return p.requestCancelStash()
	}
	if !p.unsettledAction() && p.browser.status.pressCancel(p.browser.statusSurface(), "ctrl+c again detaches") {
		return p.detach()
	}
	return nil
}
