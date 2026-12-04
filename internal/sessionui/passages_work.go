package sessionui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type passageWorkRow struct {
	work  api.ReviewWork
	depth int
}

type passageWorkPanel struct {
	limits    []string
	id        string
	otherID   string
	inventory bool
	action    int
	detail    string
	top       int
	confirm   *passageWorkConfirmation
	forkTrust bool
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
	Feedback *passageFeedbackDraft `json:"feedback,omitempty"`
	ID       string                `json:"id"`
	Target   api.ReviewTarget      `json:"target"`
	Epoch    string                `json:"epoch"`
	Action   api.ReviewAction      `json:"action"`
}

type passageWorkResult struct {
	view    *passageView
	id      string
	receipt api.ReviewReceipt
	err     error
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

func passageWorkOffers(page api.ReviewPage, id string) []api.ReviewAvailableAction {
	var offers []api.ReviewAvailableAction
	for _, offer := range page.AvailableActions {
		if offer.Target != id || offer.Operation == "direct" || offer.Operation == "queue" || offer.Operation == "plan.save" {
			continue
		}
		if offer.Reason == "" && !rootStop(page, offer) && !actionFormSupported(offer) {
			offer.Reason = "control details unavailable in this client"
		}
		offers = append(offers, offer)
	}
	return offers
}

func (p *passageView) hasWorkPanel() bool {
	return len(p.workRows()) > 0 || len(p.latest.Commands) > 0 || p.local.WorkReceipt != nil || p.local.Fork != nil ||
		p.canReadDiff("workspace-diff") || p.canReadDiff("edits")
}

func (p *passageView) openWork() {
	if p.hasWorkPanel() {
		p.work = &passageWorkPanel{action: -1}
		if rows, _ := p.workLists(); len(rows) > 0 {
			p.work.id = rows[0].work.ID
			preferred := p.latest.CurrentRoot
			if prompts := p.pageInteractions(); len(prompts) > 0 {
				preferred = prompts[0].WorkID
			}
			if slices.ContainsFunc(rows, func(row passageWorkRow) bool { return row.work.ID == preferred }) {
				p.work.id = preferred
			}
		}
		if !p.localUnavailable && p.local.WorkReceipt != nil && p.workNotice == "" {
			p.workNotice = "check control receipt with r"
		}
	}
}

func (p *passageView) workRows() []passageWorkRow {
	rows := passageWorkRows(p.latest.Work)
	if len(passageWorkOffers(p.latest, "")) != 0 {
		rows = append([]passageWorkRow{{work: api.ReviewWork{Label: "session controls"}}}, rows...)
	}
	listed := make(map[string]bool, len(rows))
	for _, row := range rows {
		listed[row.work.ID] = true
	}
	for _, offer := range p.latest.AvailableActions {
		if offer.Target == "" || listed[offer.Target] || offer.Operation == "direct" || offer.Operation == "queue" {
			continue
		}
		listed[offer.Target] = true
		label := "control target"
		if p.latest.Target != nil && offer.Target == p.latest.Target.Thread {
			label = "conversation controls"
		} else if isMCPCallback(offer.Operation) || offer.Operation == "claude.mcp.oauth.start" || offer.Operation == "codex.mcp.oauth.start" {
			label = actionOfferLabel(offer)
		} else if offer.Label != "" {
			label = offer.Label
		}
		rows = append(rows, passageWorkRow{work: api.ReviewWork{ID: offer.Target, Label: label}})
	}
	return rows
}

// Return the displayed list and its alternate. Only known registrations and
// their settings are inventory. A live request or child keeps its parent in work.
func (p *passageView) workLists() (work, inventory []passageWorkRow) {
	rows := p.workRows()
	settings := make(map[string]bool)
	keep := map[string]bool{"": true, p.latest.CurrentRoot: true}
	if p.latest.Target != nil {
		keep[p.latest.Target.Thread] = true
	}
	for _, request := range p.pageInteractions() {
		keep[request.WorkID] = true
	}
	for _, offer := range p.latest.AvailableActions {
		switch offer.Operation {
		case "input.skill", "skills.update", "app.enabled", "plugin.install", "plugin.uninstall", "plugin.enabled",
			"hooks.enabled", "mcp.enabled", "mcp.remove", "preset.run", "preset.command", "preset.clear":
			settings[offer.Target] = true
		default:
			keep[offer.Target] = true
		}
	}
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i].work
		passive := false
		switch row.Kind {
		case "skill":
			passive = row.State == "enabled" || row.State == "disabled"
		case "plugin", "app":
			passive = row.State == "installed" || row.State == "available" || row.State == "configured"
		case "hook":
			passive = row.State == "trusted" || row.State == "disabled"
		case "mcp":
			passive = row.State == "configured" || row.State == "disabled"
		case "preset":
			passive = row.State == "saved"
		case "":
			passive = settings[row.ID]
		}
		if !passive || keep[row.ID] {
			keep[row.ID], keep[row.ParentID] = true, true
		}
	}
	for _, row := range rows {
		if keep[row.work.ID] {
			work = append(work, row)
		} else {
			inventory = append(inventory, row)
		}
	}
	if p.work != nil && p.work.inventory {
		return inventory, work
	}
	return work, inventory
}

func (panel *passageWorkPanel) switchWorkList(other []passageWorkRow) {
	panel.id, panel.otherID = panel.otherID, panel.id
	if len(other) > 0 && !slices.ContainsFunc(other, func(row passageWorkRow) bool { return row.work.ID == panel.id }) {
		panel.id = other[0].work.ID
	}
	panel.inventory, panel.action = !panel.inventory, -1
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
	if panel.confirm != nil && panel.confirm.queue != nil && panel.confirm.queue.staging {
		return nil
	}
	if key == "esc" || key == "alt+w" {
		p.windowGeneration++
		if panel.confirm != nil {
			panel.confirm = nil
		} else if panel.detail != "" {
			panel.detail, panel.top = "", 0
		} else if panel.inventory && key == "esc" {
			_, other := p.workLists()
			panel.switchWorkList(other)
		} else {
			p.work = nil
		}
		return nil
	}
	if panel.confirm != nil {
		confirm := panel.confirm
		if key == "ctrl+y" {
			if link := signInURL(confirm.offer); link != "" {
				return tea.SetClipboard(link)
			}
		}
		if confirm.queue != nil {
			switch key {
			case "alt+f":
				p.attachmentPicker = &passageAttachmentPicker{queue: confirm}
				if len(p.attachmentTypes("queue")) > 0 {
					p.attachmentPicker.choices = []string{"attach"}
				}
				return nil
			case "alt+k":
				if p.canReferenceThreads() {
					p.threadPicker = &passageThreadPicker{queue: confirm, target: confirm.target, epoch: confirm.epoch, environment: p.latest.EnvironmentID}
					return p.searchThreadPicker()
				}
				return nil
			case "enter":
				return p.saveQueueEdit(confirm)
			}
		}
		if confirm.offer.Operation == "queue.edit" {
			if confirm.queueBase == "" {
				return nil
			}
			if key == "alt+enter" {
				confirm.form.insert(confirm.inputOffer(), "\n")
				return nil
			}
		}
		if key == "enter" {
			args, problem := confirm.form.arguments(confirm.offer)
			if problem != "" {
				confirm.form.problem = problem
				return nil
			}
			panel.confirm = nil
			return p.confirmWork(*confirm, args)
		}
		confirm.form.edit(confirm.inputOffer(), event)
		return nil
	}
	if key == "r" && p.local.WorkReceipt != nil {
		return p.workRequest(p.local.WorkReceipt, false)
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
		switch key {
		case "c":
			if panel.detail == "commands" {
				panel.detail, panel.top = "", 0
			}
		case "up":
			panel.top = max(0, panel.top-1)
		case "down":
			panel.top++
		case "pgup":
			panel.top = max(0, panel.top-max(1, p.height-6))
		case "pgdown":
			panel.top += max(1, p.height-6)
		}
		return nil
	}
	rows, other := p.workLists()
	id := panel.id
	offers := passageWorkOffers(p.latest, id)
	if !slices.ContainsFunc(rows, func(row passageWorkRow) bool { return row.work.ID == id }) {
		offers = nil
	}
	switch key {
	case "v":
		if panel.inventory || len(other) > 0 {
			panel.switchWorkList(other)
		}
	case "i":
		if !slices.ContainsFunc(p.answerPanels(), func(q api.ReviewInteraction) bool { return q.WorkID == id }) {
			id = "" // Open the current request when the selected row has none.
		}
		p.showInteraction(id)
	case "c":
		if len(p.latest.Commands) > 0 {
			panel.detail, panel.top = "commands", 0
		}
	case "d":
		at := slices.IndexFunc(rows, func(row passageWorkRow) bool {
			return row.work.ID == id && row.work.Kind != ""
		})
		if at >= 0 && rows[at].work.Kind == "goal" {
			panel.detail, panel.top = "goal", 0
		} else if at >= 0 && p.latest.Conversation != nil && p.latest.Epoch != "" {
			p.notice = "reading work output…"
			p.windowGeneration++
			return tea.Batch(p.cancelSeek(), p.readScoped(passageWorkLatest, "", nil, id))
		}
	case "g", "alt+d":
		return p.openPassageDiff("workspace-diff", api.ReviewWork{})
	case "alt+e":
		return p.openPassageDiff("edits", api.ReviewWork{})
	case "e":
		for _, row := range rows {
			if row.work.ID == id && hasWorkEdits(row.work) {
				return p.openPassageDiff("edits", row.work)
			}
		}
	case "up", "down":
		if len(rows) == 0 {
			return nil
		}
		index := slices.IndexFunc(rows, func(row passageWorkRow) bool { return row.work.ID == id })
		if index < 0 {
			index = 0
		} else if key == "up" {
			index = max(0, index-1)
		} else {
			index = min(len(rows)-1, index+1)
		}
		panel.id, panel.action = rows[index].work.ID, -1
	case "left":
		panel.action = max(-1, panel.action-1)
	case "right":
		panel.action = min(len(offers)-1, panel.action+1)
	case "enter":
		if panel.action < 0 || panel.action >= len(offers) || p.latest.Target == nil || !p.workCurrent {
			return nil
		}
		offer := offers[panel.action]
		if offer.Reason == "" {
			if rootStop(p.latest, offer) {
				return p.stopTurn()
			}
			panel.confirm = &passageWorkConfirmation{offer: offer, target: *p.latest.Target, epoch: p.latest.Epoch}
			if offer.Operation == "queue.edit" {
				return p.readScoped(passageQueueEdit, "", nil, offer.Target)
			}
		}
	}
	return nil
}

func (p *passageView) confirmWork(confirm passageWorkConfirmation, args api.ReviewArguments) tea.Cmd {
	page := p.latest
	if !p.workCurrent || page.Target == nil || page.Epoch == "" || page.Epoch != confirm.epoch || *page.Target != confirm.target ||
		page.Target.Session != p.ref.SessionRef() || page.Target.PaneID != p.ref.PaneID ||
		confirm.offer.Target != "" && !slices.ContainsFunc(p.workRows(), func(row passageWorkRow) bool { return row.work.ID == confirm.offer.Target }) ||
		!slices.ContainsFunc(page.AvailableActions, func(offer api.ReviewAvailableAction) bool {
			return reflect.DeepEqual(offer, confirm.offer)
		}) {
		p.workNotice = "control changed · review work again"
		return nil
	}
	if p.local.WorkReceipt != nil {
		p.workNotice = "check the previous control receipt with r"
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
		p.workNotice = "a control is pending · r checks its receipt"
		return nil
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
		p.workNotice = p.notice
		return nil
	}
	return p.workRequest(pending, true)
}

func (p *passageView) workRequest(pending *passageWorkReceipt, submit bool) tea.Cmd {
	if p.workBusy {
		return nil
	}
	p.workBusy = true
	p.workNotice = "checking control receipt…"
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
		if submit && errors.As(err, &failure) &&
			(failure.Dispatch == "unknown" || failure.Code == "InvalidRequest" || failure.Code == "ReviewStale") {
			// A lost response or a mapped provider rejection can leave a durable receipt.
			err = p.client.Review(p.ctx, pending.Target.Session.Machine, http.MethodGet, path, nil, &receipt)
		}
		return passageWorkResult{p, pending.ID, receipt, err}
	}
}

func (p *passageView) settleWork(result passageWorkResult) tea.Cmd {
	pending := p.local.WorkReceipt
	if result.view != p || pending == nil || pending.ID != result.id {
		return nil
	}
	if pending.Action.Operation == "message.edit" {
		defer func() { p.notice = p.workNotice }()
	}
	if pending.ID == p.stopID {
		defer func() {
			if p.local.WorkReceipt != nil {
				p.notice = p.stopLabel("stop unconfirmed · ctrl+c opens work to check")
				return
			}
			p.stopID = ""
			if result.receipt.State == "applied" {
				if p.notice == p.stopLabel("stopping") || p.notice == p.stopLabel("stop unconfirmed · ctrl+c opens work to check") {
					p.notice = ""
				}
				p.stopReceipt = actionCaption{text: p.stopLabel("stopped"), expires: p.now().Add(2 * time.Second)}
			} else {
				p.notice = p.stopLabel(p.workNotice)
			}
		}()
	}
	p.workBusy = false
	receipt := result.receipt
	if result.err != nil || receipt.ActionID != result.id || receipt.Target != pending.Target || receipt.Epoch != pending.Epoch {
		p.workNotice = "control outcome unknown · r checks receipt"
		return nil
	}
	switch receipt.State {
	case "applied", "refused", "failed", "interrupted", "invalid", "conflict":
		operation := pending.Action.Operation
		if operation == "session.interrupt" {
			operation = "interrupt current turn"
		}
		if operation == "message.edit" && receipt.State == "applied" {
			p.workNotice = "chat rewound · prompt in draft"
			p.focus, p.note = passageEditor, false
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
			p.workNotice = operation + " " + receipt.State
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
		} else if src := pending.Feedback; src != nil && p.note == src.Note && p.plainComposerText() == src.Text &&
			(src.Note || p.latest.Editor != nil && p.latest.Editor.Revision == src.Revision) &&
			(receipt.State == "applied" || receipt.Reason == "native_action_partial" && receipt.NativeID != "") {
			words, _ := p.editorText()
			return p.changeEditor(0, passageDraftSize(*words), nil)
		}
	default:
		p.workNotice = "control outcome " + displaytext.SingleLine(receipt.State) + " · r checks receipt"
		if receipt.State == "unknown" && strings.HasPrefix(receipt.Reason, "project_init_") {
			p.workNotice += " · " + displaytext.NativeActionReason(receipt.Reason)
		}
		if receipt.State == "unknown" && pending.Action.Operation == "claude.background.fork" && api.ValidUUID(receipt.SavedForkRoot) {
			writer := "writer unconfirmed"
			if receipt.Reason == "background_writer_not_started" {
				writer = displaytext.NativeActionReason(receipt.Reason)
			}
			p.workNotice = "saved fork " + receipt.SavedForkRoot + " · " + writer + " · r checks receipt"
		}
	}
	return nil
}

func (p *passageView) paintWork(stage func(int, string)) {
	panel := p.work
	if fork := p.local.Fork; panel.forkTrust && fork != nil && fork.Trust != nil && !fork.Opening {
		for i, text := range fork.Trust.lines(p.ref.Machine, "enter opens the conversation result", p.textW, p.height-4, &panel.top) {
			stage(2+i, text)
		}
		if p.workNotice != "" {
			stage(p.height-1, displaytext.SingleLine(p.workNotice))
		}
		return
	}
	rows, other := p.workLists()
	heading := "work"
	if panel.inventory {
		heading = "tools & settings"
	}
	if panel.detail == "" && panel.confirm == nil {
		switch {
		case panel.inventory:
			heading += " · esc back to work"
		case len(other) > 0:
			heading += " · v tools & settings · esc to draft"
		default:
			heading += " · esc returns to draft"
		}
	}
	stage(1, heading)
	end := p.height - 3
	reserve := end - 2
	workAt := slices.IndexFunc(rows, func(row passageWorkRow) bool { return row.work.ID == panel.id })
	if panel.confirm != nil {
		if panel.confirm.queue != nil {
			stage(end, fmt.Sprintf("alt+f files (%d added) · alt+k link a conversation", len(panel.confirm.queue.added)))
			end--
		}
		panel.confirm.form.paint(panel.confirm.inputOffer(), stage, end, p.textW)
	} else if panel.detail != "" {
		var paragraphs []string
		if panel.detail == "usage limits" {
			stage(2, "usage limits")
			paragraphs = panel.limits
		} else if panel.detail == "goal" {
			stage(2, "goal")
			if workAt >= 0 && rows[workAt].work.Kind == "goal" {
				goal := rows[workAt].work
				paragraphs = []string{goal.State, "native goal id", goal.ID, "", goal.Label}
			} else {
				paragraphs = []string{"selected goal is no longer listed"}
			}
		} else {
			stage(2, "native commands and skills")
			for _, command := range p.latest.Commands {
				label := command.Name
				if command.ArgumentHint != "" {
					label += " " + command.ArgumentHint
				}
				paragraphs = append(paragraphs, label)
				if command.Description != "" {
					paragraphs = append(paragraphs, "  "+command.Description)
				}
			}
			if len(paragraphs) == 0 {
				paragraphs = []string{"native command discovery unavailable"}
			}
		}
		output := wrappedParagraphs(paragraphs, p.textW)
		height := max(1, end-3)
		panel.top = min(panel.top, max(0, len(output)-height))
		for i, line := range output[panel.top:min(len(output), panel.top+height)] {
			stage(3+i, line)
		}
		stage(end, "↑↓ scroll · esc back")
	} else {
		visible := max(1, min(len(rows), reserve-3))
		first := max(0, workAt-visible+1)
		if len(rows) == 0 {
			if panel.inventory {
				stage(2, "no tools or settings listed")
			} else {
				stage(2, "no work listed")
			}
		}
		for i, row := range rows[first:min(len(rows), first+visible)] {
			prefix := "  "
			if row.work.ID == panel.id {
				prefix = "› "
			}
			label := row.work.Kind
			if row.work.Label != "" {
				label = row.work.Label
			}
			if row.work.State != "" {
				label = row.work.State + " · " + label
			}
			text := prefix + strings.Repeat("  ", min(row.depth, max(0, p.textW/8))) + label
			if row.work.ID != "" && row.work.Kind != "queued input" && !strings.HasSuffix(" "+label, " "+row.work.ID) {
				text += " · " + row.work.ID
			}
			if slices.ContainsFunc(p.pageInteractions(), func(prompt api.ReviewInteraction) bool { return prompt.WorkID == row.work.ID }) {
				text += " · request"
			}
			if row.depth == 0 && row.work.ParentID != "" {
				text += " · parent " + row.work.ParentID
			}
			stage(2+i, displaytext.SingleLine(text))
		}
		offers := passageWorkOffers(p.latest, panel.id)
		if workAt < 0 {
			offers = nil
		}
		if len(offers) == 0 {
			stage(reserve, "no controls for this work")
		} else {
			i := max(0, min(panel.action, len(offers)-1))
			offer := offers[i]
			label := actionOfferLabel(offer)
			if len(offers) > 1 {
				label += " · ←/→ for more"
			}
			if offer.Reason != "" {
				label += " · " + offer.Reason
			}
			stage(reserve, displaytext.SingleLine(label))
		}
		help := "↑↓ select"
		if workAt >= 0 && rows[workAt].work.Kind != "" {
			if slices.Contains([]string{"workflow", "workflow-definition", "phase", "goal", "step", "question"}, rows[workAt].work.Kind) {
				help += " · d inspect"
			} else {
				help += " · d output"
			}
		}
		if len(p.pageInteractions()) != 0 || len(p.local.AnswerAttempts) != 0 {
			help += " · i request"
		}
		if len(offers) > 0 {
			help += " · → control · enter review"
		}
		if len(p.latest.Commands) != 0 {
			help = "c native commands · " + help
		}
		if p.local.Fork != nil {
			if p.local.Fork.RestoreArchive {
				help = "o restore archived conversation · " + help
			} else {
				help = "o open conversation result · " + help
			}
		}
		stage(end, help)
		var changes []string
		if p.canReadDiff("workspace-diff") {
			changes = append(changes, "g checkout changes")
		}
		if p.canReadDiff("edits") {
			if workAt >= 0 && hasWorkEdits(rows[workAt].work) {
				changes = append(changes, "e selected edits")
			}
			changes = append(changes, "option+e conversation edits")
		}
		if len(changes) != 0 {
			stage(end-1, strings.Join(changes, " · "))
		}
	}
	if !p.workCurrent {
		stage(p.height-2, "live work unavailable · controls paused")
	}
	if p.workNotice != "" {
		stage(p.height-1, displaytext.SingleLine(p.workNotice))
	} else if p.notice != "" {
		stage(p.height-1, displaytext.SingleLine(p.notice))
	}
}
