package sessionui

import (
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"slices"
)

type passageShortcut struct {
	key   rune
	label string
}

func (p *passageView) shortcuts() []passageShortcut {
	var choices []passageShortcut
	if p.candidatePage() && !p.note && p.child == nil {
		choices = append(choices, passageShortcut{'h', "host terminal"})
	}
	if p.candidatePage() && !p.note && p.child == nil {
		choices = append(choices, passageShortcut{'b', "prompt stash · ctrl+s to save or restore"})
	}
	if thread, offer := p.returnCompaction(); offer != nil {
		label := "keep full history"
		if p.browser.keepFullHistory[thread] {
			label = "compact before sending"
		}
		choices = append(choices, passageShortcut{'c', label})
	}
	if p.freshArm().id != "" && !p.sending && p.local.Delivery == nil {
		choices = append(choices, passageShortcut{'c', "cancel fresh context"})
	}
	if p.latest.Lifecycle != nil && p.child == nil {
		choices = append(choices, passageShortcut{'l', "conversation visibility"})
	}
	if len(p.switchOptions()) > 0 || p.local.Switch != nil {
		choices = append(choices, passageShortcut{'v', "switch provider"})
	}
	if p.hasWorkPanel() {
		choices = append(choices, passageShortcut{'w', "work and approvals"})
	}
	if p.canReadDiff("workspace-diff") {
		choices = append(choices, passageShortcut{'d', "file changes"})
	}
	if p.canReadDiff("edits") {
		choices = append(choices, passageShortcut{'e', "agent edits"})
	}
	if p.canReferenceThreads() {
		choices = append(choices, passageShortcut{'k', "link a conversation"})
	}
	if p.canOpenNote() {
		label := "write a separate note"
		if p.note {
			label = "return to main draft"
		}
		choices = append(choices, passageShortcut{'n', label})
	}
	if p.workCurrent && p.latest.WorkspaceCWD != "" && slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability) {
		choices = append(choices, passageShortcut{'o', "open folder in host editor"})
	}
	if p.canReferenceWorkspace() {
		choices = append(choices, passageShortcut{'p', "cite a file"})
	}
	if p.focus == passageEditor && p.quoteNearCaret() != nil {
		choices = append(choices, passageShortcut{'q', "saved lines of the quote at the cursor"})
	}
	if _, ok := p.transcriptScope(); ok {
		choices = append(choices, passageShortcut{'t', "search transcript"})
	}
	if p.speechHelper != "" && p.focus == passageEditor && p.child == nil {
		choices = append(choices, passageShortcut{'m', "dictate on this mac"})
	}
	return choices
}
