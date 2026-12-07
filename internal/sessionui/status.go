package sessionui

import (
	"cmp"
	"slices"
	"strconv"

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

func (statusQuestion) foregroundStatus() {}
func (statusWorking) foregroundStatus()  {}

type statusResult interface{ resultStatus() }

type statusSuccess struct{ text string }
type statusFailure struct{ text string }

func (statusSuccess) resultStatus() {}
func (statusFailure) resultStatus() {}

type statusCondition interface{ conditionStatus() }

type statusIssue struct{ kind, machine, source, subject, text string }
type statusInfo struct{ source, text string }

func (statusIssue) conditionStatus() {}
func (statusInfo) conditionStatus()  {}

type statusPresentation struct {
	row                    line
	questionFits           bool
	additional, issueCount int
}

func presentStatus(foreground statusForeground, result statusResult, conditions []statusCondition, width int) statusPresentation {
	var out statusPresentation
	var first statusIssue
	var info statusInfo
	for _, condition := range conditions {
		switch c := condition.(type) {
		case statusIssue:
			if out.issueCount == 0 {
				first = c
			}
			out.issueCount++
		case statusInfo:
			if info.text == "" {
				info = c
			}
		}
	}
	out.additional = max(0, out.issueCount-1)
	switch phase := foreground.(type) {
	case statusQuestion:
		question := displaytext.SingleLine(phase.text) + " [" + phase.yes + "/n]"
		out.questionFits = phase.bodyFits && ansi.StringWidth(question) <= width
		if !out.questionFits {
			question = "enlarge to confirm [n cancels]"
		}
		out.row = statusLine(question, goldRole, width)
		return out
	case statusWorking:
		out.row = statusLine(phase.text, quietRole, width)
		return out
	}
	switch r := result.(type) {
	case statusSuccess:
		out.row = statusLine(r.text, inkRole, width)
	case statusFailure:
		out.row = errorLine(r.text, width)
	default:
		if out.issueCount == 0 {
			out.row = statusLine(info.text, quietRole, width)
		} else {
			suffix := ""
			if out.additional > 0 {
				suffix = "  +" + strconv.Itoa(out.additional)
			}
			if width <= ansi.StringWidth(suffix) {
				out.row = statusLine("+"+strconv.Itoa(out.issueCount), emberRole, width)
			} else {
				out.row = errorLine(first.text, width-ansi.StringWidth(suffix))
				if suffix != "" {
					out.row = append(out.row, span{text: suffix, role: quietRole})
				}
			}
		}
	}
	return out
}

func statusLine(text string, tone role, width int) line {
	if text == "" || width <= 0 {
		return nil
	}
	return line{{text: ansi.Truncate(displaytext.SingleLine(text), width, "…"), role: tone}}
}

func errorLine(text string, width int) line {
	return statusLine("error · "+text, emberRole, width)
}

type statusFocus struct{ machine, subject string }

func orderedStatus(conditions []statusCondition, focused statusFocus) []statusCondition {
	type issueKey struct{ kind, machine, source, subject string }
	seen := make(map[issueKey]bool)
	issues := make([]statusIssue, 0, len(conditions))
	var info []statusCondition
	for _, condition := range conditions {
		if i, ok := condition.(statusIssue); ok {
			key := issueKey{i.kind, i.machine, i.source, i.subject}
			if i.text != "" && !seen[key] {
				seen[key] = true
				issues = append(issues, i)
			}
		} else {
			info = append(info, condition)
		}
	}
	rank := func(i statusIssue) int {
		switch {
		case focused.subject != "" && i.subject == focused.subject:
			return 0
		case focused.machine != "" && i.machine == focused.machine:
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(issues, func(a, b statusIssue) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.machine, b.machine),
			cmp.Compare(a.source, b.source), cmp.Compare(a.subject, b.subject))
	})
	out := make([]statusCondition, 0, len(issues)+len(info))
	for _, issue := range issues {
		out = append(out, issue)
	}
	return append(out, info...)
}

type statusOperation uint64

type windowStatus struct {
	operation  statusOperation
	result     statusResult
	issuesOpen bool
	issueTop   int
}

func (s *windowStatus) begin() statusOperation {
	s.operation++
	s.result = nil
	return s.operation
}

func (s *windowStatus) finish(operation statusOperation, result statusResult) {
	if s.operation == operation {
		s.result = result
	}
}

func (s *windowStatus) inform(text string) {
	if text != "" {
		s.finish(s.operation, statusSuccess{text})
	}
}

func (s *windowStatus) fail(text string) { s.finish(s.operation, statusFailure{text}) }

func (s *windowStatus) issuesKey(key tea.KeyPressMsg, count, bodyHeight int) bool {
	if !s.issuesOpen {
		if key.String() != "f2" || count == 0 {
			return false
		}
		s.issuesOpen, s.issueTop = true, 0
		return true
	}
	limit := max(0, count-max(1, bodyHeight-1))
	s.issueTop = min(s.issueTop, limit)
	switch key.String() {
	case "esc", "f2":
		s.issuesOpen = false
	case "down", "j":
		s.issueTop = min(s.issueTop+1, limit)
	case "up", "k":
		s.issueTop = max(0, s.issueTop-1)
	}
	return true
}

func issueRows(conditions []statusCondition, width int) []line {
	var rows []line
	for _, condition := range conditions {
		if issue, ok := condition.(statusIssue); ok {
			for _, text := range wrapped(displaytext.SingleLine("error · "+issue.text), max(1, width)) {
				rows = append(rows, statusLine(text, emberRole, width))
			}
		}
	}
	return rows
}

func (s *windowStatus) issueBody(conditions []statusCondition, width, height int) []line {
	if height <= 0 {
		return nil
	}
	rows := []line{statusLine("current issues", inkRole, width)}
	issues := issueRows(conditions, width)
	if len(issues) == 0 {
		issues = append(issues, statusLine("no current issues", quietRole, width))
	}
	top := min(s.issueTop, max(0, len(issues)-height+1))
	return append(rows, issues[top:min(len(issues), top+height-1)]...)
}

func statusHints(hints line, count, width int) line {
	const text = "f2 issues"
	if count == 0 || width < len(text) {
		return hints
	}
	if len(hints) == 0 {
		return statusLine(text, quietRole, width)
	}
	if room := width - hints.width() - len(text); room >= 2 {
		return append(hints, span{text: "  " + text, role: quietRole})
	}
	return hints
}
