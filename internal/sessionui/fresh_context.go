package sessionui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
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

func (p *passageView) clearCommand(d composerDraft) bool {
	return !p.note && len(d.words) == 1 && d.words[0].Text != nil && d.words[0].Citation == nil &&
		strings.EqualFold(strings.TrimSpace(*d.words[0].Text), "/clear") && len(d.files) == 0 &&
		len(matchingThreadReferences(d.words, d.refs)) == 0
}

func (p *passageView) clearProblem() string {
	if p.freshArm().thread.ThreadID == "" || !slices.Contains(p.latest.Capabilities, api.ReviewFreshContextCapability) {
		return "fresh context unavailable in this conversation"
	}
	if p.hasBlockingInteraction() || p.recalledMainInput(false) != nil {
		return "finish the pending question or queue edit first"
	}
	if p.latest.CurrentRoot == "" && p.latest.OlderCursor == "" &&
		!slices.ContainsFunc(p.latest.Blocks, func(b api.ReviewBlock) bool { return b.Source.Turn != "" }) {
		return "this conversation already starts fresh"
	}
	return ""
}

func (p *passageView) clearForNextMessage(words []api.ReviewSegment) tea.Cmd {
	var cmd tea.Cmd
	if words != nil {
		cmd = p.changeEditor(0, textedit.SegmentsSize(words), nil)
	}
	if words == nil || len(p.local.Draft) == 0 {
		p.armFresh("")
		p.receipt("next message starts a fresh context · option+c cancels")
	}
	return cmd
}

func (p *passageView) freshDelivery(command draftCommand) bool {
	return command != commandGoal && command != commandCompact && p.freshArm().id != ""
}

func (p *passageView) supportsDelivery(mode string) bool {
	command, _ := p.draftCommand(p.composerDraft())
	ok, _ := p.deliveryMode(mode, command, p.freshDelivery(command))
	return ok
}

func (p *passageView) deliveryMode(mode string, command draftCommand, fresh bool) (bool, string) {
	if command == commandGoal && mode == "direct" {
		return slices.Contains(p.latest.Capabilities, api.ReviewComposerGoalCapability), ""
	}
	if fresh || command == commandCompact {
		mode = "queue"
	}
	return slices.Contains(p.latest.Modes, mode), p.latest.UnavailableModes[mode]
}
