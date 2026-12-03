package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Only the editor that showed this completed turn may accept its hint.
type promptHint struct {
	text        api.ReviewPromptSuggestion
	thread      api.ReviewThreadRef
	epoch       string
	x, y, width int
}

const usePromptLabel = "tab use suggestion"

func (p *passageView) promptSuggestion() *api.ReviewPromptSuggestion {
	v := p.latest
	hint := v.PromptSuggestion
	if hint == nil || hint.Text == "" || hint.RunID == "" || v.EnvironmentID == "" || v.Conversation == nil ||
		p.browser == nil || !p.workCurrent || p.focus != passageEditor || p.note || p.child != nil ||
		v.Activity != "idle" || v.CurrentRoot != "" || p.latestFailure != "" || !p.supportsDelivery("direct") ||
		v.Editor == nil || v.Editor.PendingClaimed || len(v.Editor.Segments) != 0 || len(p.pageInteractions()) != 0 ||
		len(p.local.Draft) != 0 || len(p.local.FollowUp) != 0 || len(p.local.MainAttachments) != 0 || len(p.local.MainThreads) != 0 ||
		p.editing || p.sending || p.local.Edit != nil || p.local.Delivery != nil || p.local.Dirty || p.local.Conflict ||
		p.local.Switch != nil || p.local.WaitRevision != 0 || p.freshArm().id != "" || p.speech != nil || p.speechConfirm {
		return nil
	}
	thread := api.ReviewThreadRef{EnvironmentID: v.EnvironmentID, ThreadID: v.Conversation.Thread}
	if p.browser.dismissedPrompts[thread] == hint.RunID {
		return nil
	}
	return hint
}

func (p *passageView) takePrompt(dismiss bool) (tea.Cmd, bool) {
	hint := p.promptSuggestion()
	if hint == nil || p.promptHit.text != *hint || p.promptHit.epoch != p.latest.Epoch {
		return nil, false
	}
	thread := api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread}
	if p.promptHit.thread != thread {
		return nil, false
	}
	if dismiss {
		if p.browser.dismissedPrompts == nil {
			p.browser.dismissedPrompts = make(map[api.ReviewThreadRef]string)
		}
		p.browser.dismissedPrompts[thread] = hint.RunID
		return nil, true
	}
	return p.insertText(hint.Text), true
}
