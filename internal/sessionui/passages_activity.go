package sessionui

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// A waiting entry carries the offer it was opened with.
type passageActivity struct {
	kind, id, label string
	target          api.ReviewTarget
	epoch           string
	request         *api.ReviewInteraction
	offer           *api.ReviewAvailableAction
}

func questionInstructions(q *api.ReviewInteraction) string {
	if len(q.Choices) == 0 {
		return q.Instructions
	}
	choices := strings.Join(q.Choices, " · ")
	lines := strings.Split(q.Instructions, "\n")
	return strings.Join(slices.DeleteFunc(lines, func(line string) bool { return line == choices }), "\n")
}

func requestTitle(q *api.ReviewInteraction) string {
	if q.ResponseMode == "message" && len(q.Fields) > 0 {
		return q.Fields[0].Question
	}
	title, _, _ := strings.Cut(q.Message, "\n")
	return defaultLabel(title, "request")
}

func (p *passageView) receiptInReader(t api.ReviewTarget) bool {
	if t.Session != p.ref.SessionRef() || t.PaneID != p.ref.PaneID || t.Thread == "" {
		return false
	}
	if current := p.latest.Target; current != nil {
		return sameAnswerConversation(t, *current)
	}
	if c := p.latest.Conversation; c != nil {
		return c.Thread == t.Thread && c.MatchesAccount(t.Foreground.Provider, t.Account)
	}
	return true // This reader still owns the original session/pane journal.
}

func (p *passageView) waitingRequests() []passageActivity {
	var rows []passageActivity
	if p.workCurrent && p.latest.Target != nil && p.latest.Epoch != "" {
		for _, q := range p.pageInteractions() {
			prefix := "waiting · "
			if q.ResponseMode == "message" {
				prefix = "optional question · "
			} else if q.Kind == "approval" {
				prefix = ""
			}
			rows = append(rows, passageActivity{kind: "request", id: q.ID, request: &q, target: *p.latest.Target, epoch: p.latest.Epoch, label: prefix + requestTitle(&q)})
		}
	}
	for _, key := range slices.Sorted(maps.Keys(p.local.AnswerAttempts)) {
		a := p.local.AnswerAttempts[key]
		if !p.receiptInReader(a.Answer.Target) {
			continue
		}
		i := slices.IndexFunc(rows, func(r passageActivity) bool { return a.matches(*r.request, r.target, r.epoch) })
		q := a.Prompt
		if q == nil {
			q = &api.ReviewInteraction{ID: a.InteractionID, RequestID: a.RequestID, WorkID: a.WorkID, Message: a.Label, ResponseMode: a.Answer.ResponseMode}
			if i >= 0 {
				q = rows[i].request
			} else if q.ResponseMode == "message" {
				for _, block := range p.latest.Blocks {
					if saved := block.MessageQuestion; saved != nil && saved.ID == q.ID && saved.WorkID == q.WorkID {
						q = saved
						break
					}
				}
			}
		}
		entry := passageActivity{kind: "answer receipt", id: a.Answer.ActionID, request: q, target: a.Answer.Target, epoch: a.Answer.Epoch, label: "check result · " + requestTitle(q)}
		if i >= 0 {
			rows[i] = entry
		} else {
			rows = append(rows, entry)
		}
	}
	return rows
}

func (p *passageView) waitingEntries() []passageActivity {
	rows := p.waitingRequests()
	if p.workCurrent && p.latest.Target != nil && p.latest.Epoch != "" {
		for _, offer := range p.latest.AvailableActions {
			if offer.Operation == "workflows.answer" && slices.ContainsFunc(p.latest.Work, func(w api.ReviewWork) bool {
				return w.Kind == "question" && w.ID == offer.Target && w.State == "waiting"
			}) {
				rows = append(rows, passageActivity{kind: "workflow question", id: offer.Target, label: "waiting · " + offer.Label, offer: &offer, target: *p.latest.Target, epoch: p.latest.Epoch})
			}
		}
	}
	if r := p.local.WorkReceipt; r != nil {
		label := defaultLabel(r.Label, r.Action.Operation)
		if r.Action.TargetID != "" {
			label += " · " + r.Action.TargetID
		}
		rows = append(rows, passageActivity{kind: "work receipt", id: r.ID, label: "check result · " + label, target: r.Target, epoch: r.Epoch})
	}
	return rows
}

func (p *passageView) hasWaiting() bool { return len(p.waitingEntries()) > 0 }

func (p *passageView) openWaiting() tea.Cmd {
	rows := p.waitingEntries()
	if p.focus == passageConversation {
		if block := p.selectedLiveBlock(); block != nil && block.MessageQuestion != nil {
			for _, r := range rows {
				if r.request != nil && r.request.ID == block.MessageQuestion.ID && r.request.WorkID == block.MessageQuestion.WorkID {
					return p.openActivity(r)
				}
			}
			p.selectAnswer(*block.MessageQuestion)
			return nil
		}
	}
	switch len(rows) {
	case 0:
		p.receipt("nothing waiting")
	case 1:
		return p.openActivity(rows[0])
	default:
		p.waiting, p.waitingRow = rows, 0
	}
	return nil
}

func (p *passageView) waitingKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	switch key.String() {
	case "esc", "ctrl+c":
		p.waiting = nil
	case "tab", "shift+tab", "shift+enter":
		return true, nil
	case "up":
		p.waitingRow = max(0, p.waitingRow-1)
	case "down":
		p.waitingRow = min(len(p.waiting)-1, p.waitingRow+1)
	case "enter":
		row := p.waiting[p.waitingRow]
		p.waiting = nil
		return true, p.openActivity(row)
	default:
		if key.Text == "" || key.Mod & ^tea.ModShift != 0 {
			p.waiting = nil
			return false, nil
		}
	}
	return true, nil
}

func (p *passageView) openActivity(row passageActivity) tea.Cmd {
	p.waiting = nil
	switch row.kind {
	case "work receipt":
		if r := p.local.WorkReceipt; r != nil && r.ID == row.id && r.Epoch == row.epoch && r.Target == row.target {
			return p.checkControl()
		}
	case "answer receipt":
		for _, a := range p.local.AnswerAttempts {
			if a.Answer.ActionID == row.id && a.matches(*row.request, row.target, row.epoch) && p.receiptInReader(row.target) {
				p.focusAnswer(*row.request, row.target, row.epoch)
				return p.checkAnswer(&a)
			}
		}
	default:
		if !p.workScope(row.target, row.epoch) {
			break
		}
		switch row.kind {
		case "request":
			for _, q := range p.pageInteractions() {
				if reflect.DeepEqual(q, *row.request) {
					p.selectAnswer(q)
					return nil
				}
			}
		case "workflow question":
			if slices.ContainsFunc(p.latest.Work, func(w api.ReviewWork) bool { return w.ID == row.id && w.Kind == "question" && w.State == "waiting" }) {
				return p.openOfferedAction(*row.offer)
			}
		}
	}
	p.fail("this entry changed · choose it again")
	return nil
}
