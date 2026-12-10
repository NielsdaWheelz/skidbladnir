package sessionui

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type statusForeground interface{ foregroundStatus() }
type statusQuestion struct {
	text, yes string
	bodyFits  bool
}
type statusWorking struct{ text string }
type statusProgress struct{ text string }
type statusResize struct{ text string }

func (statusQuestion) foregroundStatus() {}
func (statusWorking) foregroundStatus()  {}
func (statusProgress) foregroundStatus() {}
func (statusResize) foregroundStatus()   {}

func (q statusQuestion) prompt() string {
	return displaytext.SingleLine(q.text) + " [" + q.yes + "/n]"
}

func (q statusQuestion) fits(width int) bool {
	return q.bodyFits && ansi.StringWidth(q.prompt()) <= width
}

type statusResult interface{ resultStatus() }
type statusReceipt struct{ text string }
type statusFailure struct{ text string }
type statusUnconfirmed struct{ text string }

func (statusReceipt) resultStatus()     {}
func (statusFailure) resultStatus()     {}
func (statusUnconfirmed) resultStatus() {}

type statusCondition interface{ conditionStatus() }
type statusIssue struct{ kind, machine, source, subject, text string }
type statusFirstLoad struct{ text string }
type statusLateNotice struct {
	operation statusOperation
	text      string
}

func (statusIssue) conditionStatus()     {}
func (statusFirstLoad) conditionStatus() {}

type statusOperation uint64

type statusSlot interface{ statusSlot() }
type statusPending struct {
	deadline time.Time
	copy     string
}
type statusSettled struct {
	outcome statusResult
	expires time.Time
	cancel  *statusSurface
}

func (statusPending) statusSlot() {}
func (statusSettled) statusSlot() {}

type statusWake struct {
	operation statusOperation
	at        time.Time
}

type windowStatus struct {
	operation   statusOperation
	slot        statusSlot
	outstanding map[statusOperation]struct{}
	late        []statusLateNotice
	now         time.Time
	scheduled   statusWake
	inspection  *statusInspection
	painted     statusInspectionKey
	question    statusQuestion
	version     uint64
}

func (s *windowStatus) begin() statusOperation {
	s.operation++
	s.slot = statusPending{deadline: s.now.Add(150 * time.Millisecond)}
	return s.operation
}

func (s *windowStatus) track(operation statusOperation) {
	if s.outstanding == nil {
		s.outstanding = make(map[statusOperation]struct{})
	}
	s.outstanding[operation] = struct{}{}
}

func (s *windowStatus) beginEffect() statusOperation {
	operation := s.begin()
	s.track(operation)
	return operation
}

func (s *windowStatus) beginWork(text string) statusOperation {
	operation := s.beginEffect()
	pending := s.slot.(statusPending)
	pending.copy = text
	s.slot = pending
	return operation
}

func (s *windowStatus) finish(operation statusOperation, outcome statusResult) {
	_, outstanding := s.outstanding[operation]
	delete(s.outstanding, operation)
	if _, pending := s.slot.(statusPending); operation == s.operation && pending {
		settled := statusSettled{outcome: outcome}
		if _, receipt := outcome.(statusReceipt); receipt {
			settled.expires = s.now.Add(1500 * time.Millisecond)
		}
		s.slot = settled
		return
	}
	if failure, ok := outcome.(statusFailure); outstanding && ok && failure.text != "" {
		s.late = append(s.late, statusLateNotice{operation, failure.text})
	}
}

func (s *windowStatus) result() statusResult {
	settled, _ := s.slot.(statusSettled)
	if settled.expires.IsZero() || s.now.Before(settled.expires) {
		return settled.outcome
	}
	return nil
}

func (s *windowStatus) publish(outcome statusResult) {
	s.finish(s.begin(), outcome)
}

type statusSurface struct {
	shown shownKey
	view  selectedView
}

func (s *windowStatus) pressCancel(surface statusSurface, text string) bool {
	if slot, ok := s.slot.(statusSettled); ok && slot.cancel != nil && *slot.cancel == surface && s.now.Before(slot.expires) {
		s.slot = nil
		return true
	}
	s.begin()
	s.slot = statusSettled{outcome: statusReceipt{text}, expires: s.now.Add(time.Second), cancel: &surface}
	return false
}

func (s *windowStatus) disarmCancel() {
	if slot, ok := s.slot.(statusSettled); ok && slot.cancel != nil {
		s.slot = nil
	}
}

func (s *windowStatus) fail(text string) {
	if text != "" {
		s.publish(statusFailure{text})
	}
}

func (s *windowStatus) deadline() statusWake {
	switch slot := s.slot.(type) {
	case statusPending:
		return statusWake{s.operation, slot.deadline}
	case statusSettled:
		return statusWake{s.operation, slot.expires}
	default:
		return statusWake{}
	}
}

func (s *windowStatus) updateClock(message tea.Msg, now time.Time) bool {
	if timer, ok := message.(statusWake); ok {
		if s.deadline() == timer {
			s.now, s.scheduled = now, statusWake{}
		}
		return true
	}
	s.now = now
	return false
}

func (s *windowStatus) wake(foreground statusForeground) tea.Cmd {
	if pending, ok := s.slot.(statusPending); ok && pending.copy == "" {
		if _, working := foreground.(statusWorking); !working {
			return nil
		}
	}
	deadline := s.deadline()
	if s.scheduled == deadline || !s.now.Before(deadline.at) {
		return nil
	}
	s.scheduled = deadline
	return tea.Tick(time.Until(deadline.at), func(time.Time) tea.Msg { return deadline })
}

type statusIssueIdentity struct {
	kind, machine, source, subject string
	operation                      statusOperation
}

type statusEntry struct {
	id              statusIssueIdentity
	summary, detail string
	catalog         bool
	action          *savedStatusAction
}

type statusInspectionKey struct {
	id     statusIssueIdentity
	action savedStatusAction
	use    bool
}

type statusInspection struct {
	selected statusIssueIdentity
	armed    statusInspectionKey
	offset   *int
}

type statusPresentation struct {
	row, inspectionHints   line
	inspector              []line
	entries                []statusEntry
	failure                string
	selected, scroll, body int
	top                    int
	key                    statusInspectionKey
	question               statusQuestion
	questionFits           bool
	issueCount             int
}

func (s *windowStatus) frame(foreground statusForeground, conditions []statusCondition, width, bodyWidth, bodyHeight int) statusPresentation {
	var shown statusPresentation
	for _, late := range s.late {
		shown.entries = append(shown.entries, statusEntry{
			id: statusIssueIdentity{operation: late.operation}, summary: late.text,
		})
	}
	var loading string
	for _, condition := range conditions {
		var issue statusIssue
		var entry statusEntry
		switch c := condition.(type) {
		case statusFirstLoad:
			loading = c.text
			continue
		case statusIssue:
			issue = c
		case statusCatalog:
			issue, entry.detail, entry.catalog, entry.action = c.issue, c.detail, true, c.action
		}
		entry.id = statusIssueIdentity{kind: issue.kind, machine: issue.machine, source: issue.source, subject: issue.subject}
		entry.summary = issue.text
		shown.entries = append(shown.entries, entry)
	}
	shown.issueCount = len(shown.entries)
	result := s.result()
	failed, _ := result.(statusFailure)
	unknown, _ := result.(statusUnconfirmed)
	receipt, _ := result.(statusReceipt)
	failure := cmp.Or(failed.text, unknown.text)
	shown.failure = failure
	if failure != "" {
		shown.issueCount++
	}
	if s.inspection != nil {
		shown.inspect(*s.inspection, failure, bodyWidth, bodyHeight)
		if bodyHeight < 2 || bodyWidth < 12 {
			shown.row = statusLine("enlarge to inspect", quietRole, width)
			shown.inspectionHints = statusLine("esc back", quietRole, width)
			return shown
		}
	}
	if q, ok := foreground.(statusQuestion); ok {
		question := q.prompt()
		shown.questionFits = q.fits(width)
		if shown.questionFits {
			shown.question = q
		} else {
			question = "enlarge to confirm [n cancels]"
		}
		shown.row = statusLine(question, goldRole, width)
		return shown
	}
	if resize, ok := foreground.(statusResize); ok {
		shown.row = statusLine(resize.text, goldRole, width)
		return shown
	}
	if progress, ok := foreground.(statusProgress); ok {
		shown.row = statusLine(progress.text, quietRole, width)
		return shown
	}
	if pending, ok := s.slot.(statusPending); ok && !s.now.Before(pending.deadline) {
		work, _ := foreground.(statusWorking)
		if text := cmp.Or(pending.copy, work.text); text != "" {
			shown.row = statusLine(text, quietRole, width)
			return shown
		}
	}
	switch {
	case failure != "":
		shown.row = issueLine(failure, false, len(shown.entries), width)
	case receipt.text != "":
		shown.row = statusLine(receipt.text, inkRole, width)
	case len(shown.entries) > 0:
		first := shown.entries[0]
		shown.row = issueLine(first.summary, first.catalog, len(shown.entries)-1, width)
	default:
		shown.row = statusLine(loading, quietRole, width)
	}
	return shown
}

func (shown *statusPresentation) inspect(selection statusInspection, failure string, width, height int) {
	if width < 12 || height < 2 {
		return
	}
	shown.selected = slices.IndexFunc(shown.entries, func(e statusEntry) bool { return e.id == selection.selected })
	var rows []line
	add := func(text string, color role) {
		for _, row := range wrapped(displaytext.SingleLine(text), width) {
			rows = append(rows, statusLine(row, color, width))
		}
	}
	if failure != "" {
		add("error · "+failure, emberRole)
	}
	selectedRow, selectedEnd := -1, -1
	for i, entry := range shown.entries {
		if i != shown.selected {
			add(issueText(entry.summary, entry.catalog), quietRole)
			continue
		}
		selectedRow = len(rows)
		add("› "+issueText(entry.summary, entry.catalog), emberRole)
		selectedEnd = len(rows)
		if entry.detail != "" {
			add(entry.detail, inkRole)
		}
	}
	if shown.issueCount == 0 {
		add("no current issues", quietRole)
	}
	shown.body = height - 1
	shown.scroll = max(0, len(rows)-shown.body)
	if selection.offset != nil {
		shown.top = min(*selection.offset, shown.scroll)
	} else {
		shown.top = min(max(0, selectedEnd-shown.body), selectedRow, shown.scroll)
		shown.top = max(0, shown.top)
	}
	end := min(len(rows), shown.top+shown.body)
	shown.inspector = append([]line{statusLine("current issues", inkRole, width)}, rows[shown.top:end]...)
	hints := "esc back"
	if selectedRow >= shown.top && selectedEnd <= end {
		entry := shown.entries[shown.selected]
		if entry.action != nil && len(hints)+len("  enter show saved chats") <= width {
			candidate := statusInspectionKey{id: entry.id, action: *entry.action, use: true}
			if selection.armed == candidate {
				shown.key = candidate
				hints += "  enter show saved chats"
			}
		}
		if entry.id.operation != 0 && len(hints)+len("  d dismiss") <= width {
			shown.key.id = entry.id
			hints += "  d dismiss"
		}
	}
	if len(shown.entries) > 0 {
		hints += "  ↑↓ select"
	}
	if shown.scroll > 0 {
		hints += "  pgup/pgdn scroll"
	}
	shown.inspectionHints = statusLine(hints, quietRole, width)
}

func (s *windowStatus) record(shown statusPresentation, changed bool) {
	if changed || s.painted != shown.key || s.question != shown.question {
		s.painted, s.question = shown.key, shown.question
		s.version++
	}
	if s.inspection != nil && s.inspection.armed != shown.key {
		s.inspection.armed = statusInspectionKey{}
	}
}

func (s *statusInspection) selectEntry(entry statusEntry) {
	s.selected, s.offset = entry.id, nil
	s.armed = statusInspectionKey{}
	if entry.action != nil {
		s.armed = statusInspectionKey{id: entry.id, action: *entry.action, use: true}
	}
}

func (s *windowStatus) inspectKey(key tea.KeyPressMsg, shown statusPresentation) (bool, *savedStatusAction) {
	if s.inspection == nil {
		if key.String() != "f2" || shown.issueCount == 0 {
			return false, nil
		}
		s.inspection = &statusInspection{}
		if len(shown.entries) > 0 {
			s.inspection.selectEntry(shown.entries[0])
		}
		top := 0
		s.inspection.offset = &top
		return true, nil
	}
	switch key.String() {
	case "esc", "f2":
		s.inspection = nil
	default:
		if shown.body > 0 {
			return true, s.inspectSelection(key.String(), shown)
		}
	}
	return true, nil
}

func (s *windowStatus) inspectSelection(key string, shown statusPresentation) *savedStatusAction {
	selection := s.inspection
	switch key {
	case "up", "down":
		if n := len(shown.entries); n > 0 {
			i := shown.selected
			if i < 0 || key == "down" {
				i++
			} else {
				i--
			}
			selection.selectEntry(shown.entries[max(0, min(i, n-1))])
		}
	case "pgup":
		top := max(0, shown.top-shown.body)
		selection.offset = &top
	case "pgdown":
		top := min(shown.scroll, shown.top+shown.body)
		selection.offset = &top
	case "d":
		if shown.key == s.painted && shown.key.id.operation != 0 {
			s.late = slices.DeleteFunc(s.late, func(issue statusLateNotice) bool { return issue.operation == shown.key.id.operation })
			selection.selected, selection.offset = statusIssueIdentity{}, nil
		}
	case "enter":
		if shown.key.use && shown.key == s.painted {
			action := shown.key.action
			s.inspection = nil
			return &action
		}
	}
	return nil
}

func statusLine(text string, tone role, width int) line {
	if text == "" || width <= 0 {
		return nil
	}
	return line{{text: ansi.Truncate(displaytext.SingleLine(text), width, "…"), role: tone}}
}

func issueText(text string, catalog bool) string {
	if catalog {
		return text
	}
	return "error · " + text
}

func issueLine(text string, catalog bool, more, width int) line {
	if more == 0 {
		return statusLine(issueText(text, catalog), emberRole, width)
	}
	suffix := "+" + strconv.Itoa(more)
	if width <= len(suffix)+2 {
		return statusLine(suffix, emberRole, width)
	}
	return append(statusLine(issueText(text, catalog), emberRole, width-len(suffix)-2), span{text: "  " + suffix, role: quietRole})
}

type statusFocus struct{ machine, subject string }

func orderedStatus(conditions []statusCondition, focus statusFocus) []statusCondition {
	key := func(condition statusCondition) statusIssue {
		switch c := condition.(type) {
		case statusIssue:
			return c
		case statusCatalog:
			return c.issue
		default:
			return statusIssue{}
		}
	}
	rank := func(i statusIssue) int {
		switch {
		case focus.subject != "" && i.subject == focus.subject:
			return 0
		case focus.machine != "" && i.machine == focus.machine:
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(conditions, func(a, b statusCondition) int {
		x, y := key(a), key(b)
		return cmp.Or(cmp.Compare(rank(x), rank(y)), cmp.Compare(x.machine, y.machine), cmp.Compare(x.source, y.source), cmp.Compare(x.subject, y.subject))
	})
	seen := make(map[statusIssueIdentity]bool)
	return slices.DeleteFunc(conditions, func(condition statusCondition) bool {
		if _, loading := condition.(statusFirstLoad); loading {
			return false
		}
		i := key(condition)
		id := statusIssueIdentity{kind: i.kind, machine: i.machine, source: i.source, subject: i.subject}
		drop := i.text == "" || seen[id]
		seen[id] = true
		return drop
	})
}

const issuesHint = "f2 issues"

func statusHints(hints line, count, width int) line {
	if count == 0 || width < len(issuesHint) {
		return hints
	}
	if len(hints) == 0 || width-hints.width() < len(issuesHint)+2 {
		return statusLine(issuesHint, quietRole, width)
	}
	return append(hints, span{text: "  " + issuesHint, role: quietRole})
}

type passageClipboardResult struct {
	statusOperation
	err       error
	subject   string
	requested bool
}

func (s *windowStatus) completeClipboard(msg passageClipboardResult) {
	var outcome statusResult = statusReceipt{"copied"}
	if msg.err != nil {
		outcome = statusFailure{"could not copy " + msg.subject}
	} else if msg.requested {
		outcome = statusReceipt{"copy requested"}
	}
	s.finish(msg.statusOperation, outcome)
}

func (s *windowStatus) copy(ctx context.Context, text, subject string) tea.Cmd {
	operation := s.begin()
	command := viewerCopy(ctx, text, operation, subject)
	if command == nil {
		s.finish(operation, statusFailure{"clipboard unavailable · " + subject})
	} else {
		s.track(operation)
		s.slot = statusPending{deadline: s.now.Add(150 * time.Millisecond), copy: "copying " + subject + "…"}
	}
	return command
}

func terminalClipboard(text string, operation statusOperation, subject string) tea.Cmd {
	return tea.Sequence(tea.SetClipboard(text), func() tea.Msg {
		return passageClipboardResult{statusOperation: operation, subject: subject, requested: true}
	})
}
