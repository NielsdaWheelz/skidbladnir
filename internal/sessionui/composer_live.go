package sessionui

import (
	"context"
	"net/http"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type passageComposerRead struct {
	view        *passageView
	live        *api.LiveTarget
	target      api.ReviewTarget
	epoch       string
	fence, base uint64
	page        api.ReviewPage
	err         error
}

func (p *passageView) pollComposer() tea.Cmd {
	if p.composerPolling || !p.visible() || p.blurred || !p.candidatePage() ||
		p.latest.ComposerSequence == 0 || p.latest.Conversation == nil || !p.boundWriter(p.latest) {
		return nil
	}
	p.composerPolling = true
	request := pageRequest(p.ref, "conversation", nil, "")
	request.Latest, request.ComposerOnly = true, true
	request.Conversation, request.Epoch = p.latest.Conversation, p.latest.Epoch
	result := passageComposerRead{view: p, live: p.live, target: *p.latest.Target, epoch: request.Epoch,
		fence: p.composerFence, base: p.latest.ComposerSequence}
	live, store, machine := p.live, p.visitStore, p.ref.Machine
	return func() tea.Msg {
		select {
		case <-p.ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
		ctx, cancel := context.WithTimeout(p.ctx, 300*time.Millisecond)
		defer cancel()
		if live != nil {
			result.err = p.client.ReviewScopedPage(ctx, *live, store, request, &result.page)
		} else {
			result.err = p.client.Review(ctx, machine, http.MethodPost, "/v1/review-pages", request, &result.page)
		}
		if result.err != nil && ctx.Err() != nil {
			result.err = ctx.Err()
		}
		return result
	}
}

func (p *passageView) boundWriter(page api.ReviewPage) bool {
	return page.Target != nil && api.ValidUUID(page.Epoch) && page.Session == p.ref.SessionRef() &&
		page.Target.Session == page.Session && page.Target.PaneID == p.ref.PaneID
}

func (p *passageView) acceptComposer(r passageComposerRead) tea.Cmd {
	p.composerPolling = false
	if r.live != p.live || p.latest.Target == nil || *p.latest.Target != r.target || p.latest.Epoch != r.epoch || r.fence != p.composerFence {
		return p.pollComposer()
	}
	// A missed latency budget is not evidence that the writer changed.
	if r.err == context.DeadlineExceeded {
		return p.pollComposer()
	}
	if r.err != nil || r.page.Target == nil || *r.page.Target != r.target || r.page.Epoch != r.epoch || r.page.ComposerSequence == 0 {
		if p.workCurrent && r.base == p.latest.ComposerSequence {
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
	keepEditorObservation(&r.page, previous)
	copyComposerControls(&p.latest, r.page)
	p.workCurrent, p.latestFailure = true, ""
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
	to.Awaiting = from.Awaiting
	to.PromptSuggestion, to.ResumeCompaction = from.PromptSuggestion, from.ResumeCompaction
	to.Model, to.Effort = from.Model, from.Effort
	to.AttachmentTypes, to.AttachmentLimits = from.AttachmentTypes, from.AttachmentLimits
	to.AvailableActions = composerOffers(to.AvailableActions, from.AvailableActions, func(a api.ReviewAvailableAction) bool {
		switch a.Operation {
		case "session.interrupt", "work.stop", "settings.update", "model.set", "effort.set", "feedback.upload":
			return true
		}
		return false
	})
	to.Capabilities = composerOffers(to.Capabilities, from.Capabilities, func(cap string) bool {
		switch cap {
		case api.ReviewAttachmentsCapability, api.ReviewFeedbackCapability, api.ReviewFeedbackLogsCapability, api.RequestsCapability:
			return true
		}
		return false
	})
}

// Only replace the live offers. The archive page also owns host action rows.
func composerOffers[T any](old, current []T, live func(T) bool) []T {
	out := slices.DeleteFunc(slices.Clone(old), live)
	for _, offer := range current {
		if live(offer) {
			out = append(out, offer)
		}
	}
	return out
}

func keepEditorObservation(next *api.ReviewPage, previous api.ReviewPage) {
	if next.Target != nil && previous.Target != nil && *next.Target == *previous.Target &&
		next.Epoch == previous.Epoch && editorObservedAfter(previous.Editor, next.Editor, next.Epoch) {
		next.Editor, next.EditorRevision = previous.Editor, previous.EditorRevision
	}
}

func editorObservedAfter(current, received *api.ReviewEditor, epoch string) bool {
	return current != nil && current.Observation.Epoch == epoch && current.Observation.Sequence != 0 &&
		(received == nil || received.Observation.Epoch == epoch && current.Observation.Sequence > received.Observation.Sequence)
}
