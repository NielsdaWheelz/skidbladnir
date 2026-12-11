package sessionui

import (
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type passageWorkVisit struct {
	target             api.ReviewTarget
	epoch, id, request string
}

// These are the provider and host work kinds with individually addressable output.
// A conversation's turn is included in Tasks, but isn't a separate browser child.
func taskWorkKind(kind string) bool {
	switch kind {
	case "child", "subagent", "task", "shell", "background_terminal", "workflow", "phase", "step", "question":
		return true
	}
	return false
}

func queuedWorkKind(kind string) bool {
	return kind == "queued input" || kind == "queued goal clear" || kind == "queued goal command"
}

func workDestination(page api.ReviewPage, offer api.ReviewAvailableAction) string {
	switch {
	case offer.Operation == "direct", offer.Operation == "queue", offer.Operation == "plan.save":
		return "" // The draft and the selected plan own these operations.
	case strings.HasPrefix(offer.Operation, "queue."):
		return "queue"
	case rootStop(page, offer):
		return "tasks"
	}
	for _, w := range page.Work {
		if w.ID == offer.Target && (taskWorkKind(w.Kind) || w.Kind == "turn") {
			return "tasks"
		}
	}
	return "tools"
}

func (p *passageView) workScope(target api.ReviewTarget, epoch string) bool {
	return p.workCurrent && epoch != "" && p.latest.Epoch == epoch && p.latest.Target != nil &&
		*p.latest.Target == target && target.Session == p.ref.SessionRef() && target.PaneID == p.ref.PaneID
}

func (p *passageView) inspectTask(target api.ReviewTarget, epoch, workID string) tea.Cmd {
	return p.visitWork(passageWorkVisit{target: target, epoch: epoch, id: workID})
}

func (p *passageView) visitWork(visit passageWorkVisit) tea.Cmd {
	p.cancelScroll()
	if visit.epoch != "" && visit.target.Session == p.ref.SessionRef() && visit.target.PaneID == p.ref.PaneID {
		if p.latest.Target == nil && p.latest.Revision == "" && p.latestFailure == "" {
			p.wantedWork = &visit
			return nil // The new reader's first ordinary page validates the browser selection.
		}
		if p.workScope(visit.target, visit.epoch) {
			if visit.request != "" {
				for _, request := range p.latest.Awaiting.Requests {
					if request.Handle == visit.request {
						p.readerFocus = readerFocus{focus: passagePending, item: pendingID{kind: pendingRequest, id: request.Handle}}
						return nil
					}
				}
				for _, question := range p.latest.Awaiting.MessageQuestions {
					if question.ID == visit.request {
						p.readerFocus = readerFocus{focus: passagePending, item: pendingID{kind: pendingMessageQuestion, id: question.ID}}
						return nil
					}
				}
			} else {
				for _, row := range passageWorkRows(p.latest.Work) {
					if row.work.ID == visit.id && (taskWorkKind(row.work.Kind) || row.work.Kind == "turn") {
						p.work = p.newWorkPanel("tasks")
						p.work.id = visit.id
						p.workNotice = ""
						p.windowGeneration++
						return tea.Batch(p.cancelSeek(), p.readScoped(passageWorkLatest, "", nil, visit.id))
					}
				}
			}
		}
	}
	p.fail("selected task or request changed · return to the list")
	return nil
}

func (p *passageView) openTasks() tea.Cmd {
	p.openWorkDestination("tasks", "")
	if p.window.WorkID != "" && slices.ContainsFunc(p.destinationRows(), func(r passageWorkRow) bool { return r.work.ID == p.window.WorkID }) {
		p.work.id = p.window.WorkID
	}
	return nil
}
func (p *passageView) openTools() tea.Cmd { return p.openWorkDestination("tools", "") }
func (p *passageView) openQueue() tea.Cmd { return p.openWorkDestination("queue", "") }

func (p *passageView) newWorkPanel(destination string) *passageWorkPanel {
	panel := &passageWorkPanel{destination: destination, epoch: p.latest.Epoch}
	if p.latest.Target != nil {
		panel.target = *p.latest.Target
	}
	return panel
}

func (p *passageView) openWorkDestination(destination, id string) tea.Cmd {
	p.workNotice = ""
	p.work = p.newWorkPanel(destination)
	rows := p.destinationRows()
	if id != "" {
		if !slices.ContainsFunc(rows, func(row passageWorkRow) bool { return row.work.ID == id }) {
			p.work = nil
			p.fail("selected item is no longer available")
			if !p.workCurrent {
				p.fail("reconnect to inspect this item")
			}
			return nil
		}
		p.work.id = id
		p.chooseControls()
	} else if len(rows) > 0 {
		p.work.id = rows[0].work.ID
	}
	return nil
}

// Keep controls lost with a reply accessible even after their target disappears.
func (p *passageView) checkControl() tea.Cmd {
	if pending := p.local.WorkReceipt; pending != nil {
		return p.workRequest(pending, false)
	}
	return nil
}

func (p *passageView) workOffers(id string) []api.ReviewAvailableAction {
	panel := p.work
	if panel == nil || !p.workScope(panel.target, panel.epoch) {
		return nil
	}
	var result []api.ReviewAvailableAction
	for _, offer := range p.latest.AvailableActions {
		target := offer.Target
		if rootStop(p.latest, offer) {
			target = p.latest.CurrentRoot
		}
		if target == id && workDestination(p.latest, offer) == panel.destination {
			result = append(result, offer)
		}
	}
	return result
}

func (p *passageView) destinationRows() []passageWorkRow {
	panel := p.work
	if panel == nil || !p.workScope(panel.target, panel.epoch) {
		return nil
	}
	rows := passageWorkRows(p.latest.Work)
	listed := make(map[string]bool)
	var result []passageWorkRow
	depth := make(map[string]int)
	offered := make(map[string]int)
	for _, offer := range p.latest.AvailableActions {
		if workDestination(p.latest, offer) == panel.destination {
			offered[offer.Target]++
		}
	}
	for _, row := range rows {
		w := row.work
		visible := false
		switch panel.destination {
		case "tasks":
			visible = taskWorkKind(w.Kind) || w.Kind == "turn"
		case "queue":
			visible = queuedWorkKind(w.Kind)
		case "tools":
			switch w.Kind {
			case "skill", "plugin", "app", "hook", "mcp", "preset", "workflow-definition", "goal", "schedule", "provider daemon", "mcp_oauth":
				visible = true
			default:
				visible = offered[w.ID] > 0
			}
		}
		if visible {
			if panel.destination == "tools" && row.work.Kind == "conversation" && row.work.Label == "" {
				row.work.Label = "session settings"
			}
			row.depth = depth[w.ParentID]
			depth[w.ID] = row.depth + 1
			result = append(result, row)
			listed[w.ID] = true
		}
	}
	for _, offer := range p.latest.AvailableActions {
		if workDestination(p.latest, offer) != panel.destination {
			continue
		}
		target := offer.Target
		if rootStop(p.latest, offer) {
			target = p.latest.CurrentRoot
		}
		if listed[target] || target == "" && rootStop(p.latest, offer) {
			continue
		}
		listed[target] = true
		row := api.ReviewWork{ID: target, Label: actionOfferLabel(offer)}
		switch {
		case panel.destination == "queue" && (target == "" || target == panel.target.Thread):
			row.Label = "queue settings"
		case target == panel.target.Thread:
			row.Label = "session settings"
		case target == "" && offered[target] > 1:
			row.Label = "provider actions"
		}
		result = append(result, passageWorkRow{work: row})
	}
	return result
}

func (p *passageView) chooseControls() {
	panel := p.work
	panel.controls, panel.offer = true, nil
	offers := p.workOffers(panel.id)
	if len(offers) > 0 {
		panel.offer = &offers[0]
	}
}

func (p *passageView) openOfferedAction(offer api.ReviewAvailableAction) tea.Cmd {
	return p.openAction(offer, nil)
}

func (p *passageView) openAction(offer api.ReviewAvailableAction, setup func(*passageWorkConfirmation)) tea.Cmd {
	p.workNotice = ""
	if p.latest.Target == nil || !p.workScope(*p.latest.Target, p.latest.Epoch) ||
		!slices.ContainsFunc(p.latest.AvailableActions, func(now api.ReviewAvailableAction) bool { return reflect.DeepEqual(now, offer) }) {
		p.fail("control changed · choose it again")
		return nil
	}
	if offer.Reason != "" {
		p.fail(offer.Reason)
		return nil
	}
	if pending := p.local.WorkReceipt; pending != nil {
		p.fail("a control is waiting for its result · choose check result")
		return nil
	}
	if rootStop(p.latest, offer) {
		return p.stopCurrentOffer(offer)
	}
	if !actionFormSupported(offer) {
		p.fail("control details unavailable in this client")
		return nil
	}
	destination := workDestination(p.latest, offer)
	if destination == "" {
		return nil
	}
	c := &passageWorkConfirmation{target: *p.latest.Target, epoch: p.latest.Epoch, offer: offer}
	if setup != nil {
		setup(c)
	}
	if offer.Operation != "" && offer.Operation != "queue.edit" && !isMCPCallback(offer.Operation) {
		p.askAction(c)
		return nil
	}
	if p.work == nil || p.work.destination != destination || !p.workScope(p.work.target, p.work.epoch) {
		p.work = p.newWorkPanel(destination)
	}
	p.work.id, p.work.confirm = offer.Target, c
	if offer.Operation == "queue.edit" {
		p.windowGeneration++
		return p.readScoped(passageQueueEdit, "", nil, offer.Target)
	}
	return nil
}

func (p *passageView) stopCurrentOffer(offer api.ReviewAvailableAction) tea.Cmd {
	if p.latest.CurrentRoot == "" || p.stoppedRoot == p.latest.CurrentRoot {
		return nil
	}
	if p.unsettledAction() {
		p.fail("another action is waiting for its result")
		return nil
	}
	cmd := p.confirmWork(passageWorkConfirmation{offer: offer, target: *p.latest.Target, epoch: p.latest.Epoch}, api.ReviewArguments{})
	if cmd != nil {
		p.stopID = p.local.WorkReceipt.ID
		p.stoppedRoot = p.latest.CurrentRoot
	} else {
		p.result(p.workNotice, p.workNoticeFailed)
	}
	return cmd
}
