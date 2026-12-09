package sessionui

import (
	"context"
	"net/http"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type passageComposerRead struct {
	view        *passageView
	target      api.ReviewTarget
	epoch       string
	fence, base uint64
	page        api.ReviewPage
	err         error
}

func (p *passageView) pollComposer() tea.Cmd {
	if p.composerPolling || !p.visible() || p.blurred || !p.candidatePage() ||
		p.latest.Target == nil || p.latest.Conversation == nil || !api.ValidUUID(p.latest.Epoch) {
		return nil
	}
	p.composerPolling = true
	request := pageRequest(p.ref, "conversation", nil, "")
	request.Latest, request.ComposerOnly = true, true
	request.Conversation, request.Epoch = p.latest.Conversation, p.latest.Epoch
	result := passageComposerRead{view: p, target: *p.latest.Target, epoch: request.Epoch,
		fence: p.composerFence, base: p.latest.ComposerSequence}
	live, machine := p.live, p.ref.Machine
	return func() tea.Msg {
		select {
		case <-p.ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
		ctx, cancel := context.WithTimeout(p.ctx, 300*time.Millisecond)
		defer cancel()
		if live != nil {
			result.err = p.client.ReviewLivePage(ctx, *live, request, &result.page)
		} else {
			result.err = p.client.Review(ctx, machine, http.MethodPost, "/v1/review-pages", request, &result.page)
		}
		return result
	}
}

func (p *passageView) acceptComposer(r passageComposerRead) tea.Cmd {
	p.composerPolling = false
	if r.view != p || p.latest.Target == nil || *p.latest.Target != r.target || p.latest.Epoch != r.epoch || r.fence != p.composerFence {
		return p.pollComposer()
	}
	if r.err != nil || r.page.Target == nil || *r.page.Target != r.target || r.page.Epoch != r.epoch || r.page.ComposerSequence == 0 {
		if r.base == p.latest.ComposerSequence {
			p.workCurrent = false
			p.composerFence++
		}
		return p.pollComposer()
	}
	if r.page.ComposerSequence <= p.latest.ComposerSequence {
		return p.pollComposer()
	}
	previous := p.latest
	previousOffer := previous.ResumeCompaction
	if !p.workCurrent {
		previousOffer = nil
	}
	keepEditorRevision(&r.page, previous)
	copyComposerControls(&p.latest, r.page)
	p.workCurrent = true
	if p.visible() && previous.Activity == "working" && p.latest.Activity != "" && p.latest.Activity != "working" {
		p.browser.side.owe()
	}
	p.pruneQuestions()
	p.observeEditor(p.latest.Editor)
	p.observeCompaction(previousOffer)
	p.observeWriter(previous)
	return tea.Batch(p.pollComposer(), p.flushEditor())
}

// Archive replies may arrive after a later controls sample. They can still
// advance the transcript, but never move the controls back in time.
func copyComposerControls(to *api.ReviewPage, from api.ReviewPage) {
	to.ComposerSequence = from.ComposerSequence
	to.CurrentRoot, to.Activity = from.CurrentRoot, from.Activity
	to.Modes, to.UnavailableModes = from.Modes, from.UnavailableModes
	to.Editor, to.EditorRevision = from.Editor, from.EditorRevision
	to.Interaction, to.PendingInteractions = from.Interaction, from.PendingInteractions
	to.PromptSuggestion, to.ResumeCompaction = from.PromptSuggestion, from.ResumeCompaction
}

func keepEditorRevision(next *api.ReviewPage, previous api.ReviewPage) {
	if next.Editor != nil && previous.Editor != nil && next.Epoch == previous.Epoch && next.Editor.Revision < previous.Editor.Revision {
		next.Editor, next.EditorRevision = previous.Editor, previous.EditorRevision
	}
}
