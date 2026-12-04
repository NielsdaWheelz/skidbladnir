package sessionui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type passageShortcut struct {
	key          rune // optional letter while actions has the keys
	label, chord string
	run          func() tea.Cmd
}

func (p *passageView) shortcuts() []passageShortcut {
	var list []passageShortcut
	cmd := func(letter rune, label, chord string, on bool, run func() tea.Cmd) {
		if on {
			list = append(list, passageShortcut{letter, label, chord, run})
		}
	}
	add := func(letter rune, label string, code rune, mod tea.KeyMod, on bool) {
		k := tea.KeyPressMsg{Code: code, Mod: mod}
		cmd(letter, label, k.String(), on, func() tea.Cmd { return p.conversationKey(k) })
	}
	ctrl := tea.ModCtrl
	_, stop := p.stopOffer()
	stop = stop && !p.unsettledAction() && p.stoppedRoot != p.latest.CurrentRoot
	edit := p.focus == passageEditor
	prompt := edit && p.child == nil
	main := p.candidatePage() && !p.note && p.child == nil
	openActions := func() tea.Cmd { p.panelChoice = ""; p.shortcutsOpen = true; return nil }
	work := func() tea.Cmd {
		if p.hasWorkPanel() {
			p.answer = nil
			p.openWork()
		}
		return nil
	}
	if p.answer != nil {
		q := p.answer
		cmd('w', "work and approvals", "ctrl+c", p.hasWorkPanel(), work)
		cmd('i', "return to draft", "alt+i", true, func() tea.Cmd { return p.answerKey(tea.KeyPressMsg{Code: 'i', Mod: tea.ModAlt}) })
		cmd('g', "actions", "ctrl+g", true, openActions)
		key := func(label string, code rune, mod tea.KeyMod, on bool) {
			k := tea.KeyPressMsg{Code: code, Mod: mod}
			cmd(0, label, k.String(), on, func() tea.Cmd { return p.answerKey(k) })
		}
		cmd(0, "leave conversation", "ctrl+]", true, func() tea.Cmd { return p.key(tea.KeyPressMsg{Code: ']', Mod: ctrl}) })
		cmd(0, "undo last change", "ctrl+z", p.triage.caption() != "", func() tea.Cmd { return p.triage.reverse(p.ctx, p.client) })
		if p.answerForm != nil {
			key("next form field", tea.KeyTab, 0, true)
			key("previous form field", tea.KeyTab, tea.ModShift, true)
			key("previous form field", tea.KeyUp, 0, true)
			key("next form field", tea.KeyDown, 0, true)
			key("previous choice or character", tea.KeyLeft, 0, true)
			key("next choice or character", tea.KeyRight, 0, true)
			key("start of value", tea.KeyHome, 0, true)
			key("end of value", tea.KeyEnd, 0, true)
			key("start of value", 'a', ctrl, true)
			key("end of value", 'e', ctrl, true)
			key("clear value", 'u', ctrl, true)
			key("delete before cursor", tea.KeyBackspace, 0, true)
			key("delete after cursor", tea.KeyDelete, 0, true)
			if fields := q.Form.Fields; len(fields) > 0 {
				f := fields[p.answerForm.field]
				key("set null", 'l', ctrl, f.Nullable)
				key("next choice", tea.KeySpace, 0, f.Kind == "choice" || f.Kind == "boolean")
			}
			key("send form", tea.KeyEnter, 0, true)
			key("return to request", tea.KeyEscape, 0, true)
			return list
		}
		key("paste question text inline", 'v', ctrl, true)
		key("question files", 'f', tea.ModAlt, p.questionAllowsFiles())
		key("next request", 'n', ctrl, len(p.answerPanels()) > 1)
		key("earlier details", tea.KeyPgUp, 0, true)
		key("later details", tea.KeyPgDown, 0, true)
		key("check receipt", 'r', 0, p.answerAttempt() != nil || q.ResponseMode == "message" && q.Status != "")
		if q.ResponseMode == "message" && p.messageQuestionWritable() {
			key("previous field", tea.KeyLeft, 0, len(q.Fields) > 1)
			key("next field", tea.KeyRight, 0, len(q.Fields) > 1)
			key("previous choice", tea.KeyUp, 0, true)
			key("next choice", tea.KeyDown, 0, true)
			key("send answers", tea.KeyEnter, 0, true)
			key("queue answers", tea.KeyTab, 0, true)
			key("dismiss question", 'd', tea.ModAlt, true)
		} else if q.ResponseMode != "message" && p.answerManaged && p.answerBusy == "" && p.answerAttempt() == nil && p.answerFeedback == "" && q.AnswerUnavailableReason == "" {
			if q.Form != nil {
				key("fill form", 'f', 0, actionFormSupported(p.answerFormOffer()))
			}
			key("previous choice", tea.KeyUp, 0, len(q.Choices) > 0)
			key("next choice", tea.KeyDown, 0, len(q.Choices) > 0)
			key("switch answer field", tea.KeyTab, 0, (q.AllowsNote || q.Form == nil && q.AllowsText) && len(q.Choices) > 0)
			key("confirm answer", tea.KeyEnter, 0, true)
			key("skip request", 's', tea.ModAlt, q.AllowsSkip)
			if q.Form == nil && !p.noteField {
				for i := range min(9, len(q.Choices)) {
					key("answer "+q.Choices[i], rune('1'+i), 0, true)
				}
			}
		}
		add(0, "stop turn", tea.KeyEscape, 0, stop)
		return list
	}
	cmd('h', "host terminal", "ctrl+g h", main, p.openHostTerminal)
	cmd('b', "browse prompt stash", "ctrl+g b", main, func() tea.Cmd { return p.promptStash(true) })
	cmd('s', "save or restore prompt stash", "ctrl+s", main, func() tea.Cmd { return p.promptStash(false) })
	thread, offer := p.returnCompaction()
	if offer != nil {
		label := "keep full history"
		if p.browser.keepFullHistory[thread] {
			label = "compact before sending"
		}
		cmd('c', label, "alt+c", true, func() tea.Cmd { p.toggleKeepHistory(); return nil })
	} else if arm := p.freshArm(); arm.id != "" {
		cmd('c', "cancel fresh context", "alt+c", !p.sending && p.local.Delivery == nil, func() tea.Cmd {
			p.disarmFresh(arm)
			p.sendAfterEdit = nil
			p.notice = "fresh context canceled"
			return nil
		})
	}
	cmd('l', "conversation visibility", "alt+l", p.latest.Conversation != nil && p.latest.Lifecycle != nil && p.child == nil, func() tea.Cmd {
		p.lifecycle = &lifecycleMenu{undo: p.triage, ctx: p.ctx, client: p.client, machine: p.ref.Machine, thread: p.latest.Conversation.Thread, current: p.latest.Lifecycle}
		return p.lifecycle.send(nil, true)
	})
	cmd('v', "switch provider", "alt+v", len(p.switchOptions()) > 0 || p.local.Switch != nil, p.openSwitch)
	cmd('w', "work and approvals", "ctrl+c", p.hasWorkPanel(), work)
	cmd(0, "work and approvals", "alt+w", p.hasWorkPanel(), work)
	cmd('d', "file changes", "alt+d", p.canReadDiff("workspace-diff"), func() tea.Cmd { return p.openPassageDiff("workspace-diff", api.ReviewWork{}) })
	cmd('e', "agent edits", "alt+e", p.canReadDiff("edits"), func() tea.Cmd { return p.openPassageDiff("edits", api.ReviewWork{}) })
	cmd('k', "link a conversation", "alt+k", prompt && p.canReferenceThreads(), p.openThreadPicker)
	noteLabel := "write a separate note"
	if p.note {
		noteLabel = "return to main draft"
	}
	cmd('n', noteLabel, "alt+n", p.canOpenNote(), func() tea.Cmd { p.note, p.focus = !p.note, passageEditor; return nil })
	cmd('o', "open folder in host editor", "alt+o", p.workCurrent && p.latest.WorkspaceCWD != "" && slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability), func() tea.Cmd { return p.launchHostEditor(api.ReviewSource{NewPath: "."}) })
	cmd('p', "cite a file", "alt+p", prompt && p.canReferenceWorkspace(), p.openWorkspacePicker)
	if edit {
		if chip := p.quoteNearCaret(); chip != nil {
			cmd('q', "saved lines of quote", "alt+q", true, func() tea.Cmd { p.openCodeQuote(*chip); return nil })
		}
	}
	_, search := p.transcriptScope()
	cmd('t', "search transcript", "alt+t", search, func() tea.Cmd { p.showTranscript(); return nil })
	cmd('m', "dictate on this mac", "alt+m", prompt && p.speechHelper != "", func() tea.Cmd { p.speechConfirm = true; return nil })
	cmd('i', "request or answer receipt", "alt+i", len(p.answerPanels()) > 0, func() tea.Cmd { p.showInteraction(""); return nil })
	cmd('f', "attach a file", "alt+f", prompt, func() tea.Cmd { p.openAttachmentPicker(); return nil })
	cmd('#', "link a pull request", "alt+#", edit && p.canPickPull(), func() tea.Cmd { return p.openPullPicker(false) })
	cmd('a', "ask a child", "alt+a", p.local.Child != nil || p.local.LastChild != nil, func() tea.Cmd { return p.ask(api.ReviewCitation{}) })
	if state := p.transcript; state != nil {
		cmd(0, "previous search match", "alt+,", true, func() tea.Cmd { return p.openTranscriptMatch(state.index - 1) })
		cmd(0, "next search match", "alt+.", true, func() tea.Cmd { return p.openTranscriptMatch(state.index + 1) })
	}
	pending := p.candidatePage() && p.latest.Editor != nil && p.latest.Editor.Pending != "" && !p.latest.Editor.PendingClaimed
	cmd('x', "cancel pending input", "alt+x", pending, p.cancelPending)
	cmd(0, "check delivery", "alt+enter", pending || p.local.SideChat != nil, func() tea.Cmd {
		if p.local.SideChat != nil {
			return p.checkSideChat(false)
		}
		return p.retryPending()
	})
	cmd('u', "fresh draft", "alt+u", p.local.WaitUnknown && p.local.WaitRevision != 0 && p.local.Delivery == nil, p.freshDraft)
	cmd('g', "actions", "ctrl+g", true, openActions)
	cmd(0, "leave conversation", "ctrl+]", true, func() tea.Cmd { return p.key(tea.KeyPressMsg{Code: ']', Mod: ctrl}) })
	cmd(0, "undo last change", "ctrl+z", p.triage.caption() != "", func() tea.Cmd { return p.triage.reverse(p.ctx, p.client) })
	if child := p.child; child != nil && edit {
		add(0, "close child form", tea.KeyEscape, 0, !child.busy())
		switch {
		case child.busy():
			return list
		case child.Trust != nil && (!child.Trust.ready() || !child.preview):
			add(0, "trust the child project", 'y', 0, child.Trust.State == "needs_approval")
			add(0, "continue child setup", tea.KeyEnter, 0, child.Trust.State == "unknown" || child.Trust.ready())
			add(0, "scroll up", tea.KeyUp, 0, true)
			add(0, "scroll down", tea.KeyDown, 0, true)
			return list
		case child.preview:
			add(0, "launch child", tea.KeyEnter, 0, true)
			add(0, "earlier preview", tea.KeyPgUp, 0, true)
			add(0, "later preview", tea.KeyPgDown, 0, true)
			add(0, "scroll up", tea.KeyUp, 0, true)
			add(0, "scroll down", tea.KeyDown, 0, true)
			add(0, "previous source", tea.KeyLeft, 0, true)
			add(0, "next source", tea.KeyRight, 0, true)
			return list
		case child.Confirmed:
			add(0, "check launch", tea.KeyEnter, 0, true)
			return list
		}
		add(0, "next child field", tea.KeyTab, 0, true)
		add(0, "previous child field", tea.KeyTab, tea.ModShift, true)
		label := "next child field"
		if child.field >= childQuestion {
			label = "submit child request"
		}
		add(0, label, tea.KeyEnter, 0, true)
		if child.field != childQuestion {
			change := child.field == childMachine || child.field == childLaunch || child.field == childInclude || child.field == childModel && len(child.models) > 0
			add(0, "previous setting", tea.KeyLeft, 0, change)
			add(0, "next setting", tea.KeyRight, 0, change)
			add(0, "include conversation context", tea.KeySpace, 0, child.field == childInclude)
			add(0, "delete last character", tea.KeyBackspace, 0, child.field == childModel || child.field == childDirectory)
			return list
		}
	}
	add(0, "focus conversation", tea.KeyUp, ctrl, true)
	add(0, "focus shelf", tea.KeyRight, ctrl, true)
	add(0, "previous page", tea.KeyPgUp, 0, true)
	add(0, "next page", tea.KeyPgDown, 0, true)
	if edit {
		add(0, "send", tea.KeyEnter, 0, p.child == nil)
		add(0, "queue or accept suggestion", tea.KeyTab, 0, p.child == nil)
		add(0, "insert a newline", tea.KeyEnter, tea.ModShift, true)
		add(0, "paste inline", 'v', ctrl, true)
		add('r', "previous input", 'r', ctrl, true)
		for _, key := range []struct {
			code             rune
			move, selectText string
		}{
			{tea.KeyLeft, "previous character", "select previous character"},
			{tea.KeyRight, "next character", "select next character"},
			{tea.KeyHome, "start of draft", "select to start of draft"},
			{tea.KeyEnd, "end of draft", "select to end of draft"},
		} {
			add(0, key.move, key.code, 0, true)
			add(0, key.selectText, key.code, tea.ModShift, true)
		}
		add(0, "delete before cursor", tea.KeyBackspace, 0, true)
		add(0, "delete after cursor", tea.KeyDelete, 0, true)
	} else {
		add(0, "move up", tea.KeyUp, 0, true)
		add(0, "move down", tea.KeyDown, 0, true)
		if p.focus == passageConversation {
			add(0, "open or save selection", tea.KeyEnter, 0, true)
			add(0, "previous character", tea.KeyLeft, 0, true)
			add(0, "next character", tea.KeyRight, 0, true)
			for _, k := range []rune{tea.KeyUp, tea.KeyDown, tea.KeyLeft, tea.KeyRight} {
				add(0, "extend selection", k, tea.ModShift, true)
			}
			add(0, "open app", 'v', 0, p.selectedApp() != nil)
			add(0, "output actions", 'o', 0, p.selectedOutputBlock() != nil)
			add(0, "edit from here", 'e', 0, p.selectedPrompt() != nil)
			add(0, "fork through turn", 'f', 0, p.selectedForkTurn() != "")
			add(0, "item detail", 'd', 0, p.selectedDetailBlock() != nil)
			add(0, "refresh work", 'r', 0, p.window.WorkID != "")
		} else {
			family := p.familyShelf.selected.kind != 0
			label := "open selected citation"
			if family {
				label = "open family entry"
			}
			add(0, label, tea.KeyEnter, 0, family || len(p.shelf) > 0)
			for _, a := range []struct {
				k rune
				s string
			}{{'x', "remove citation"}, {'q', "quote citation"}, {'n', "note with citation"}, {'j', "jump to citation"}, {'a', "ask with citation"}} {
				add(0, a.s, a.k, 0, !family && len(p.shelf) > 0)
			}
		}
	}
	if p.child == nil {
		if !edit || p.note || p.reveal != nil || p.jumpBack || p.seekCancel != nil || p.promptSuggestion() != nil {
			add(0, "return to draft", tea.KeyEscape, 0, true)
		} else {
			add(0, "stop turn", tea.KeyEscape, 0, stop)
		}
	}
	return list
}

func (p *passageView) actionPanelKey(key tea.KeyPressMsg) tea.Cmd {
	list := p.shortcuts()
	i := slices.IndexFunc(list, func(a passageShortcut) bool { return a.id() == p.panelChoice })
	switch key.String() {
	case "up", "down":
		if len(list) > 0 {
			step := 1
			if key.String() == "up" {
				step = -1
			}
			next := min(len(list)-1, max(0, i+step))
			p.panelChoice = list[next].id()
		}
	case "esc", "ctrl+g":
		p.shortcutsOpen = false
	case "enter":
		if i >= 0 {
			p.shortcutsOpen = false
			return list[i].run()
		}
	default:
		for _, a := range list {
			if a.key != 0 && key.String() == string(a.key) {
				p.shortcutsOpen = false
				return a.run()
			}
		}
	}
	return nil
}

func (a passageShortcut) id() string { return a.chord + "\t" + a.label }
