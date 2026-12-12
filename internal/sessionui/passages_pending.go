package sessionui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type pendingRow struct {
	id      pendingID
	label   string
	card    pendingCard
	actions []pendingAction
}

type pendingAction struct {
	key, verb string
	run       func() tea.Cmd
}

type pendingHit struct {
	id     pendingID
	choice int
}

func (p *passageView) pendingID(kind pendingKind, id string) pendingID {
	return pendingID{kind: kind, id: id, scope: p.latest.Epoch}
}

func (p *passageView) pendingHidden() bool {
	return p.child != nil || p.window.WorkID != "" || p.window.WorkInspection != nil
}

func (p *passageView) pendingPageCurrent() bool {
	return p.latest.Target != nil && p.workScope(*p.latest.Target, p.latest.Epoch)
}

func (p *passageView) hasOpenRequest() bool {
	return len(p.latest.Awaiting.Requests) > 0 && p.pendingPageCurrent()
}

// Pending rows run from the draft toward the transcript.
func (p *passageView) pendingRows() (rows, queued, tasks []pendingRow, moreQueue, moreTasks *pendingRow) {
	if p.pendingHidden() {
		return
	}
	requests := p.openCardRequests()
	for i, request := range requests {
		rows = append(rows, pendingRow{id: p.pendingID(pendingRequest, request.Handle),
			card: p.requestCard(request, i, len(requests))})
	}
	if p.pendingPageCurrent() {
		for _, question := range p.latest.Awaiting.MessageQuestions {
			rows = append(rows, pendingRow{id: p.pendingID(pendingMessageQuestion, question.ID), card: p.questionCard(question)})
		}
		target := *p.latest.Target
		offers := p.latest.AvailableActions
		offer := func(op, target string) (api.ReviewAvailableAction, bool) {
			at := slices.IndexFunc(offers, func(o api.ReviewAvailableAction) bool {
				return o.Operation == op && o.Target == target
			})
			if at < 0 {
				return api.ReviewAvailableAction{}, false
			}
			return offers[at], true
		}
		for _, w := range p.latest.Work {
			id := pendingID{id: w.ID, scope: p.latest.Epoch}
			if offer, ok := pendingWorkflowOffer(offers, w); ok {
				id.kind = pendingWorkflow
				rows = append(rows, pendingRow{
					id: id, label: "? " + offer.Label,
					actions: []pendingAction{{"enter", "answer", func() tea.Cmd {
						cmd := p.openOfferedAction(offer)
						if p.work != nil {
							p.work.formOnly = true
						}
						return cmd
					}}},
				})
				continue
			}
			switch {
			case queuedWorkKind(w.Kind):
				id.kind = pendingQueued
				label := "queued input"
				if w.Label != "" {
					label = "queued · " + w.Label
				}
				if w.State != "" && w.State != "queued" {
					label += " · " + w.State
				}
				row := pendingRow{id: id, label: label}
				if offer, ok := offer("queue.recall", w.ID); ok {
					row.actions = append(row.actions, pendingAction{"e", "recall", func() tea.Cmd { return p.runPendingControl(offer) }})
				}
				if offer, ok := offer("queue.remove", w.ID); ok {
					row.actions = append(row.actions, pendingAction{"x", "remove", func() tea.Cmd { return p.runPendingControl(offer) }})
				}
				queued = append(queued, row)
			case taskWorkKind(w.Kind):
				var state string
				switch w.State {
				case "running", "working", "inProgress", "active", "in_progress":
					state = "running"
				case "waiting", "pending":
					state = "waiting"
				default:
					continue
				}
				id.kind = pendingTask
				row := pendingRow{
					id: id, label: defaultLabel(w.Label, "task") + " · " + state,
					actions: []pendingAction{{"enter", "inspect", func() tea.Cmd { return p.inspectTask(target, id.scope, id.id) }}},
				}
				if offer, ok := offer("work.stop", w.ID); ok {
					row.actions = append(row.actions, pendingAction{"x", "stop", func() tea.Cmd { return p.runPendingControl(offer) }})
				}
				tasks = append(tasks, row)
			}
		}
	}
	return p.appendRecoveryRows(rows), queued, tasks,
		pendingOverflow(queued, pendingMoreQueue, "queued inputs", p.openQueue),
		pendingOverflow(tasks, pendingMoreTasks, "tasks", p.openTasks)
}

func pendingWorkflowOffer(offers []api.ReviewAvailableAction, work api.ReviewWork) (api.ReviewAvailableAction, bool) {
	if work.Kind == "question" && work.State == "waiting" {
		for _, offer := range offers {
			if offer.Operation == "workflows.answer" && offer.Target == work.ID {
				return offer, offer.Reason == "" && actionFormSupported(offer)
			}
		}
	}
	return api.ReviewAvailableAction{}, false
}

type waitingRequest struct {
	id    pendingID
	label string
}

func (p *passageView) waitingRequests() []waitingRequest {
	if p.pendingHidden() || !p.pendingPageCurrent() || p.local.Switch != nil {
		return nil
	}
	var rows []waitingRequest
	add := func(kind pendingKind, id, label string) {
		rows = append(rows, waitingRequest{p.pendingID(kind, id), ansi.Truncate(displaytext.SingleLine(label), 54, "…")})
	}
	for _, request := range p.latest.Awaiting.Requests {
		add(pendingRequest, request.Handle, request.Display.Summary)
	}
	for _, question := range p.latest.Awaiting.MessageQuestions {
		add(pendingMessageQuestion, question.ID, question.Message)
	}
	for _, work := range p.latest.Work {
		if offer, ok := pendingWorkflowOffer(p.latest.AvailableActions, work); ok {
			add(pendingWorkflow, work.ID, offer.Label)
		}
	}
	return rows
}

func (p *passageView) askWaiting() tea.Cmd {
	if len(p.waitingRequests()) == 0 {
		p.fail("no request is waiting here")
		return nil
	}
	target, epoch := *p.latest.Target, p.latest.Epoch
	q := &question{verb: "open", slot: &slot{}}
	var selected pendingID
	q.check = func(*model) barFacts {
		if !p.workScope(target, epoch) {
			return barFacts{ended: statusFailure{"request writer changed"}}
		}
		rows := p.waitingRequests()
		if len(rows) == 0 {
			return barFacts{ended: statusFailure{"no request is waiting here"}}
		}
		counts := make(map[string]int, len(rows))
		for _, row := range rows {
			counts[row.label]++
		}
		f := barFacts{}
		for _, row := range rows {
			label := row.label
			if counts[label] > 1 {
				label = ansi.Truncate(label, 31, "…") + " #" + row.id.id
			}
			f.options = append(f.options, barOption{key: strconv.Itoa(int(row.id.kind)) + ":" + row.id.id, label: label})
		}
		if q.slot.selected.key == "" && q.slot.query == "" {
			q.slot.selected = f.options[0]
		}
		if at := q.slot.index(f.options); at >= 0 {
			selected = rows[at].id
		} else if q.slot.selected.key != "" {
			return barFacts{ended: statusFailure{"selected request is no longer waiting"}}
		} else {
			f.why = "choose an open request"
		}
		return f
	}
	q.perform = func(*model) tea.Cmd {
		p.readerFocus = readerFocus{focus: passagePending, item: selected}
		return nil
	}
	p.askInBar(q)
	return nil
}

func pendingOverflow(group []pendingRow, kind pendingKind, label string, open func() tea.Cmd) *pendingRow {
	if len(group) < 2 {
		return nil
	}
	return &pendingRow{
		id:      pendingID{kind: kind, scope: group[0].id.scope},
		label:   fmt.Sprintf("%d %s", len(group), label),
		actions: []pendingAction{{"enter", "open", open}},
	}
}

func (p *passageView) runPendingControl(offer api.ReviewAvailableAction) tea.Cmd {
	if offer.Operation == "draft.restore" && p.local.Dirty {
		p.fail("draft has unsaved changes · send or stash it first")
		return nil
	}
	if offer.Operation == "queue.recall" && (offer.Reason == "save or clear the current draft first" ||
		offer.Reason == "" && p.local.Dirty && len(p.local.Draft) > 0 &&
			!slices.ContainsFunc(p.local.QueuedAttachments, func(entry passageQueuedAttachments) bool {
				return entry.Action == offer.Target && entry.Scope == "note"
			})) {
		p.fail("draft has text · send or stash it first")
		return nil
	}
	if offer.Reason != "" {
		p.fail(displaytext.NativeActionReason(offer.Reason))
		return nil
	}
	if p.workBusy {
		label := "control"
		if pending := p.local.WorkReceipt; pending != nil {
			label = defaultLabel(pendingControlVerb(pending.Action.Operation), label)
		}
		notice := label + " still in progress"
		if p.workOperation == p.browser.status.operation {
			p.workNotice = notice
		} else {
			p.fail(notice)
		}
		return nil
	}
	if p.local.WorkReceipt != nil {
		p.fail("previous control unconfirmed · ctrl+g check-control")
		return nil
	}
	cmd := p.confirmWork(passageWorkConfirmation{offer: offer, target: *p.latest.Target, epoch: p.latest.Epoch}, nil)
	if cmd == nil {
		p.result(p.workNotice, p.workNoticeFailed)
	} else if offer.Operation == "queue.recall" || offer.Operation == "draft.restore" {
		p.readerFocus = readerFocus{focus: passageEditor}
	}
	return cmd
}

func (p *passageView) appendRecoveryRows(rows []pendingRow) []pendingRow {
	check := func(kind pendingKind, id, label, detail string, busy bool, enter func() tea.Cmd) {
		row := pendingRow{id: pendingID{kind: kind, id: id}, label: label}
		if busy {
			row.label += " · checking…"
		} else {
			row.label += " · unconfirmed"
			row.actions = []pendingAction{{"enter", "check", enter}}
		}
		if detail != "" {
			row.label += " · " + detail
		}
		rows = append(rows, row)
	}
	if local := &p.local; local.WaitUnknown {
		// The journal retains the editor and revision of this delivery.
		row := pendingRow{
			id:    pendingID{kind: pendingUnknownDelivery, id: local.ID, scope: strconv.FormatInt(local.WaitRevision, 10)},
			label: p.unknownDeliveryLabel(),
		}
		if editor := p.latest.Editor; p.pendingPageCurrent() && !p.note && local.WaitRevision != 0 && local.Delivery == nil &&
			editor != nil && editor.Pending == "" && !editor.PendingClaimed && editor.Revision == local.WaitRevision && editor.ID == local.ID {
			row.actions = []pendingAction{{"x", "stash", p.stashUnknownDelivery}}
		}
		rows = append(rows, row)
	}
	if e := p.latest.Editor; e != nil && e.Pending != "" {
		row := pendingRow{id: pendingID{kind: pendingDraftWaiting, id: e.Pending}, label: "draft · sending…"}
		if !e.PendingClaimed {
			row.label = "draft · waiting to send"
			if p.candidatePage() && p.latest.Target != nil {
				row.actions = []pendingAction{{"x", "cancel send", p.cancelPending}}
			}
		}
		rows = append(rows, row)
	}
	if pending := p.local.Switch; pending != nil {
		check(pendingSwitch, pending.ID, p.switchLabel(), "", p.switchBusy, p.openSwitch)
	}
	if pending := p.local.SideChat; pending != nil {
		check(pendingSideChat, pending.ID, "side chat", pending.Question, p.sideChatBusy, func() tea.Cmd {
			return p.checkSideChat(false)
		})
	}
	if pending := p.local.WorkReceipt; pending != nil {
		check(pendingControl, pending.ID, defaultLabel(pending.Label, "control"), "", p.workBusy, p.checkControl)
	}
	if p.pendingPageCurrent() {
		for _, offer := range p.latest.AvailableActions {
			if offer.Operation != "draft.restore" {
				continue
			}
			row := pendingRow{
				id:    pendingID{kind: pendingRecalledDraft, id: offer.Target, scope: p.latest.Epoch},
				label: "recalled input · draft changed",
			}
			if offer.Reason != "" {
				row.label += " · " + displaytext.NativeActionReason(offer.Reason)
			} else {
				row.actions = []pendingAction{{"enter", "restore", func() tea.Cmd { return p.runPendingControl(offer) }}}
			}
			rows = append(rows, row)
		}
	}
	for _, note := range []bool{false, true} {
		for _, entry := range p.attachmentRecoveries(note) {
			state := "recalled"
			if entry.Refused {
				state = "refused"
			}
			label := "files from " + state + " input"
			if note {
				label = state + " quick message"
			} else if len(entry.Files) == 0 {
				label = "references from " + state + " input"
			}
			var names []string
			for _, file := range entry.Files {
				names = append(names, attachmentLabel(file.Descriptor))
			}
			if n := len(entry.ThreadReferences); n == 1 {
				names = append(names, "1 thread reference")
			} else if n > 1 {
				names = append(names, fmt.Sprintf("%d thread references", n))
			}
			if len(names) > 0 {
				label += " · " + strings.Join(names, " + ")
			}
			row := pendingRow{
				id:    pendingID{kind: pendingKeptInput, id: entry.Action},
				label: label,
				actions: []pendingAction{{"x", "discard", func() tea.Cmd {
					p.removeQueuedAttachments(entry, false)
					return nil
				}}},
			}
			// The attachment restore can only put thread references back into a note.
			if note || len(entry.Files) > 0 && len(entry.ThreadReferences) == 0 {
				row.actions = append([]pendingAction{{"enter", "restore", func() tea.Cmd {
					p.removeQueuedAttachments(entry, true)
					return nil
				}}}, row.actions...)
			} else {
				row.label += " · restore unavailable (references)"
			}
			rows = append(rows, row)
		}
	}
	if arm := p.freshArm(); arm.id != "" {
		rows = append(rows, pendingRow{
			id:    pendingID{kind: pendingFresh, id: arm.id},
			label: "next message starts a fresh context",
			actions: []pendingAction{{"x", "keep context", func() tea.Cmd {
				p.disarmFresh(arm)
				p.sendAfterEdit = nil
				return nil
			}}},
		})
	} else if p.latest.ResumeCompaction != nil {
		command, _ := p.draftCommand(p.composerDraft())
		if thread, offer := p.returnCompaction(command); offer != nil {
			label, verb := "next message keeps full history", "compact first"
			compacting := !p.keepsHistory(thread, offer.Item)
			if compacting {
				label, verb = "next message compacts first", "keep full history"
			}
			rows = append(rows, pendingRow{
				id:    pendingID{kind: pendingCompaction, id: offer.Item},
				label: label,
				actions: []pendingAction{{"enter", verb, func() tea.Cmd {
					p.answerCompaction(compacting)
					return nil
				}}},
			})
		}
	}
	if count := p.latest.Awaiting.Unshown; p.pendingPageCurrent() && count > 0 {
		label := "a request can't be shown"
		if count > 1 {
			label = fmt.Sprintf("%d requests can't be shown", count)
		}
		rows = append(rows, pendingRow{
			id:    pendingID{kind: pendingUnshown, scope: p.latest.Epoch},
			label: label + " · see the gateway log",
		})
	}
	return rows
}

func (p *passageView) paintPending(bottom int, stage func(int, string)) int {
	if p.readerModal() {
		return bottom
	}
	rows, queued, tasks, moreQueue, moreTasks := p.pendingRows()
	limit := max(3, p.height/3)
	collapse := func(group []pendingRow, overflow *pendingRow, total int) []pendingRow {
		if overflow == nil {
			return group
		}
		if p.focus == passagePending {
			if p.item == overflow.id {
				return []pendingRow{*overflow}
			}
			if slices.ContainsFunc(group, func(row pendingRow) bool { return row.id == p.item }) {
				return group
			}
		}
		if total > limit {
			return []pendingRow{*overflow}
		}
		return group
	}
	tasks = collapse(tasks, moreTasks, len(rows)+len(queued)+len(tasks))
	queued = collapse(queued, moreQueue, len(rows)+len(queued)+len(tasks))
	rows = append(append(rows, queued...), tasks...)

	capacity := bottom - p.startY - 1
	if p.latest.CurrentRoot != "" {
		capacity--
	}
	if p.focus == passageConversation {
		capacity--
	}
	selected := -1
	if p.focus == passagePending {
		capacity = max(capacity, min(3, bottom-p.startY))
		selected = slices.IndexFunc(rows, func(row pendingRow) bool { return row.id == p.item })
	}
	if capacity <= 0 || len(rows) == 0 {
		return bottom
	}

	var expanded cardFrame
	keep := 1
	if selected >= 0 {
		keep += min(selected, 1) + min(len(rows)-1-selected, 1)
		if card := rows[selected].card; card != nil {
			expanded = card.view(p.textW-2, max(1, capacity-keep+1), true, p.choice)
		}
	}
	room := min(len(rows), capacity-max(0, len(expanded.rows)-1))
	marker := room < len(rows) && room > keep
	if marker {
		room--
	}
	// If there are only two rows, keep the draft-side neighbour.
	first := min(max(0, selected-room/2), len(rows)-room)
	if marker {
		var counts []string
		if above := len(rows) - first - room; above > 0 {
			counts = append(counts, fmt.Sprintf("%d more ↑", above))
		}
		if first > 0 {
			counts = append(counts, fmt.Sprintf("%d more ↓", first))
		}
		bottom--
		stage(bottom, strings.Join(counts, " · "))
	}

	p.pendingHits = make(map[int]pendingHit, room)
	for i := first; i < first+room; i++ {
		r := rows[i]
		focused := i == selected
		rail := line{{text: "  "}}
		painted := paintedRow{id: r.id}
		var hints []string
		if focused {
			rail = line{{text: "▌ ", role: goldRole}}
			painted.choices, painted.card, painted.input = expanded.choices, len(expanded.rows) > 0, expanded.input
			switch r.id.kind {
			case pendingSwitch, pendingSideChat, pendingControl:
				painted.actions = r.actions
			default:
				if p.local.Switch == nil {
					painted.actions = r.actions
				}
			}
			for _, action := range painted.actions {
				hints = append(hints, action.key+" "+action.verb)
			}
		}
		var lines []cardRow
		switch {
		case focused && len(expanded.rows) > 0:
			lines = expanded.rows
			if r.id.kind == pendingRequest {
				if a, ok := p.local.RequestAttempts.forHandle(r.id.id); ok && a.receiptFinal() {
					p.paintedReceipt = r.id.id
				}
			}
		case r.card != nil:
			lines = r.card.view(p.textW-2, 1, false, 0).rows
		default:
			var hint line
			if len(hints) > 0 {
				room := max(p.textW/2, min(ansi.StringWidth(hints[0]), p.textW-3))
				text := dropPhrases(strings.Join(hints, " · "), room)
				if ansi.StringWidth(text) <= room {
					hint = keyWords(text)
					painted.actions = painted.actions[:1+strings.Count(text, " · ")]
				} else {
					painted.actions = nil
				}
			}
			lines = []cardRow{{text: fitFrameLine(line{{text: displaytext.SingleLine(r.label)}}, hint, p.textW-2), choice: -1}}
		}
		bottom -= len(lines)
		for j, row := range lines {
			text := append(slices.Clone(rail), row.text...)
			if r.id.kind == pendingRequest {
				text = text.filled(p.ground.ask, p.textW)
			}
			p.panelFieldHits = text.fieldHits(p.panelFieldHits, p.startX, bottom+j)
			stage(bottom+j, p.ground.renderLine(text))
			p.pendingHits[bottom+j] = pendingHit{r.id, row.choice}
		}
		p.painted = append(p.painted, painted)
	}
	return bottom
}

func (p *passageView) currentPending() []pendingRow {
	rows, queued, tasks, moreQueue, moreTasks := p.pendingRows()
	for _, group := range []*pendingRow{moreQueue, moreTasks} {
		if group != nil {
			rows = append(rows, *group)
		}
	}
	return append(append(rows, queued...), tasks...)
}

func (p *passageView) livePending(item pendingID) (live []paintedRow, focused *pendingRow, frame paintedRow) {
	if len(p.painted) == 0 {
		return nil, nil, paintedRow{}
	}
	current := p.currentPending()
	for _, row := range p.painted {
		at := slices.IndexFunc(current, func(r pendingRow) bool { return r.id == row.id })
		if at >= 0 {
			live = append(live, row)
			if row.id == item {
				focused, frame = &current[at], row
			}
		}
	}
	return live, focused, frame
}

func (p *passageView) clearMissingPendingFocus() {
	if p.item != (pendingID{}) && (p.focus != passagePending ||
		!slices.ContainsFunc(p.currentPending(), func(row pendingRow) bool { return row.id == p.item })) {
		p.item, p.choice = pendingID{}, 0
	}
}

func (p *passageView) moveReaderFocus(key string, painted []paintedRow) tea.Cmd {
	previous := p.focus
	p.readerFocus = nextFocus(p.readerFocus, key, painted)
	if p.focus == passageConversation && previous != passageConversation {
		return p.focusTranscriptEnd()
	}
	if p.focus == passageEditor {
		p.book.prefix = 0
	}
	return nil
}

func (p *passageView) pendingInput(msg tea.Msg) (tea.Cmd, bool) {
	if p.readerModal() {
		return nil, false
	}
	item := p.item
	click, clicked := msg.(tea.MouseClickMsg)
	hit := p.clickedPending
	if clicked {
		if click.Button != tea.MouseLeft || click.X < p.startX || click.X >= p.startX+p.textW {
			return nil, false
		}
		if current := p.pendingHits[click.Y]; current != hit || hit.id == (pendingID{}) {
			return nil, current.id != (pendingID{}) || hit.id != (pendingID{})
		}
		item = hit.id
	} else if p.focus != passagePending {
		return nil, false
	}
	live, row, frame := p.livePending(item)
	if clicked {
		if row == nil {
			return nil, true
		}
		if hit.choice < 0 {
			if p.focus != passagePending || p.item != item {
				p.readerFocus = readerFocus{focus: passagePending, item: item}
			}
			return nil, true
		}
	}
	if row != nil && row.card != nil && frame.card {
		pick := p.choice
		if clicked {
			pick = hit.choice + 1
		}
		if effect, handled := row.card.key(msg, pick, frame.input); handled {
			if effect != nil {
				if clicked {
					p.readerFocus = readerFocus{focus: passagePending, item: item, choice: pick}
				}
				return effect(p), true
			}
			return nil, true
		}
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		name := key.String()
		if row != nil {
			for _, action := range row.actions {
				if action.key == name && slices.ContainsFunc(frame.actions, func(painted pendingAction) bool {
					return painted.key == action.key && painted.verb == action.verb
				}) {
					return action.run(), true
				}
			}
		}
		switch name {
		case "ctrl+c":
			return p.moveReaderFocus("esc", live), true
		case "up", "down", "esc":
			return p.moveReaderFocus(name, live), true
		}
		return nil, false
	}
	if _, ok := msg.(tea.PasteMsg); ok {
		return nil, true
	}
	return nil, false
}

func (p *passageView) switchLabel() string {
	profile := p.local.Switch.Profile
	for _, known := range p.peerProfiles() {
		if known.Key == profile {
			profile = defaultLabel(known.Label, profile)
			break
		}
	}
	return "switch to " + profile
}

func (p *passageView) switchNotice() string {
	return p.switchLabel() + " · unconfirmed · ctrl+g switch to check"
}
