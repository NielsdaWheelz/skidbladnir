package sessionui

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

// A displayed command owns its source and target. A later repaint can explain
// a vanished offer, but it cannot select its replacement for the user.
type passageCommand struct {
	id, name, label, owner, reason, help string
	key                                  string
	offer                                *api.ReviewAvailableAction
	takesArgs, showOwner                 bool
	run                                  func(string) tea.Cmd
}

type passageCommandMenu struct {
	query         field
	choice        string
	selectedOffer *api.ReviewAvailableAction
	target        *api.ReviewTarget
	epoch, root   string
}

func (p *passageView) openCommands() tea.Cmd {
	p.browser.status.begin()
	menu := &passageCommandMenu{epoch: p.latest.Epoch, root: p.latest.CurrentRoot}
	if p.latest.Target != nil {
		target := *p.latest.Target
		menu.target = &target
	}
	p.commandsMenu = menu
	p.chooseCommand()
	return nil
}

func (p *passageView) composerEmpty() bool {
	return textedit.SegmentsSize(p.local.Draft) == 0 && len(p.local.MainAttachments) == 0 && len(p.local.MainThreads) == 0
}

func (p *passageView) openVisibility() tea.Cmd {
	p.browser.status.begin()
	if p.latest.Conversation == nil || p.latest.Lifecycle == nil {
		return nil
	}
	p.lifecycle = &lifecycleMenu{window: &p.browser.status, undo: p.triage, ctx: p.ctx, client: p.client, machine: p.ref.Machine, thread: p.latest.Conversation.Thread, current: p.latest.Lifecycle}
	return p.lifecycle.send(nil, true)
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
	add("live", "jump to live", p.canGoLive(), func() tea.Cmd {
		p.goLive()
		return p.cancelSeek()
	})
	main := p.candidatePage() && chat
	editable := p.focus == passageEditor && chat && p.answer == nil
	if scope, ok := p.transcriptScope(); ok {
		add("find", "find in transcript", true, func() tea.Cmd { return p.openTranscript("find") })
		if search := p.transcript; search != nil && search.scope == scope && !search.busy {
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
		add("save-feedback", "save Codex feedback zip", p.feedbackAvailable(scope, false), func() tea.Cmd { return p.openTranscript("feedback consent") })
	}
	add("model", "model and effort", main, p.openModel)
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
	if editable && p.work == nil {
		var label string
		switch p.composerToggle() {
		case toggleKeepFullHistory:
			label = "keep full history"
		case toggleCompactFirst:
			label = "compact first"
		case toggleCancelFresh:
			label = "cancel fresh context"
		}
		add("context-mode", label, label != "", func() tea.Cmd { p.changeComposerToggle(); return nil })
	}
	add("context", "add context", editable && p.canAddContext(), p.openContext)
	add("terminal", "host terminal", main, p.openHostTerminal)
	add("child", "child agent", main, p.ask)
	if main && p.latest.EnvironmentID != "" && slices.Contains(p.latest.Capabilities, api.ReviewSideChatCapability) {
		list = append(list, passageCommand{id: "side", name: "side", label: "side chat · /btw", owner: "skid", help: "optional question · opens a separate conversation", reason: p.sideChatProblem(composerDraft{}), takesArgs: true, run: func(text string) tea.Cmd { return p.submitSideChat(nil, text) }})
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
	add("history", "prompt history", main && !p.note && slices.Contains(p.latest.Capabilities, api.ReviewInputHistoryCapability), p.openInputHistory)
	add("switch", "check provider switch", p.local.Switch != nil, p.openSwitch)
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
	for i := range list {
		c := &list[i]
		if c.id == "detach" && p.terminalDrawer == nil {
			c.key = "ctrl+] d"
		}
		if p.answer != nil || p.work != nil {
			continue
		}
		switch c.id {
		case "live":
			c.key = "ctrl+end"
		case "find":
			c.key = "ctrl+f"
		case "attach":
			c.key = attachmentChord
		case "context-mode":
			c.key = compactChord
		case "pr":
			c.key = "option+#"
		case "withdraw":
			c.key = withdrawChord
		case "history":
			if p.focus == passageEditor {
				c.key = "ctrl+r"
			}
		}
	}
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
		add("dismiss", "dismiss without answering", p.messageQuestionWritable(), func() tea.Cmd {
			return p.sendMessageQuestion(api.MessageQuestionDismissDecision, "")
		})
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

func (p *passageView) commandMatches() ([]passageCommand, string) {
	menu := p.commandsMenu
	if menu == nil {
		return nil, ""
	}
	query := strings.TrimSpace(menu.query.text())
	name, arg := query, ""
	if cut := strings.IndexFunc(query, unicode.IsSpace); cut >= 0 {
		name, arg = query[:cut], strings.TrimSpace(query[cut:])
	}
	name = commandAlias(name)
	var exact, fuzzy, label []passageCommand
	for _, c := range p.commands() {
		switch {
		case strings.EqualFold(name, c.name) && (arg == "" || c.takesArgs):
			exact = append(exact, c)
		case (arg == "" || c.takesArgs) && commandSubsequence(c.name, name):
			fuzzy = append(fuzzy, c)
		case strings.Contains(strings.ToLower(c.label), strings.ToLower(query)):
			label = append(label, c)
		}
	}
	rows := slices.Concat(exact, fuzzy, label)
	if p.focus == passageEditor && p.answer == nil && p.child == nil {
		rows = append(rows, passageCommand{id: "literal", name: "literal", label: "insert as text", owner: "draft", run: func(string) tea.Cmd { return p.insertText("/" + menu.query.text()) }})
	}
	return rows, arg
}

func commandSubsequence(name, query string) bool {
	remaining := []rune(strings.ToLower(query))
	for _, ch := range strings.ToLower(name) {
		if len(remaining) == 0 {
			break
		}
		if remaining[0] == ch {
			remaining = remaining[1:]
		}
	}
	return len(remaining) == 0
}

func (p *passageView) chooseCommand() {
	rows, _ := p.commandMatches()
	p.commandsMenu.choice, p.commandsMenu.selectedOffer = "", nil
	if len(rows) > 0 {
		p.commandsMenu.choice, p.commandsMenu.selectedOffer = rows[0].id, rows[0].offer
	}
}

func (p *passageView) commandPanel() *passagePanel {
	menu := p.commandsMenu
	rows, _ := p.commandMatches()
	panel := &passagePanel{title: "commands /", titleField: &menu.query, hint: "type to filter · ↑↓ choose · enter run · esc back", choices: make(map[int]answerHit), fill: p.ground.raise}
	for i, c := range rows {
		lead := "  "
		if c.id == menu.choice {
			lead = "› "
			panel.cursor = i
			panel.status = cmp.Or(c.reason, c.help)
		}
		var detail []string
		if c.key != "" {
			detail = append(detail, c.key)
		}
		if c.showOwner {
			detail = append(detail, c.owner)
		}
		if c.reason != "" {
			detail = append(detail, "unavailable")
		}
		panel.rows = append(panel.rows, frameLine(line{{text: lead, role: quietRole}, {text: displaytext.SingleLine(c.label), bold: c.id == menu.choice}}, strings.Join(detail, " · "), p.textW))
		panel.choices[i] = answerHit{command: c.id, menu: menu, nativeOffer: c.offer}
	}
	return panel
}

func (p *passageView) runCommand(id string, painted *api.ReviewAvailableAction) tea.Cmd {
	menu := p.commandsMenu
	if menu == nil {
		return nil
	}
	rows, arg := p.commandMatches()
	for _, c := range rows {
		if c.id != id {
			continue
		}
		if c.id == "detach" {
			p.commandsMenu = nil
			return p.detach()
		}
		if p.answer != nil && c.id != "dismiss" {
			p.fail("answer still open · esc returns to it")
			return nil
		}
		recovery := c.name == "check-control" || c.name == "check-delivery" || c.name == "check-side"
		if p.local.Switch != nil && !recovery {
			switch c.id {
			case "switch", "messages", "model", "find", "copy", "copy-last", "export", "save-feedback":
			default:
				p.fail(p.switchNotice())
				return nil
			}
		}
		if c.reason != "" {
			p.fail(c.reason)
			return nil
		}
		if !reflect.DeepEqual(c.offer, painted) || !recovery && (!reflect.DeepEqual(p.latest.Target, menu.target) || menu.epoch != p.latest.Epoch || c.takesArgs && menu.root != p.latest.CurrentRoot) {
			p.fail("conversation or command changed · reopen commands")
			return nil
		}
		p.commandsMenu = nil
		cmd := c.run(arg)
		if arg != "" && c.takesArgs && cmd == nil && (c.offer == nil || p.work == nil || p.work.confirm == nil || !reflect.DeepEqual(p.work.confirm.offer, *c.offer)) {
			// A synchronous refusal retains the words the person just typed.
			p.commandsMenu = menu
		}
		return cmd
	}
	p.fail("command changed · choose it again")
	return nil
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

func (p *passageView) actionPanelKey(key tea.KeyPressMsg) tea.Cmd {
	m := p.commandsMenu
	if key.String() == "esc" && m.query.collapse() {
		return nil
	}
	if input := m.query.key(tea.Key(key)); input.handled {
		if input.changed {
			p.chooseCommand()
		}
		return p.browser.fieldEffect(&m.query, input)
	}
	rows, _ := p.commandMatches()
	i := slices.IndexFunc(rows, func(c passageCommand) bool { return c.id == m.choice })
	switch key.String() {
	case "esc", "ctrl+c", "ctrl+g":
		p.commandsMenu = nil
	case "enter":
		if i >= 0 {
			return p.runCommand(m.choice, m.selectedOffer)
		}
		p.fail("command changed · choose it again")
	case "up", "down":
		if len(rows) > 0 {
			step := 1
			if key.String() == "up" {
				step = -1
			}
			n := max(0, min(len(rows)-1, i+step))
			m.choice, m.selectedOffer = rows[n].id, rows[n].offer
		}
	}
	return nil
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
	case withdrawChord:
		if p.focus == passageEditor && p.child == nil && p.latest.Editor != nil && p.latest.Editor.Pending != "" && !p.latest.Editor.PendingClaimed {
			return true, p.cancelPending()
		}
	case imagePasteChord:
		if p.focus == passageEditor && p.child == nil {
			return true, p.pasteClipboardImage()
		}
	case compactChord:
		return p.focus == passageEditor && p.changeComposerToggle(), nil
	}
	return false, nil
}

func (p *passageView) composerToggle() toggle {
	switch c := p.composerContract().(type) {
	case contractEmpty:
		return c.toggle
	case contractReady:
		return c.toggle
	case contractBlocked:
		return c.toggle
	}
	return 0
}

func (p *passageView) changeComposerToggle() bool {
	switch action := p.composerToggle(); action {
	case toggleKeepFullHistory, toggleCompactFirst:
		p.answerCompaction(action == toggleKeepFullHistory)
	case toggleCancelFresh:
		p.disarmFresh(p.freshArm())
		p.sendAfterEdit = nil
	default:
		return false
	}
	return true
}
