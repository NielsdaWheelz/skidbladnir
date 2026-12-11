package sessionui

import (
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

// A displayed command owns its source and target. A later repaint can explain
// a vanished offer, but it cannot select its replacement for the user.
type passageCommand struct {
	id, name, label, owner, reason, help string
	offer                                *api.ReviewAvailableAction
	takesArgs, showOwner                 bool
	run                                  func(string) tea.Cmd
}

func (p *passageView) openCommands() tea.Cmd {
	p.browser.status.begin()
	pick := &slot{kind: pickSlot}
	words := &slot{kind: textSlot, label: "with", placeholder: "words", steps: true}
	slots := []*slot{pick, words}
	root := p.latest.CurrentRoot
	commands := make(map[string]passageCommand)
	var options []barOption
	for _, c := range p.commands() {
		label := c.label
		if c.showOwner {
			label += " · " + c.owner
		}
		option := barOption{key: c.id, label: label, search: c.name, refusal: c.reason}
		options = append(options, option)
		commands[option.key] = c
		if pick.selected.key == "" && c.reason == "" {
			pick.selected = option
		}
		// These spellings offer the same typed command, not a passthrough.
		var alias string
		switch c.id {
		case "side":
			alias = "btw"
		case "usage":
			alias = "usage-limits"
		}
		if alias != "" {
			option.key, option.search, option.label = "alias:"+alias, alias, label+" · /"+alias
			options = append(options, option)
			commands[option.key] = c
		}
	}
	literal := p.focus == passageEditor && p.answer == nil && p.child == nil
	q := &question{verb: "run", slot: pick}
	var selected passageCommand
	var previous string
	q.check = func(*model) barFacts {
		f := barFacts{options: options, why: "choose a command"}
		if literal {
			label := "insert /" + pick.query
			f.options = append(slices.Clone(options), barOption{key: "literal", label: label})
		}
		pick.steps, q.slots = false, nil
		if pick.selected.key == "literal" {
			f.why = p.commandProblem(passageCommand{id: "literal"}, root)
			return f
		}
		if c, ok := commands[pick.selected.key]; ok {
			selected = c
			if previous != pick.selected.key {
				previous = pick.selected.key
				words.editor().replace("")
			}
			if c.takesArgs {
				pick.steps, q.slots = true, slots
			}
			f.why = p.commandProblem(c, root)
			if q.slot == words {
				f.subject, f.options = options[pick.index(options)].label, nil
				f.note = c.help
			} else if words.text() != "" {
				f.evidence = []string{"with " + words.text()}
			}
		}
		return f
	}
	q.perform = func(m *model) tea.Cmd {
		if pick.selected.key == "literal" {
			return p.insertText("/" + pick.query)
		}
		arg := words.text()
		cmd := selected.run(arg)
		if arg != "" && cmd == nil && m.bar == nil &&
			(selected.offer == nil || p.work == nil || p.work.confirm == nil || !reflect.DeepEqual(p.work.confirm.offer, *selected.offer)) {
			// No owner accepted the words. Keep them in this same question.
			m.bar = q
		}
		return cmd
	}
	p.askInBar(q)
	return nil
}

func (p *passageView) commandProblem(c passageCommand, root string) string {
	if c.id == "detach" {
		return ""
	}
	if p.answer != nil {
		return "answer still open · esc returns to it"
	}
	recovery := c.name == "check-control" || c.name == "check-delivery" || c.name == "check-side"
	if p.local.Switch != nil && !recovery {
		switch c.id {
		case "switch", "messages", "model", "find", "copy", "copy-last", "export", "save-feedback":
		default:
			return p.switchNotice()
		}
	}
	if c.id == "literal" {
		if p.focus == passageEditor && p.child == nil {
			return ""
		}
		return "draft changed · reopen commands"
	}
	if c.takesArgs && root != p.latest.CurrentRoot {
		return "workspace changed · reopen commands"
	}
	for _, current := range p.commands() {
		if current.id == c.id && reflect.DeepEqual(current.offer, c.offer) {
			return current.reason
		}
	}
	return "command changed · reopen commands"
}

func (p *passageView) composerEmpty() bool {
	return textedit.SegmentsSize(p.local.Draft) == 0 && len(p.local.MainAttachments) == 0 && len(p.local.MainThreads) == 0
}

func (p *passageView) openUsage() tea.Cmd {
	p.browser.status.begin()
	if p.latest.Conversation == nil {
		return nil
	}
	p.work = p.newWorkPanel("tools")
	p.work.detail, p.work.limits = "usage limits", []string{"reading account allowance…"}
	req := pageRequest(p.ref, "conversation", nil, "")
	req.UsageLimits, req.Latest, req.Conversation, req.Epoch = true, true, p.latest.Conversation, p.latest.Epoch
	return p.readPage(passageUsageLimits, req)
}

func (p *passageView) commands() []passageCommand {
	var list []passageCommand
	add := func(name, label string, available bool, run func() tea.Cmd) {
		if available {
			list = append(list, passageCommand{id: name, name: name, label: label, owner: "skid", run: func(string) tea.Cmd { return run() }})
		}
	}
	chat := p.child == nil
	add("messages", "select last message", true, func() tea.Cmd {
		p.readerFocus = readerFocus{focus: passageConversation}
		return p.focusTranscriptEnd()
	})
	add("live", "jump to live · ctrl+end", p.canGoLive(), func() tea.Cmd {
		p.goLive()
		return p.cancelSeek()
	})
	main := p.candidatePage() && chat
	editable := p.focus == passageEditor && chat && p.answer == nil
	if scope, ok := p.transcriptScope(); ok {
		add("find", "find in transcript", true, func() tea.Cmd { return p.openTranscript("find") })
		if search := p.transcript; search != nil && search.scope == scope && search.cancel == nil {
			add("earlier", "earlier transcript match", search.index > 0, func() tea.Cmd { return p.openTranscriptMatch(search.index - 1) })
			add("later", "later transcript match", search.index+1 < len(search.matches), func() tea.Cmd { return p.openTranscriptMatch(search.index + 1) })
		}
		copyName := "copy"
		for range p.book.selectionParts {
			add("copy", "copy selected text", true, func() tea.Cmd { return p.copyTranscript(p.book.selectedText()) })
			copyName = "copy-last"
			break
		}
		// The last-response action keeps its identity if the selection changes.
		list = append(list, passageCommand{id: "copy-last", name: copyName, label: "copy last response", owner: "skid",
			run: func(string) tea.Cmd { return p.openTranscript(api.ReviewTranscriptLastResponse) }})
		add("export", "export transcript", true, func() tea.Cmd { return p.openTranscript("export") })
		add("save-feedback", "save Codex feedback zip", p.feedbackAvailable(scope, false), func() tea.Cmd { return p.openTranscript("feedback") })
	}
	add("model", "model and effort", main, p.openModel)
	if editable && p.work == nil {
		context := p.contextToggle()
		if context.id != "" {
			list = append(list, passageCommand{id: "context-mode/" + context.id + "/" + context.label(), name: "context-mode",
				label: context.label(), owner: "skid", run: func(string) tea.Cmd {
					if p.contextToggle() == context {
						p.setContextMode(context.mode)
					}
					return nil
				}})
		}
	}
	add("tasks", "tasks", main, p.openTasks)
	add("tools", "tools and settings", main, p.openTools)
	add("changes", "all changes", p.canReadDiff("workspace-diff"), func() tea.Cmd { return p.openPassageDiff("workspace-diff", api.ReviewWork{}) })
	add("editor", "host editor", p.workCurrent && p.latest.WorkspaceCWD != "" && slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability), func() tea.Cmd {
		return p.launchHostEditor(api.ReviewSource{NewPath: "."})
	})
	if quote := p.quoteNearCaret(); quote != nil {
		add("quote", "open code quote at caret", true, func() tea.Cmd { p.openCodeQuote(*quote); return nil })
	}
	add("usage", "usage", main && p.latest.Conversation != nil, p.openUsage)
	add("pr", "pull requests", editable && p.canPickPull(), func() tea.Cmd { return p.openPullPicker(false, "") })
	add("attach", "attach file", editable, func() tea.Cmd { p.openAttachmentPicker(); return nil })
	add("context", "add context", editable && p.canAddContext(), p.openContext)
	add("terminal", "host terminal", main, p.openHostTerminal)
	add("child", "child agent", main, p.ask)
	if main && p.latest.EnvironmentID != "" && slices.Contains(p.latest.Capabilities, api.ReviewSideChatCapability) {
		list = append(list, passageCommand{id: "side", name: "side", label: "side chat", owner: "skid", help: "optional question · opens a separate conversation", reason: p.sideChatProblem(composerDraft{}), takesArgs: true, run: func(text string) tea.Cmd { return p.submitSideChat(nil, text) }})
	}
	if chat {
		label := "quick message"
		if p.note {
			label = "return to main draft"
		}
		add("quick", label, p.canOpenNote(), func() tea.Cmd { p.note, p.focus = !p.note, passageEditor; return nil })
	}
	add("stash", "prompt stash", p.stashCommandAvailable(), func() tea.Cmd { return p.promptStash(true) })
	add("visibility", "visibility", chat && p.latest.Conversation != nil && p.latest.Lifecycle != nil, p.openVisibility)
	add("queue", "queued inputs", main, p.openQueue)
	add("waiting", "waiting for you", len(p.waitingRequests()) != 0, p.askWaiting)
	add("history", "prompt history", main && !p.note && slices.Contains(p.latest.Capabilities, api.ReviewInputHistoryCapability), p.openInputHistory)
	if p.local.Switch != nil {
		add("switch", "check provider switch", true, p.openSwitch)
	} else {
		add("switch", "switch provider", len(p.switchOptions()) != 0, p.openSwitch)
	}
	check := func(name, label, action string, run func() tea.Cmd) {
		list = append(list, passageCommand{id: name + ":" + action, name: name, label: label, owner: "skid", run: func(string) tea.Cmd { return run() }})
	}
	if receipt := p.local.WorkReceipt; receipt != nil {
		check("check-control", "check control result", receipt.ID, p.checkControl)
	}
	if p.local.Delivery != nil {
		check("check-delivery", "check delivery", p.local.DeliveryID, p.inspectDelivery)
	}
	if side := p.local.SideChat; side != nil {
		check("check-side", "check side chat", side.ID, func() tea.Cmd { return p.checkSideChat(false) })
	}
	add("restore-edit", "reapply conflicting edit", p.canReapplyEditor(), p.reapplyEditor)
	add("restore-words", "restore pending follow-up", editable && p.canRestoreFollowUp(), p.restoreFollowUp)
	add("withdraw", "withdraw pending draft", main && p.latest.Editor != nil && p.latest.Editor.Pending != "" && !p.latest.Editor.PendingClaimed, p.cancelPending)
	add("detach", "detach", true, p.detach)
	if main {
		native := p.providerCommands()
		for i := range native {
			name := commandAlias(native[i].name)
			for j := range list {
				if strings.EqualFold(name, list[j].name) {
					native[i].showOwner, list[j].showOwner = true, true
					break
				}
			}
		}
		list = append(list, native...)
	}
	if p.answer != nil {
		add("dismiss", "dismiss without answering", p.messageQuestionWritable(), p.dismissMessageQuestion)
	}
	return list
}

func commandAlias(name string) string {
	switch {
	case strings.EqualFold(name, "btw"):
		return "side"
	case strings.EqualFold(name, "usage-limits"):
		return "usage"
	default:
		return name
	}
}

// A palette command has no editor draft of its own. Preserve the person's
// words on a definitive refusal before retiring the original action ID.
func (p *passageView) keepRejectedCommand(id string, words []api.ReviewSegment) bool {
	status, _ := p.resultText()
	if !p.keepDraft(id, words, nil, nil) {
		reason, _ := p.resultText()
		p.fail(status + " · " + reason)
		return false
	}
	p.fail(status + " · words in prompt stash")
	return true
}

func (p *passageView) detach() tea.Cmd { p.sendAfterEdit = nil; return p.leave }

func (p *passageView) shortcut(key tea.KeyPressMsg) (bool, tea.Cmd) {
	switch key.String() {
	case "ctrl+g":
		return true, p.openCommands()
	case "ctrl+f":
		return true, p.openTranscript("find")
	case "ctrl+l":
		return true, p.openVisibility()
	case "ctrl+s":
		if !p.note && p.child == nil && p.candidatePage() {
			return true, p.promptStash(false)
		}
	case "ctrl+end":
		if p.canGoLive() {
			p.goLive()
			return true, p.cancelSeek()
		}
	case attachmentChord:
		if p.focus == passageEditor && p.child == nil {
			p.openAttachmentPicker()
			return true, nil
		}
	case "alt+o":
		if p.workCurrent && p.latest.WorkspaceCWD != "" && slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability) {
			return true, p.launchHostEditor(api.ReviewSource{NewPath: "."})
		}
	case "alt+q":
		if chip := p.quoteNearCaret(); chip != nil {
			p.openCodeQuote(*chip)
			return true, nil
		}
	case "alt+#":
		if p.canPickPull() {
			return true, p.openPullPicker(false, "")
		}
	case "alt+t":
		if _, ok := p.transcriptScope(); ok {
			return true, p.openCommands()
		}
	case "alt+,", "alt+.":
		if p.transcript != nil {
			by := 1
			if key.String() == "alt+," {
				by = -1
			}
			return true, p.openTranscriptMatch(p.transcript.index + by)
		}
	case compactChord:
		if p.focus == passageEditor && p.child == nil && p.answer == nil {
			if context := p.contextToggle(); context.id != "" {
				p.setContextMode(context.mode)
				return true, nil
			}
		}
	case withdrawChord:
		if p.focus == passageEditor && p.child == nil && p.latest.Editor != nil && p.latest.Editor.Pending != "" && !p.latest.Editor.PendingClaimed {
			return true, p.cancelPending()
		}
	case imagePasteChord:
		if p.focus == passageEditor && p.child == nil {
			return true, p.pasteClipboardImage()
		}
	}
	return false, nil
}

type contextToggle struct {
	mode toggle
	id   string
}

func (p *passageView) contextToggle() contextToggle {
	var mode toggle
	switch c := p.composerContract().(type) {
	case contractEmpty:
		mode = c.toggle
	case contractReady:
		mode = c.toggle
	case contractBlocked:
		mode = c.toggle
	}
	switch mode {
	case toggleKeepFullHistory, toggleCompactFirst:
		return contextToggle{mode, p.latest.ResumeCompaction.Item}
	case toggleCancelFresh:
		return contextToggle{mode, p.freshArm().id}
	default:
		return contextToggle{}
	}
}

func (c contextToggle) label() string {
	switch c.mode {
	case toggleKeepFullHistory:
		return "keep full history"
	case toggleCompactFirst:
		return "compact first"
	case toggleCancelFresh:
		return "cancel fresh context"
	}
	return ""
}

func (p *passageView) setContextMode(mode toggle) {
	switch mode {
	case toggleKeepFullHistory, toggleCompactFirst:
		p.answerCompaction(mode == toggleKeepFullHistory)
	case toggleCancelFresh:
		p.disarmFresh(p.freshArm())
		p.sendAfterEdit = nil
	}
}
