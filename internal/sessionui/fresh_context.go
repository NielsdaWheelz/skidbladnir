package sessionui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// An arm belongs to this browser and app thread. Its id prevents a late
// delivery receipt from consuming a new arm made in another pane.
type freshContextArm struct {
	thread api.ReviewThreadRef
	id     string
}

type freshThreadState struct {
	id           string
	recalledFrom string
}

func (p *passageView) freshArm() freshContextArm {
	if p.browser == nil || p.note || p.latest.EnvironmentID == "" || p.latest.Conversation == nil {
		return freshContextArm{}
	}
	thread := api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread}
	return freshContextArm{thread, p.browser.freshContexts[thread].id}
}

func (p *passageView) armFresh(recalledFrom string) {
	arm := p.freshArm()
	if arm.thread.ThreadID == "" {
		return
	}
	if p.browser.freshContexts == nil {
		p.browser.freshContexts = make(map[api.ReviewThreadRef]freshThreadState)
	}
	state := p.browser.freshContexts[arm.thread]
	if recalledFrom != "" {
		if state.recalledFrom == recalledFrom {
			return
		}
		state.recalledFrom = recalledFrom
	}
	if state.id == "" || recalledFrom == "" {
		state.id = newUUID()
	}
	p.browser.freshContexts[arm.thread] = state
}

func (p *passageView) disarmFresh(arm freshContextArm) {
	if arm.id == "" || p.browser == nil {
		return
	}
	state := p.browser.freshContexts[arm.thread]
	if state.id != arm.id {
		return
	}
	if state.recalledFrom == "" {
		delete(p.browser.freshContexts, arm.thread)
	} else {
		state.id = ""
		p.browser.freshContexts[arm.thread] = state
	}
}

func (p *passageView) clearCommand(words []api.ReviewSegment) bool {
	return !p.note && len(words) == 1 && words[0].Text != nil && words[0].Citation == nil &&
		strings.EqualFold(strings.TrimSpace(*words[0].Text), "/clear") && len(p.local.MainAttachments) == 0 &&
		len(matchingThreadReferences(words, p.local.MainThreads)) == 0
}

func (p *passageView) clearForNextMessage(words []api.ReviewSegment) tea.Cmd {
	if p.freshArm().thread.ThreadID == "" || !slices.Contains(p.latest.Capabilities, api.ReviewFreshContextCapability) {
		p.notice = "fresh context unavailable in this conversation"
		return nil
	}
	if p.hasBlockingInteraction() || p.recalledMainInput(false) != nil {
		p.notice = "finish the pending question or queue edit first"
		return nil
	}
	hasMessages := p.latest.CurrentRoot != "" || p.latest.OlderCursor != "" ||
		slices.ContainsFunc(p.latest.Blocks, func(b api.ReviewBlock) bool { return b.Source.Turn != "" })
	if !hasMessages {
		p.notice = "this conversation already starts fresh"
		return nil
	}
	var cmd tea.Cmd
	if words != nil {
		cmd = p.changeEditor(0, passageDraftSize(words), nil)
	}
	if words == nil || len(p.local.Draft) == 0 {
		p.armFresh("")
		p.notice = "next message starts a fresh context · option+c cancels"
	}
	return cmd
}

func (p *passageView) supportsDelivery(mode string) bool {
	if api.IsGoalCommand(p.plainComposerText()) {
		return slices.Contains(p.latest.Capabilities, api.ReviewComposerGoalCapability) &&
			(mode != "queue" || slices.Contains(p.latest.Modes, "queue"))
	}
	if mode == "direct" && (p.explicitCompactCommand() || p.freshArm().id != "" && p.latest.CurrentRoot != "") {
		mode = "queue"
	}
	return slices.Contains(p.latest.Modes, mode)
}
