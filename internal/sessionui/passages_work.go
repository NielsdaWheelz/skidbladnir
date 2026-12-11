package sessionui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
)

type passageWorkRow struct {
	work  api.ReviewWork
	depth int
}

type passageWorkPanel struct {
	destination         string
	target              api.ReviewTarget
	epoch, id, detail   string
	controls, forkTrust bool
	formOnly            bool
	offer               *api.ReviewAvailableAction
	confirm             *passageWorkConfirmation
	limits              []string
	top                 int
	hits                map[int]func() tea.Cmd
}

type passageFeedbackDraft struct {
	Text     string `json:"text"`
	Note     bool   `json:"note,omitempty"`
	Revision int64  `json:"revision,omitempty"`
}

type passageWorkConfirmation struct {
	feedback  *passageFeedbackDraft
	offer     api.ReviewAvailableAction
	target    api.ReviewTarget
	epoch     string
	form      passageActionForm
	queueBase string
	queue     *passageQueueContents
	queueID   string
}

type passageWorkReceipt struct {
	Destination string                `json:"destination,omitempty"`
	Label       string                `json:"label,omitempty"`
	Feedback    *passageFeedbackDraft `json:"feedback,omitempty"`
	ID          string                `json:"id"`
	Target      api.ReviewTarget      `json:"target"`
	Epoch       string                `json:"epoch"`
	Action      api.ReviewAction      `json:"action"`
}

type passageWorkResult struct {
	statusOperation
	view    *passageView
	id      string
	receipt api.ReviewReceipt
	err     error
	refused string
}

func passageWorkRows(work []api.ReviewWork) []passageWorkRow {
	byID := make(map[string]int, len(work))
	byParent := make(map[string][]api.ReviewWork)
	for _, row := range work {
		byID[row.ID]++
		byParent[row.ParentID] = append(byParent[row.ParentID], row)
	}
	var rows []passageWorkRow
	seen := make(map[string]bool, len(work))
	var visit func(api.ReviewWork, int)
	visit = func(row api.ReviewWork, depth int) {
		if row.ID == "" || byID[row.ID] != 1 || seen[row.ID] {
			return
		}
		seen[row.ID] = true
		rows = append(rows, passageWorkRow{row, depth})
		for _, child := range byParent[row.ID] {
			visit(child, depth+1)
		}
	}
	for _, row := range work {
		if row.ParentID == "" || byID[row.ParentID] != 1 {
			visit(row, 0)
		}
	}
	for _, row := range work {
		visit(row, 0)
	}
	return rows
}

func workInspectionLines(inspection *api.ReviewWorkInspection, width int) []string {
	var lines []string
	add := func(text string) {
		for line := range strings.SplitSeq(text, "\n") {
			lines = append(lines, strings.Split(ansi.Hardwrap(displaytext.SingleLine(line), width, true), "\n")...)
		}
	}
	section := func(title string, entries ...string) {
		added := false
		for _, entry := range entries {
			if entry == "" {
				continue
			}
			if !added {
				add("\n" + title)
				added = true
			}
			add(entry)
		}
	}
	row := func(work api.ReviewInspectedWork) {
		label := work.Label
		if label == "" {
			label = work.Kind
		}
		add(label + " · " + work.ID + " · " + work.State)
		if work.ParentID != "" {
			add("  parent " + work.ParentID)
		}
		if work.NativeID != "" && work.NativeID != work.ID {
			add("  native id " + work.NativeID)
		}
		if work.Detail != "" {
			add(work.Detail)
		}
		if work.Output != "" {
			add(work.Output)
		}
	}
	row(inspection.Work[0])
	if inspection.ArchiveID != "" {
		add("archive " + inspection.ArchiveID)
	}
	section("script", inspection.Script)
	section("result", inspection.Result)
	section("error", inspection.Error)
	section("log", inspection.Logs...)
	if len(inspection.Work) > 1 {
		add("\nmembers")
		for _, member := range inspection.Work[1:] {
			row(member)
		}
	}
	section("omissions", inspection.Omissions...)
	return lines
}

func rootStop(page api.ReviewPage, offer api.ReviewAvailableAction) bool {
	return page.Target != nil && offer.Target != "" && (offer.Operation == "session.interrupt" && offer.Target == page.Target.Thread || offer.Operation == "work.stop" && offer.Target == page.CurrentRoot)
}

func (p *passageView) workKey(event tea.KeyPressMsg) tea.Cmd {
	key := event.String()
	panel := p.work
	if fork := p.local.Fork; panel.forkTrust && fork != nil && fork.Trust != nil && !fork.Opening {
		switch key {
		case "esc":
			panel.forkTrust, panel.top = false, 0
		case "up":
			panel.top = max(0, panel.top-1)
		case "down":
			panel.top++
		case "y":
			if fork.Trust.State == "needs_approval" {
				return p.checkForkWorkspace(fork, true)
			}
		case "enter":
			if fork.Trust.State == "unknown" {
				return p.checkForkWorkspace(fork, false)
			}
			if fork.Trust.ready() {
				return p.openFork()
			}
		}
		return nil
	}
	if key != "esc" && key != "ctrl+c" && panel.confirm != nil && panel.confirm.queue != nil && panel.confirm.queue.staging {
		return nil
	}
	if confirm := panel.confirm; confirm != nil && (key == "esc" || key == "ctrl+c") {
		form, offer := &confirm.form, confirm.inputOffer()
		if key == "esc" {
			if v := form.currentTextSlot(offer); v != nil && v.input.collapse() {
				p.browser.selectField(nil)
				return nil
			}
		} else if confirm.queue != nil && confirm.queue.staging {
			p.receipt("esc closes")
			return nil
		} else if form.clearText(offer) {
			p.browser.selectField(nil)
			p.receipt("cleared · cmd+z restores")
			return nil
		} else if form.hasText(offer) || confirm.queue != nil && len(confirm.queue.added) != 0 {
			p.receipt("esc closes")
			return nil
		}
	}
	if key == "esc" || key == "ctrl+c" {
		p.cancelScroll()
		p.windowGeneration++
		if panel.formOnly {
			p.work = nil
		} else if panel.confirm != nil {
			panel.confirm = nil
		} else if panel.detail != "" {
			panel.detail, panel.top = "", 0
		} else if panel.controls {
			panel.controls, panel.offer = false, nil
		} else {
			p.work = nil
		}
		return nil
	}
	if panel.confirm != nil {
		confirm := panel.confirm
		if !p.workScope(confirm.target, confirm.epoch) || !slices.ContainsFunc(p.latest.AvailableActions, func(o api.ReviewAvailableAction) bool { return reflect.DeepEqual(o, confirm.offer) }) {
			confirm.form.problem = "control changed · esc to return and choose again"
			return nil
		}
		if key == "ctrl+p" {
			if link := signInURL(confirm.offer); link != "" {
				return terminalClipboard(link, p.browser.status.beginEffect(), "sign-in link")
			}
		}
		if confirm.queue != nil {
			switch key {
			case attachmentChord:
				p.attachmentPicker = &passageAttachmentPicker{queue: confirm}
				if len(p.attachmentTypes("queue")) > 0 {
					p.attachmentPicker.choices = []string{"attach"}
				}
				return nil
			case "ctrl+k", "alt+k":
				if p.canReferenceThreads() {
					p.threadPicker = &passageThreadPicker{queue: confirm, target: confirm.target, epoch: confirm.epoch, environment: p.latest.EnvironmentID}
					return p.searchThreadPicker()
				}
				return nil
			case "enter":
				return p.askQueueEdit(confirm)
			}
		}
		if confirm.offer.Operation == "queue.edit" && confirm.queueBase == "" {
			return nil
		}
		if key == "enter" {
			args, problem := confirm.form.arguments(confirm.offer)
			if problem.text != "" {
				confirm.form.problem = problem.text
				return nil
			}
			panel.confirm = nil
			return p.confirmWork(*confirm, args)
		}
		if editor, input := confirm.form.edit(confirm.inputOffer(), event); editor != nil && input.handled {
			return p.browser.fieldEffect(editor, input)
		}
		p.browser.selectField(nil)
		return nil
	}
	if key == "r" && p.local.WorkReceipt != nil {
		return p.checkControl()
	}
	if key == "o" && p.local.Fork != nil {
		fork := p.local.Fork
		if fork.Conversation.Provider == "Claude" && !fork.Opening {
			panel.forkTrust, panel.top = true, 0
			if fork.Trust != nil {
				return nil
			}
		}
		return p.openFork()
	}
	if panel.detail != "" {
		if step := pageReadStep(key, p.height-pageBody); step != 0 {
			last := max(0, len(p.workDetailPage().rows)-1)
			panel.top = min(max(0, min(panel.top, last)+step), last)
		}
		return nil
	}
	if !p.workScope(panel.target, panel.epoch) {
		return nil
	}
	if panel.controls {
		offers := p.workOffers(panel.id)
		at := slices.IndexFunc(offers, func(o api.ReviewAvailableAction) bool {
			return panel.offer != nil && reflect.DeepEqual(*panel.offer, o)
		})
		switch key {
		case "up", "down":
			if len(offers) > 0 {
				if at < 0 {
					at = 0
				} else if key == "up" {
					at = max(0, at-1)
				} else {
					at = min(at+1, len(offers)-1)
				}
				panel.offer = &offers[at]
			}
		case "left":
			panel.controls, panel.offer = false, nil
		case "enter":
			if at >= 0 {
				return p.openOfferedAction(offers[at])
			}
			p.workNotice, p.workNoticeFailed = "control changed · select it again", true
		}
		return nil
	}
	rows := p.destinationRows()
	at := slices.IndexFunc(rows, func(r passageWorkRow) bool { return r.work.ID == panel.id })
	switch key {
	case "up", "down":
		if len(rows) > 0 {
			if at < 0 {
				at = 0
			} else if key == "up" {
				at = max(0, at-1)
			} else {
				at = min(at+1, len(rows)-1)
			}
			panel.id = rows[at].work.ID
		}
	case "enter":
		if at >= 0 {
			return p.activateWorkRow(rows[at])
		}
	case "right":
		if at >= 0 {
			p.chooseControls()
		}
	}
	return nil
}

func (p *passageView) activateWorkRow(row passageWorkRow) tea.Cmd {
	panel := p.work
	if panel == nil || !p.workScope(panel.target, panel.epoch) {
		return nil
	}
	current := p.destinationRows()
	if !slices.ContainsFunc(current, func(r passageWorkRow) bool { return r.work.ID == row.work.ID && r.work.Kind == row.work.Kind }) {
		return nil
	}
	panel.id = row.work.ID
	if panel.destination == "tasks" && (taskWorkKind(row.work.Kind) || row.work.Kind == "turn") {
		return p.inspectTask(panel.target, panel.epoch, row.work.ID)
	}
	if row.work.Kind == "goal" {
		panel.detail, panel.top = "goal", 0
		return nil
	}
	p.chooseControls()
	return nil
}

func (p *passageView) workPointer(event tea.MouseMsg) tea.Cmd {
	panel := p.work
	if panel == nil {
		return nil
	}
	pos := event.Mouse()
	if pos.X < p.startX || pos.X >= p.startX+p.textW {
		return nil
	}
	if click, ok := event.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft {
		if press := p.clickedWork; press != nil {
			p.clickedWork = nil
			return press()
		}
	}
	if wheel, ok := event.(tea.MouseWheelMsg); ok {
		switch wheel.Button {
		case tea.MouseWheelUp:
			return p.workKey(tea.KeyPressMsg{Code: tea.KeyUp})
		case tea.MouseWheelDown:
			return p.workKey(tea.KeyPressMsg{Code: tea.KeyDown})
		}
	}
	return nil
}

func (p *passageView) confirmWork(confirm passageWorkConfirmation, args api.ReviewArguments) tea.Cmd {
	page := p.latest
	if !p.workCurrent || page.Target == nil || page.Epoch == "" || page.Epoch != confirm.epoch || *page.Target != confirm.target ||
		page.Target.Session != p.ref.SessionRef() || page.Target.PaneID != p.ref.PaneID ||
		!slices.ContainsFunc(page.AvailableActions, func(offer api.ReviewAvailableAction) bool {
			return reflect.DeepEqual(offer, confirm.offer)
		}) {
		p.workNotice, p.workNoticeFailed = "control changed · choose it again", true
		return nil
	}
	if p.local.WorkReceipt != nil {
		p.workNotice, p.workNoticeFailed = "check the previous control result first", true
		return nil
	}
	if confirm.offer.Operation == "queue.edit" {
		args["base_sha256"], _ = json.Marshal(confirm.queueBase)
	}
	action := api.ReviewAction{Operation: confirm.offer.Operation, TargetID: confirm.offer.Target, Arguments: args}
	if confirm.queueID != "" {
		return p.submitWorkReceipt(&passageWorkReceipt{ID: confirm.queueID, Target: confirm.target, Epoch: confirm.epoch, Action: action})
	}
	return p.startConfirmedWork(confirm.target, confirm.epoch, action, confirm.feedback)
}

func (p *passageView) startWorkControl(target api.ReviewTarget, epoch string, action api.ReviewAction) tea.Cmd {
	return p.submitWorkReceipt(&passageWorkReceipt{ID: newUUID(), Target: target, Epoch: epoch, Action: action})
}

func (p *passageView) startConfirmedWork(target api.ReviewTarget, epoch string, action api.ReviewAction, feedback *passageFeedbackDraft) tea.Cmd {
	return p.submitWorkReceipt(&passageWorkReceipt{ID: newUUID(), Target: target, Epoch: epoch, Action: action, Feedback: feedback})
}

func (p *passageView) submitWorkReceipt(pending *passageWorkReceipt) tea.Cmd {
	if p.local.WorkReceipt != nil {
		p.workNotice, p.workNoticeFailed = "a control is waiting · check result", true
		return nil
	}
	for _, offer := range p.latest.AvailableActions {
		if pending.Action.Operation == offer.Operation && pending.Action.TargetID == offer.Target {
			pending.Destination, pending.Label = workDestination(p.latest, offer), actionOfferLabel(offer)
			break
		}
	}
	if verb := pendingControlVerb(pending.Action.Operation); verb != "" {
		pending.Label = verb
	}
	p.local.WorkReceipt = pending
	if isMCPCallback(pending.Action.Operation) {
		// Recovery reads the receipt by id. Only the live submission needs the code.
		saved := *pending
		saved.Action.Arguments = nil
		p.local.WorkReceipt = &saved
	}
	if !p.persist() {
		p.local.WorkReceipt = nil
		p.workNotice, p.workNoticeFailed = p.resultText()
		return nil
	}
	return p.workRequest(pending, true)
}

func (p *passageView) workRequest(pending *passageWorkReceipt, submit bool) tea.Cmd {
	if p.workBusy {
		return nil
	}
	p.workBusy = true
	p.workNotice, p.workNoticeFailed = "checking control receipt…", false
	if submit {
		p.workNotice, p.workNoticeFailed = "submitting control…", false
	}
	operation := p.browser.status.begin()
	p.workOperation = operation
	return func() tea.Msg {
		method := http.MethodGet
		var body any
		if submit {
			method = http.MethodPut
			body = map[string]any{
				"sessionProtocol": api.ManagedSessionProtocol,
				"target":          pending.Target,
				"epoch":           pending.Epoch,
				"action":          pending.Action,
			}
		}
		var receipt api.ReviewReceipt
		path := "/v1/review-input/" + pending.ID
		err := p.client.Review(p.ctx, pending.Target.Session.Machine, method, path, body, &receipt)
		var failure *fleetclient.Failure
		result := passageWorkResult{statusOperation: operation, view: p, id: pending.ID}
		if submit && errors.As(err, &failure) {
			rejected := failure.Dispatch == "not_sent"
			if failure.Dispatch == "unknown" || failure.Code == "InvalidRequest" || failure.Code == "ReviewStale" {
				// The gateway maps both a stored refusal and a rejection before admission
				// to these errors. Only the original write can establish no dispatch.
				err = p.client.Review(p.ctx, pending.Target.Session.Machine, http.MethodGet, path, nil, &receipt)
				var lookup *fleetclient.Failure
				rejected = rejected && errors.As(err, &lookup) && lookup.Code == "ReviewNotFound"
			}
			if rejected {
				result.refused = defaultLabel(failure.Message, failure.Code)
			}
		}
		result.receipt, result.err = receipt, err
		return result
	}
}

func pendingControlVerb(operation string) string {
	switch operation {
	case "queue.recall":
		return "recall"
	case "queue.remove":
		return "remove"
	case "work.stop":
		return "stop"
	case "draft.restore":
		return "restore"
	default:
		return ""
	}
}

func (p *passageView) settleWork(result passageWorkResult) tea.Cmd {
	pending := p.local.WorkReceipt
	if result.view != p || pending == nil || pending.ID != result.id {
		return nil
	}
	defer func() {
		summary := p.workNotice
		failed := p.workNoticeFailed
		if pending.ID == p.stopID {
			if p.local.WorkReceipt != nil {
				summary, failed = p.stopLabel("stop unconfirmed · check result"), true
			} else {
				p.stopID = ""
				if result.receipt.State == "applied" {
					summary, failed = p.stopLabel("interrupt sent"), false
				} else {
					summary = p.stopLabel(summary)
				}
			}
		}
		p.result(summary, failed)
	}()
	p.workBusy = false
	p.workNoticeFailed = true
	receipt := result.receipt
	operation := pending.Action.Operation
	verb := pendingControlVerb(operation)
	unconfirmed := defaultLabel(verb, "control") + " · unconfirmed · ctrl+g check-control"
	if result.refused != "" {
		p.local.WorkReceipt = nil
		p.workNotice = defaultLabel(verb, "control") + " refused · " + displaytext.SingleLine(result.refused)
		if !p.persist() {
			p.local.WorkReceipt = pending
			p.workNotice += " · could not save the refusal"
		}
		return nil
	}
	if result.err != nil || receipt.ActionID != result.id || receipt.Target != pending.Target || receipt.Epoch != pending.Epoch {
		p.workNotice = unconfirmed
		return nil
	}
	switch receipt.State {
	case "applied", "refused", "failed", "interrupted", "invalid", "conflict":
		p.workNoticeFailed = receipt.State != "applied"
		if operation == "session.interrupt" {
			operation = "interrupt current turn"
		}
		if operation == "message.edit" && receipt.State == "applied" {
			p.workNotice = "chat rewound · prompt in draft"
			if !p.note {
				p.focus = passageEditor
			}
		} else if operation == "queue.recall" && receipt.State == "applied" {
			p.workNotice = "recalled to draft"
			switch receipt.Reason {
			case "note_kept":
				p.workNotice = "recalled to pending"
			case "draft_kept":
				p.workNotice = "recalled input kept · draft changed"
			}
		} else if (operation == "queue.recall" || operation == "draft.restore") && receipt.Reason == "draft_occupied" {
			p.workNotice = "draft has text · send or stash it first"
		} else if operation == "queue.remove" && receipt.State == "applied" {
			p.workNotice = "removed from queue"
		} else if operation == "work.stop" && receipt.State == "applied" {
			p.workNotice = "stop sent"
		} else if operation == "draft.restore" && receipt.State == "applied" {
			p.workNotice = "recalled input restored"
		} else if operation == "plan.save" && receipt.State == "applied" {
			p.workNotice = "saved plan to " + displaytext.SingleLine(receipt.NativeID)
		} else if operation == api.ReviewWorkspaceEditorOperation && receipt.Reason != "" {
			p.workNotice = displaytext.SingleLine(receipt.Reason)
		} else if receipt.State == "applied" && operation == "feedback.upload" {
			p.workNotice = "feedback sent to OpenAI · thread id " + displaytext.SingleLine(receipt.NativeID)
		} else if operation == "feedback.upload" && receipt.Reason == "native_action_partial" {
			p.workNotice = "report received · some diagnostics failed · thread id " + displaytext.SingleLine(receipt.NativeID)
		} else if receipt.State == "applied" && receipt.Reason == "claude_diagnostic_started" {
			p.workNotice = displaytext.NativeActionReason(receipt.Reason)
		} else {
			state := receipt.State
			if verb != "" {
				operation = verb
				switch state {
				case "invalid":
					state = "rejected"
				case "conflict":
					state = "refused"
				}
			}
			p.workNotice = operation + " " + state
			if receipt.Reason != "" {
				p.workNotice += " · " + displaytext.NativeActionReason(receipt.Reason)
			}
		}
		fork := p.local.Fork
		if opened := forkResult(pending, receipt, p.cwd); opened != nil {
			p.local.Fork = opened
		}
		p.local.WorkReceipt = nil
		if !p.persist() {
			p.local.Fork = fork
			p.local.WorkReceipt = pending
			p.workNotice += " · could not save control receipt"
			p.workNoticeFailed = true
		} else if src := pending.Feedback; src != nil && p.note == src.Note && p.plainComposerText() == src.Text &&
			(src.Note || p.latest.Editor != nil && p.latest.Editor.Revision == src.Revision) &&
			(receipt.State == "applied" || receipt.Reason == "native_action_partial" && receipt.NativeID != "") {
			words, _ := p.editorText()
			return p.changeEditor(0, textedit.SegmentsSize(*words), nil)
		}
	default:
		p.workNotice = unconfirmed
		if receipt.State == "unknown" && strings.HasPrefix(receipt.Reason, "project_init_") {
			p.workNotice += " · " + displaytext.NativeActionReason(receipt.Reason)
		}
		if receipt.State == "unknown" && pending.Action.Operation == "claude.background.fork" && api.ValidUUID(receipt.SavedForkRoot) {
			writer := "writer unconfirmed"
			if receipt.Reason == "background_writer_not_started" {
				writer = displaytext.NativeActionReason(receipt.Reason)
			}
			p.workNotice = "saved fork " + receipt.SavedForkRoot + " · " + writer + " · check result"
		}
	}
	return nil
}

// Put a distinguishing part of the native id within the visible line even for
// long titles. The actual selection and its receipt always use the full id.
func (p *passageView) taskLabel(label, id string) string {
	name := []rune(displaytext.SingleLine(id))
	n := min(8, len(name))
	for _, row := range p.latest.Work {
		if row.ID == id {
			continue
		}
		other := displaytext.SingleLine(row.ID)
		for n < len(name) && strings.HasSuffix(other, string(name[len(name)-n:])) {
			n++
		}
	}
	idLabel := string(name[len(name)-n:])
	if n < len(name) {
		idLabel = "…" + idLabel
	}
	if idLabel == "" {
		return displaytext.SingleLine(label)
	}
	idLabel = ansi.Truncate(idLabel, max(1, p.textW/2), "…")
	return ansi.Truncate(displaytext.SingleLine(label), max(1, p.textW-ansi.StringWidth(idLabel)-3), "…") + " · " + idLabel
}

func (p *passageView) paintWorkQuestion(stage func(int, string)) {
	panel := p.work
	panel.hits = nil
	if fork := p.local.Fork; panel.forkTrust && fork != nil && fork.Trust != nil && !fork.Opening {
		for i, text := range fork.Trust.lines(p.ref.Machine, p.browser.profileIdentity(p.ref.Machine, fork.Trust.Target.Provider, fork.Trust.Target.Profile), "enter opens the conversation result", p.textW, p.height-4, &panel.top) {
			stage(2+i, text)
		}
		p.keysPaint.words = "esc back"
		return
	}
	confirm := panel.confirm
	heading := actionOfferLabel(confirm.offer)
	if panel.destination == "tasks" {
		heading = p.taskLabel(heading, confirm.offer.Target)
	}
	stage(1, displaytext.SingleLine(heading))
	if confirm.offer.Operation == "queue.edit" && confirm.queueBase == "" {
		stage(3, "reading the queued message…")
		p.keysPaint.words = "esc back"
		return
	}
	end := p.height - 3
	if confirm.queue != nil {
		keys := fmt.Sprintf("shift+enter newline · ctrl+o files (%d added)", len(confirm.queue.added))
		if p.canReferenceThreads() {
			keys += " · ctrl+k link a conversation"
		}
		stage(end, keys)
		end--
	}
	form := confirm.form.panel(confirm.inputOffer(), p.textW)
	stage(2, form.title)
	room := max(0, end-4)
	start := max(0, form.cursor-room+1)
	for i, row := range form.rows[start:min(len(form.rows), start+room)] {
		p.panelFieldHits = row.fieldHits(p.panelFieldHits, p.startX, 3+i)
		stage(3+i, p.ground.renderLine(row))
	}
	stage(end-1, form.status)
	p.keysPaint.words = form.hint
	if confirm.queue != nil {
		p.keysPaint.words = "enter review save · tab field · esc back"
	}
}

func (p *passageView) workDetailPage() pageContent {
	panel := p.work
	page := pageContent{title: panel.detail}
	var paragraphs []string
	switch panel.detail {
	case "usage limits":
		paragraphs = panel.limits
	case "goal":
		rows := p.destinationRows()
		if at := slices.IndexFunc(rows, func(row passageWorkRow) bool { return row.work.ID == panel.id && row.work.Kind == "goal" }); at >= 0 {
			goal := rows[at].work
			paragraphs = []string{goal.State, "native goal id", goal.ID, "", goal.Label}
		} else {
			page.empty = "selected goal is no longer listed"
		}
	}
	page.rows = pageTextRows(wrappedParagraphs(paragraphs, p.textW-2))
	return page
}

func (p *passageView) workPage(height int) []line {
	panel := p.work
	panel.hits = nil
	if panel.detail != "" {
		page := p.workDetailPage()
		p.workRecoveryLead(&page)
		cursor, top := pagePosition(page, panel.top, panel.top, height-pageBody)
		p.keysPaint.words = "↑↓ read · esc back"
		return pageFrame(page, cursor, top, p.textW, height)
	}
	page := pageContent{title: map[string]string{"tasks": "tasks", "tools": "tools and settings", "queue": "queued messages"}[panel.destination]}
	if !p.workScope(panel.target, panel.epoch) {
		p.keysPaint.words = "esc back"
		return pageFrame(page, -1, 0, p.textW, height)
	}
	rows := p.destinationRows()
	at := slices.IndexFunc(rows, func(row passageWorkRow) bool { return row.work.ID == panel.id })
	selection := panel.id
	var activate []func() tea.Cmd
	var openActions func() tea.Cmd

	if panel.controls {
		p.keysPaint.words = "↑↓ choose · enter review · esc back"
		if at >= 0 {
			d := rows[at].work
			label := defaultLabel(d.Label, d.Kind)
			if panel.destination == "tasks" {
				label = p.taskLabel(label, d.ID)
			}
			page.title += " · " + displaytext.SingleLine(label)
		}
		page.empty = "no actions available for this item"
		at = -1
		for i, offer := range p.workOffers(panel.id) {
			label := actionOfferLabel(offer)
			if offer.Reason != "" {
				label += " · " + offer.Reason
			} else if !actionFormSupported(offer) && !rootStop(p.latest, offer) {
				label += " · control details unavailable in this client"
			}
			page.rows = append(page.rows, line{{text: displaytext.SingleLine(label)}})
			if panel.offer != nil && reflect.DeepEqual(offer, *panel.offer) {
				at = i
			}
			activate = append(activate, func() tea.Cmd {
				if p.work != panel || !panel.controls || panel.id != selection || !p.workScope(panel.target, panel.epoch) {
					return nil
				}
				return p.openOfferedAction(offer)
			})
		}
	} else {
		p.keysPaint.words = "↑↓ choose · enter actions · esc back"
		if panel.destination == "tasks" {
			p.keysPaint.words = "↑↓ choose · enter inspect · → actions · esc back"
		}
		page.empty = map[string]string{"tasks": "no tasks to show", "tools": "no tools or settings listed", "queue": "no queued messages"}[panel.destination]
		for _, row := range rows {
			label := defaultLabel(row.work.Label, row.work.Kind)
			if row.work.State != "" {
				label += " · " + row.work.State
			}
			label = strings.Repeat("  ", min(row.depth, max(0, p.textW/8))) + displaytext.SingleLine(label)
			if (taskWorkKind(row.work.Kind) || row.work.Kind == "turn") && row.work.ID != "" {
				label = p.taskLabel(label, row.work.ID)
			}
			page.rows = append(page.rows, line{{text: label}})
			activate = append(activate, func() tea.Cmd {
				if p.work != panel || panel.controls || panel.detail != "" {
					return nil
				}
				return p.activateWorkRow(row)
			})
		}
		if at >= 0 && (panel.destination == "tasks" || rows[at].work.Kind == "goal") && len(p.workOffers(selection)) > 0 {
			page.more = map[int][]line{at: {{{text: "→ actions", role: quietRole}}}}
			openActions = func() tea.Cmd {
				if p.work == panel && !panel.controls && panel.detail == "" && panel.id == selection && p.workScope(panel.target, panel.epoch) {
					p.chooseControls()
				}
				return nil
			}
		}
	}

	p.workRecoveryLead(&page)

	top := 0
	if at >= 0 {
		at, top = pagePosition(page, at, 0, height-pageBody)
	}
	for i, apply := range activate {
		y := page.body() + page.lineAt(i) - top
		if y >= page.body() && y < height {
			panel.hits[y] = apply
		}
	}
	if openActions != nil {
		y := page.body() + page.lineAt(at) + 1 - top
		if y >= page.body() && y < height {
			panel.hits[y] = openActions
		}
	}
	return pageFrame(page, at, top, p.textW, height)
}

func (p *passageView) workRecoveryLead(page *pageContent) {
	panel := p.work
	panel.hits = make(map[int]func() tea.Cmd)
	if pending := p.local.WorkReceipt; pending != nil && (pending.Destination == panel.destination || pending.Destination == "") {
		page.lead = line{{text: displaytext.SingleLine("r check result · " + defaultLabel(pending.Label, pending.Action.Operation) + " " + pending.Action.TargetID)}}
		panel.hits[pageBody] = func() tea.Cmd {
			if p.local.WorkReceipt != nil && p.local.WorkReceipt.ID == pending.ID {
				return p.checkControl()
			}
			return nil
		}
	} else if fork := p.local.Fork; fork != nil {
		page.lead = line{{text: "o open conversation result"}}
		panel.hits[pageBody] = func() tea.Cmd {
			if p.local.Fork == fork {
				return p.workKey(tea.KeyPressMsg{Code: 'o'})
			}
			return nil
		}
	}

}
