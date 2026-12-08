package sessionui

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// A painted row owns its original offer, even when its screen position is reused.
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
	case "tab", "shift+enter", "alt+c":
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
		case "saved question":
			p.focusAnswer(*row.request, row.target, row.epoch)
			return nil
		case "workflow question":
			if slices.ContainsFunc(p.latest.Work, func(w api.ReviewWork) bool { return w.ID == row.id && w.Kind == "question" && w.State == "waiting" }) {
				return p.openOfferedAction(*row.offer)
			}
		case "queue item":
			if slices.ContainsFunc(p.latest.Work, func(w api.ReviewWork) bool { return w.ID == row.id && queuedWorkKind(w.Kind) }) {
				return p.openQueueItem(row.id)
			}
		case "queue":
			return p.openQueue()
		case "tasks":
			return p.openTasks()
		case "waiting":
			return p.openWaiting()
		}
	}
	p.fail("this entry changed · choose it again")
	return nil
}

func (p *passageView) paintActivity(bottom int, stage func(int, string)) int {
	if p.child != nil || p.window.WorkID != "" {
		return bottom
	}
	rows := p.waitingEntries()
	waitingCount := len(rows)
	var queue []passageActivity
	var tasks bool
	live := p.workCurrent && p.latest.Target != nil && p.latest.Epoch != ""
	if live {
		for _, w := range p.latest.Work {
			switch {
			case queuedWorkKind(w.Kind):
				label := "queued · " + defaultLabel(w.Label, w.ID)
				if w.State != "" && w.State != "queued" {
					label += " · " + w.State
				}
				queue = append(queue, passageActivity{kind: "queue item", id: w.ID, label: label, target: *p.latest.Target, epoch: p.latest.Epoch})
			case taskWorkKind(w.Kind):
				switch w.State {
				case "running", "working", "inProgress", "active", "waiting", "pending", "in_progress":
					tasks = true
				}
			}
		}
	}
	room := max(0, min(bottom-2, max(3, p.height/4)))
	reserve := 0
	if len(queue) > 0 {
		reserve++
	}
	if tasks {
		reserve++
	}
	if n := max(1, room-reserve); len(rows) > n {
		// Every hidden request remains reachable via the waiting picker.
		r := rows[n-1]
		rows = rows[:n]
		rows[n-1] = passageActivity{kind: "waiting", label: fmt.Sprintf("waiting · %d requests and results", len(p.waitingEntries())), target: r.target, epoch: r.epoch}
	}
	if tasks {
		rows = append(rows, passageActivity{kind: "tasks", label: "tasks running", target: *p.latest.Target, epoch: p.latest.Epoch})
	}
	if n := max(1, room-len(rows)); len(queue) > n {
		hidden := len(queue) - n + 1
		queue = queue[:n]
		queue[n-1] = passageActivity{kind: "queue", label: fmt.Sprintf("open queue · %d more", hidden), target: *p.latest.Target, epoch: p.latest.Epoch}
	}
	rows = append(rows, queue...)
	rows = rows[:min(room, len(rows))]
	top := bottom - len(rows)
	for i, r := range rows {
		y := top + i
		p.recordActivity(y, r)
		label := displaytext.SingleLine(r.label)
		if r.kind != "request" || r.request.Kind != "approval" {
			left := line{{text: "  " + label, role: frostRole}}
			stage(y, p.ground.renderLine(frameLine(left, "", p.textW)))
			continue
		}
		left := line{{text: "  ? ", role: emberRole, bold: true}, {text: label, bold: true}}
		hint := "option+i review"
		if waitingCount > 1 {
			hint = "option+i requests"
		}
		if len(hint) > p.textW/2 || left.width()+1+len(hint) > p.textW {
			hint = "option+i"
			if len(hint) > p.textW/2 {
				hint = ""
			}
		}
		stage(y, p.ground.renderLine(frameLine(left, hint, p.textW).filled(p.ground.ask, p.textW)))
	}
	return top
}

func (p *passageView) recordActivity(y int, row passageActivity) {
	if p.panelHits == nil {
		p.panelHits = make(map[int]answerHit)
	}
	p.panelHits[y] = answerHit{activity: row}
}

type requestAnchor struct {
	target       api.ReviewTarget
	epoch, block string
}

// Native message questions have their own retained item. A blocking callback
// exposes a work id but no transcript item id. Pin its card once, at the work
// boundary visible on arrival; later output must not move the question.
func (p *passageView) observeRequest() {
	if p.answer != nil && p.answer.ResponseMode != "message" {
		p.answerManaged = p.workScope(p.answerTarget, p.answerEpoch) && p.candidatePage() &&
			slices.ContainsFunc(p.pageInteractions(), func(q api.ReviewInteraction) bool { return reflect.DeepEqual(q, *p.answer) })
	}
	if !p.workCurrent || p.latest.Target == nil {
		return
	}
	next := make(map[string]requestAnchor)
	for _, r := range p.waitingEntries() {
		key, work := r.anchorKey()
		if key == "" {
			continue
		}
		if an, ok := p.requestSeen[key]; ok && an.epoch == r.epoch && an.target == r.target {
			next[key] = an
			continue
		}
		if r.epoch != p.latest.Epoch || r.target != *p.latest.Target {
			continue
		}
		an := requestAnchor{target: r.target, epoch: r.epoch}
		blocks := p.latest.Blocks
		if len(blocks) > 0 {
			an.block = blocks[len(blocks)-1].ID
			for _, b := range slices.Backward(blocks) {
				if work != "" && (b.WorkID == work || b.Source.Turn == work) {
					an.block = b.ID
					break
				}
			}
		}
		next[key] = an
	}
	p.requestSeen = next
}

func (r passageActivity) anchorKey() (key, work string) {
	if r.request != nil && r.request.ResponseMode != "message" {
		return "request/" + r.request.ID, r.request.WorkID
	}
	if r.kind == "workflow question" {
		return "workflow/" + r.id, r.id
	}
	return "", ""
}

func (p *passageView) requestCardRows(r passageActivity, pos transcriptPos) []transcriptRow {
	parts := []string{r.label}
	var scope string
	var choices []string
	if q := r.request; q != nil {
		if _, details, ok := strings.Cut(q.Message, "\n"); ok && details != "" {
			parts = append(parts, details)
		}
		scope = q.WorkID
		if scope == "" && q.ResponseMode != "message" {
			parts = append(parts, "provider request · task not reported")
		}
		if r.kind == "request" && q.AnswerUnavailableReason == "" {
			choices = q.Choices
		}
		if instructions := questionInstructions(q); instructions != "" {
			parts = append(parts, instructions)
		}
		if q.AnswerUnavailableReason != "" {
			parts = append(parts, q.AnswerUnavailableReason)
		}
	} else if a := r.offer; a != nil {
		scope = a.Scope
		for _, f := range a.Forms {
			for _, field := range f.Fields {
				if field.Key == "choice" && field.Kind == "choice" && a.Reason == "" {
					choices = field.Choices
				}
			}
		}
		if a.Reason != "" {
			parts = append(parts, a.Reason)
		}
	}
	if scope != "" {
		parts = append(parts, "scope · "+scope)
	}
	if len(choices) > 0 {
		parts = append(parts, strings.Join(choices, " · "))
	}
	var rows []transcriptRow
	for _, part := range parts {
		for para := range strings.SplitSeq(part, "\n") {
			for _, ln := range wrapped(displaytext.SingleLine(para), max(1, p.textW-4)) {
				rows = append(rows, transcriptRow{at: pos, head: line{{text: ln, role: frostRole}}, activity: r})
				pos.offset++
			}
		}
	}
	return rows
}

func (p *passageView) inlineRequests(rows []transcriptRow) []transcriptRow {
	page := &p.book.page
	if !p.workCurrent || p.latest.Target == nil || page.Epoch != p.latest.Epoch || page.Conversation == nil || p.latest.Conversation == nil || *page.Conversation != *p.latest.Conversation {
		return rows
	}
	entries := p.waitingEntries()
	cards := make(map[string][]passageActivity)
	for _, r := range entries {
		if r.kind == "request" && r.request.Kind == "approval" && p.child == nil && p.window.WorkID == "" {
			continue // The approval has a fixed row above the draft, including while scrolling.
		}
		key, _ := r.anchorKey()
		if an, ok := p.requestSeen[key]; ok && an.target == r.target && an.epoch == r.epoch {
			cards[an.block] = append(cards[an.block], r)
		}
	}
	out := make([]transcriptRow, 0, len(rows))
	add := func(block string, pos transcriptPos) {
		for _, r := range cards[block] {
			card := p.requestCardRows(r, pos)
			out = append(out, card...)
			pos.offset += len(card)
		}
	}
	if !page.ClippedBefore || page.Revision == p.latest.Revision {
		add("", transcriptPos{0, foldPlace, 0})
	}
	for i, b := range page.Blocks {
		for len(rows) > 0 && rows[0].at.block == i {
			row := rows[0]
			rows = rows[1:]
			if q := row.question; q != nil {
				row.activity = passageActivity{kind: "saved question", id: q.ID, target: *p.latest.Target, epoch: page.Epoch, request: q}
				for _, r := range entries {
					if r.request != nil && r.request.ResponseMode == "message" && r.request.ID == q.ID && r.request.WorkID == q.WorkID {
						row.activity = r
						row.head = line{{text: r.label, role: frostRole}}
						break
					}
				}
			}
			out = append(out, row)
		}
		add(b.ID, transcriptPos{i, requestPlace, 0})
	}
	return out
}
