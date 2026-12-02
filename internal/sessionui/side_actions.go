package sessionui

import (
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

const sideAnswerTime = 5 * time.Second

type sideKey uint8

const (
	sideEditor sideKey = iota + 1
	sideDiff
)

type sideAction struct {
	ref          fleetclient.Reference
	folder       string
	branch       string
	verb         string
	reviewTarget string    // host identity observed when this create was offered
	previous     time.Time // the last checkout receipt before the start
	pending      bool      // a request to start has not answered yet
	refused      bool      // the reply refused the request, a fresh checkout read is due
	provider     string    // resolve sends a managed message
	asked        time.Time
	working      bool
}

type sideActionMsg struct {
	action *sideAction
	result fleetclient.Result
}

type sidePollMsg struct{ visit *visit }

func (m *model) answerSide(text string) {
	if m.rail.state.Side {
		m.side.answer = actionCaption{text: text, expires: m.now.Add(sideAnswerTime)}
	} else {
		m.inform(text)
	}
}

func (m *model) checkoutShortcutRefusal() string {
	if m.rail.visit == nil {
		return "no session shown"
	}
	return ""
}

func (m *model) sideShortcut(key sideKey) tea.Cmd {
	s := &m.side
	current := m.rail.visit
	if key == sideEditor {
		switch {
		case current.ref.Machine != m.client.Self():
			m.answerSide("no editor for other machines")
			return nil
		case m.client.Editor() == "":
			m.answerSide("editor not set")
			return nil
		}
	}
	if reason := m.sideUnasked(m.rowForReference(current.ref)); reason != "" {
		m.answerSide(reason)
		return nil
	}
	if s.report != nil && m.rail.state.Side {
		return m.runSideKey(key, s.report)
	}
	s.key, s.lane.trailing = key, true
	return nil
}

func (m *model) runSideKey(key sideKey, report *sideReport) tea.Cmd {
	if key == sideEditor {
		return m.openEditor(m.client.Editor(), report.Folder)
	}
	if repository := report.Repository; repository != nil {
		for _, entry := range []struct {
			show    bool
			section string
		}{
			{repository.Changed > 0, "uncommitted"},
			{repository.Committed != nil && repository.Committed.Count > 0, "committed"},
			{repository.Pushed != nil && repository.Pushed.Count > 0, "pushed"},
			{repository.Upstream != nil && repository.Upstream.Behind > 0 && repository.OldCopies == 0, "behind"},
		} {
			if entry.show {
				return m.openCheckoutReader(report.ref, report.Folder, entry.section, "")
			}
		}
	}
	m.answerSide("no changes to read")
	return nil
}

func (m *model) sideFooter(report *sideReport) line {
	const leftWidth = 21
	const rightEdge = compositor.SideColumns - 1
	var verb, left, right string
	var conflicts int
	var canPush bool
	var running *checkout.Running
	if report != nil {
		running = report.Running
		if len(report.Next) == 1 {
			verb = report.Next[0]
			switch verb {
			case "commit", "pull":
				left = verb
			case "resolve":
				if report.Repository != nil {
					conflicts = report.Repository.Conflicts
				}
			}
		}
		if report.Push != nil {
			right, canPush = "push", report.Push.Ready
		}
	}

	action := m.side.action
	busy := action != nil || running != nil || report.needsRefresh()
	switch {
	case action != nil && action.pending:
		if action.verb == "push" {
			right = "push…"
		} else if action.verb != "pr" {
			left, conflicts = "starting…", 0
		}
	case running != nil:
		switch running.Step {
		case "push":
			right = "pushing…"
		case "message":
			left, conflicts = "writing the message…", 0
		case "commit":
			left, conflicts = "committing…", 0
		case "pull":
			left, conflicts = "pulling…", 0
		}
	case action != nil && action.verb != "pr":
		switch {
		case action.verb == "push":
			right = "push…"
		case !action.asked.IsZero():
			left, conflicts = "asked "+action.provider+" "+sideTime(action.asked, m.now), 0
		default:
			left, conflicts = "checking…", 0
		}
	}

	row := line{{text: " "}}
	var slot line
	switch {
	case conflicts > 0:
		noun := "conflicts"
		if conflicts == 1 {
			noun = "conflict"
		}
		number := ansi.Truncate(strconv.Itoa(conflicts), leftWidth-11, "…")
		slot = line{{text: "→ ", role: quietRole}, {text: "resolve "},
			{text: number, role: emberRole, bold: true},
			{text: " " + ansi.Truncate(noun, leftWidth-11-ansi.StringWidth(number), "…")}}
	case left != "" && !busy:
		slot = line{{text: "→ ", role: quietRole}, {text: left}}
	case left != "":
		slot = line{{text: "  "}, {text: ansi.Truncate(left, leftWidth-1, "…"), role: quietRole}}
	}
	if len(slot) > 0 && !busy {
		label := slot[1:]
		for i := range label {
			label[i].under = ansi.UnderlineSingle
		}
		slot = append(slot, span{text: strings.Repeat(" ", leftWidth-slot.width())})
		slot.mark(report.control(pointerCheckoutSteps, verb))
	}
	row = append(row, slot...)
	if !canPush || busy {
		return sideRight(row, right, quietRole, false, rightEdge)
	}
	const rightWidth = 7
	row = append(row, span{text: strings.Repeat(" ", rightEdge-rightWidth-row.width())})
	slot = line{{text: strings.Repeat(" ", rightWidth-len(right))}, {text: right, under: ansi.UnderlineSingle}}
	slot.mark(report.control(pointerCheckoutSteps, "push"))
	return append(row, slot...)
}

// A successful commit needs its own receipt only when the subject cannot fit.
func (m *model) sideReceipt(report *sideReport) (string, bool) {
	s := &m.side
	if s.answer.text != "" && m.now.Before(s.answer.expires) {
		return s.answer.text, false
	}
	if report == nil || report.Last == nil || report.needsRefresh() || !m.now.Before(s.resultUntil) {
		return "", false
	}
	last := report.Last
	if failed := last.Failed; failed != nil {
		if failed.Step == "pr" && (report.PullRequest != nil || report.PullRequestOutcomeUnknown) {
			return "", false
		}
		return failed.Step + ": " + failed.Line, false
	}
	if len(last.Steps) == 1 {
		switch last.Steps[0] {
		case "commit":
			return "", true
		case "pull":
			return "pulled", false
		}
	}
	return "", false
}

// Review belongs to the published branch. A known link remains usable during a Git write.
func (m *model) sideReview(report *sideReport) line {
	if report == nil || report.Repository == nil {
		return nil
	}
	a := m.side.action
	creating := a != nil && a.verb == "pr" && !a.refused
	if creating && a.pending || report.Running != nil && report.Running.Step == "pr" {
		return sideWords("creating pull request…", quietRole)
	}

	switch {
	case report.PullRequest != nil:
		return pullRequestLink(report, m.side.copyReview)
	case creating || report.needsRefresh() && slices.Equal(report.Last.Steps, []string{"pr"}):
		return sideWords("checking pull request…", quietRole)
	case report.PullRequestOutcomeUnknown || m.side.unknownReview != nil:
		return sideWords("pr outcome unknown", quietRole)
	case report.CanCreatePullRequest && report.PullRequestTarget != "" && report.Running == nil && a == nil && !report.needsRefresh():
		target := report.control(pointerCheckoutSteps, "pr")
		target.reviewTarget = report.PullRequestTarget
		return pullRequestLine("→", "create pull request", "", target)
	default:
		return nil
	}
}

func pullRequestLink(report *sideReport, copyTarget pointerTarget) line {
	pr := report.PullRequest
	if pr == nil || pr.Number <= 0 || checkout.PullRequestNumber(pr.URL) != pr.Number {
		return nil
	}
	sign, label, status := "↗", "pr #"+strconv.Itoa(pr.Number), pr.Checks
	if pr.State == "MERGED" || pr.State == "CLOSED" {
		status = strings.ToLower(pr.State)
	}
	target := report.control(pointerVisitReview, pr.URL)
	if copyTarget == target {
		sign, label, status = "→", "copy "+label+" url", "open failed"
		target.kind = pointerCopyReview
	}
	return pullRequestLine(sign, label, status, target)
}

func pullRequestLine(sign, label, status string, target pointerTarget) line {
	row := line{{text: " "}, {text: sign, role: quietRole}, {text: " "}, {text: label, under: ansi.UnderlineSingle}}
	return sideControl(sideRight(row, status, quietRole, false, compositor.SideColumns-1), target)
}

func (r *sideReport) control(kind pointerKind, value string) pointerTarget {
	return pointerTarget{kind: kind, ref: r.ref, folder: r.Folder, branch: sideBranch(r.Repository), value: value}
}

func sideBranch(repository *checkout.Repository) string {
	if repository == nil {
		return ""
	}
	if repository.Branch == "" {
		return repository.Head
	}
	return repository.Branch
}

func (m *model) startSideAction(target pointerTarget) tea.Cmd {
	s := &m.side
	if s.action != nil || s.report == nil || s.report.Running != nil || s.report.needsRefresh() {
		return nil
	}
	action := &sideAction{
		ref: target.ref, folder: target.folder, branch: target.branch, verb: target.value, pending: true,
		reviewTarget: target.reviewTarget,
	}
	if last := s.report.Last; last != nil {
		action.previous = last.At
	}
	s.action, s.answer = action, actionCaption{}
	client, ctx := m.client, m.ctx
	if target.value == "resolve" {
		action.provider = "agent"
		if row := m.rowForReference(target.ref); row != nil && row.Session.Agent != nil && row.Session.Agent.Provider != "" {
			action.provider = row.Session.Agent.Provider
			action.working = row.Session.TerminalStatus.Activity == api.ActivityWorking
		}
		return func() tea.Msg {
			read := client.Checkout(ctx, target.ref)
			if !read.OK {
				return sideActionMsg{action, read}
			}
			report := sideReport{Report: read.Value.(checkout.Report)}
			if report.Folder != target.folder || sideBranch(report.Repository) != target.branch ||
				report.Running != nil || report.needsRefresh() || !slices.Equal(report.Next, []string{"resolve"}) {
				return sideActionMsg{action, fleetclient.Result{Error: &fleetclient.Failure{
					Code: "CheckoutChanged", Dispatch: "not_sent", Message: "checkout changed. click again.",
				}}}
			}
			result := client.Execute(ctx, fleetclient.Request{
				Operation: "send", Ref: target.ref, Text: "resolve the merge conflicts in this checkout.",
			})
			return sideActionMsg{action, result}
		}
	}
	return func() tea.Msg {
		return sideActionMsg{action, client.CheckoutSteps(ctx, target.ref, target.folder, target.branch, []string{target.value}, target.reviewTarget)}
	}
}

func (m *model) acceptSideAction(message sideActionMsg) tea.Cmd {
	s, action := &m.side, message.action
	if s.action != action {
		return nil
	}
	action.pending = false
	result := message.result
	if !result.OK && (result.Error.Dispatch != "unknown" || action.provider != "") {
		action.refused = true
		text := result.Error.Message
		if result.Error.Dispatch == "unknown" {
			text = "unknown"
		} else if text == "" {
			text = result.Error.Code
		}
		m.answerSide(text)
	}
	if result.OK && action.provider != "" {
		action.asked = m.now
		if index := m.peerIndex(action.ref.Machine); index >= 0 {
			return m.refreshInventory(index, true)
		}
		return nil
	}
	// Only a read started after the start attempt can settle its outcome.
	s.lane.fence()
	s.lane.trailing = true
	return nil
}

func (a *sideAction) matches(report *sideReport) bool {
	return a.ref == report.ref && a.folder == report.Folder && a.branch == sideBranch(report.Repository) &&
		(a.verb != "pr" || a.reviewTarget == report.PullRequestTarget)
}

func (m *model) reconcileSideAction(report *sideReport) {
	s, a := &m.side, m.side.action
	if u := s.unknownReview; u != nil && (!u.matches(report) || report.CanCreatePullRequest || report.PullRequest != nil) {
		s.unknownReview = nil
	}
	if a != nil && !a.matches(report) {
		s.action, a = nil, nil
	}
	if report.needsRefresh() {
		s.lane.trailing = true
		return
	}
	if last := report.Last; last != nil {
		old := s.report
		if old == nil && report.ObservedAt.Sub(last.At) < sideAnswerTime ||
			old != nil && (old.needsRefresh() || old.Last == nil || !old.Last.At.Equal(last.At)) {
			s.resultUntil = m.now.Add(sideAnswerTime)
		}
	}
	switch {
	case a != nil && a.pending:
	case a != nil && a.refused:
		s.action = nil
	case a != nil && a.provider != "":
		if report.Repository == nil || report.Repository.Conflicts == 0 {
			s.action = nil
		}
	case report.Running != nil:
		if a == nil {
			verb := report.Running.Step
			if verb == "message" {
				verb = "commit"
			}
			a = &sideAction{ref: report.ref, folder: report.Folder, branch: sideBranch(report.Repository), verb: verb}
			if verb == "pr" {
				a.reviewTarget = report.PullRequestTarget
			}
			if report.Last != nil {
				a.previous = report.Last.At
			}
			s.action = a
		}
	case a != nil:
		s.action = nil
		if report.Last != nil && report.Last.At.After(a.previous) && slices.Equal(report.Last.Steps, []string{a.verb}) {
			return
		}
		if a.verb != "pr" {
			m.answerSide(a.verb + ": outcome unknown")
		} else if a.reviewTarget != "" && report.PullRequest == nil && !report.CanCreatePullRequest {
			s.unknownReview = a
		}
	}
}

func (m *model) sidePoll() tea.Cmd {
	s := &m.side
	if s.polling || !m.rail.state.Side || s.action == nil && (s.report == nil || s.report.Running == nil) {
		return nil
	}
	s.polling = true
	visit := s.visit
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return sidePollMsg{visit: visit} })
}
