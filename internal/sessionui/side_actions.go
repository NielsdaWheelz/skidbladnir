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

type sideKey uint8

const (
	sideEditor sideKey = iota + 1
	sideDiff
)

type sideAction struct {
	operation    statusOperation
	ref          fleetclient.Reference
	folder       string
	branch       string
	verb         string
	delivery     string    // the persisted chat command's action id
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

type sideResolveReady struct {
	action    *sideAction
	shown     shownKey
	workspace string
}

type sidePollMsg struct{ shown shownKey }

func (m *model) checkoutShortcutRefusal() string {
	if m.shown().ref.IsZero() {
		return "no session shown"
	}
	return ""
}

func (m *model) sideShortcut(key sideKey) tea.Cmd {
	s := &m.side
	current := m.shown()
	if key == sideEditor {
		switch {
		case current.ref.Machine != m.client.Self():
			m.fail("no editor for other machines")
			return nil
		case m.client.Editor() == "":
			m.fail("editor not set")
			return nil
		}
	}
	if _, reason := m.sideCheckout(m.rowForReference(current.ref)); reason != "" {
		m.fail(reason)
		return nil
	}
	if s.report != nil && s.report.shown == current && m.sideDrawn() && (key == sideEditor || s.report.detailState == "ready") {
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
				return m.openCheckoutReader(report.shown.ref, report.Folder, entry.section, "")
			}
		}
	}
	m.fail("no changes to read")
	return nil
}

func (m *model) sideForeground() statusForeground {
	a := m.side.action
	if a == nil || a.operation == 0 || a.operation != m.status.operation || a.refused || !a.asked.IsZero() {
		return nil
	}
	if a.verb == "pr" {
		return statusWorking{"creating pull request…"}
	}
	return statusWorking{a.verb + " in progress…"}
}

func (m *model) sideFooter(report *sideReport) line {
	const leftWidth = 21
	const rightEdge = compositor.SideColumns - 1
	var verb, left, right string
	var conflicts int
	var canPush bool
	if report != nil {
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

	busy := m.side.action != nil || report != nil && (report.Running != nil || report.needsRefresh())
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

// Review belongs to the published branch. A known link remains usable during a Git write.
func (m *model) sideReview(report *sideReport) line {
	if report == nil || report.Repository == nil {
		return nil
	}
	a := m.side.action
	switch {
	case report.PullRequest != nil:
		return pullRequestLink(report, m.side.copyReview)
	case report.PullRequestOutcomeUnknown || m.side.unknownReview != nil:
		return nil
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
		sign, label, status = "→", "copy "+label+" url", ""
		target.kind = pointerCopyReview
	}
	return pullRequestLine(sign, label, status, target)
}

func pullRequestLine(sign, label, status string, target pointerTarget) line {
	row := line{{text: " "}, {text: sign, role: quietRole}, {text: " "}, {text: label, under: ansi.UnderlineSingle}}
	return sideControl(sideRight(row, status, quietRole, false, compositor.SideColumns-1), target)
}

func (r *sideReport) control(kind pointerKind, value string) pointerTarget {
	return pointerTarget{kind: kind, ref: r.shown.ref, shown: r.shown, folder: r.Folder, branch: sideBranch(r.Repository), value: value}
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
	if s.action != nil || s.report == nil || target.shown != m.shown() || s.report.shown != target.shown ||
		s.report.Running != nil || s.report.needsRefresh() {
		return nil
	}
	action := &sideAction{
		ref: target.ref, folder: target.folder, branch: target.branch, verb: target.value, pending: true,
		reviewTarget: target.reviewTarget,
	}
	if last := s.report.Last; last != nil {
		action.previous = last.At
	}
	s.action = action
	action.operation = m.status.begin()
	client, ctx := m.client, m.ctx
	if target.value == "resolve" {
		workspace := ""
		if p := m.chat(); p != nil {
			workspace = p.latest.WorkspaceCWD
		}
		authority, subject := s.report.authority, s.report.key
		action.provider = "agent"
		if row := m.rowForReference(target.ref); row != nil && row.Session.Agent != nil && row.Session.Agent.Provider != "" {
			action.provider = row.Session.Agent.Provider
			action.working = row.Session.TerminalStatus.Activity == api.ActivityWorking
		}
		return func() tea.Msg {
			read := client.CheckoutObservation(ctx, authority, target.shown.live, "detail", &subject)
			if !read.OK {
				return sideActionMsg{action, read}
			}
			o := read.Value.(checkout.Observation)
			if o.State != "ready" || o.Report == nil {
				return sideActionMsg{action, fleetclient.Failed("checkout_unavailable", "not_sent")}
			}
			report := sideReport{Report: *o.Report}
			if report.Folder != target.folder || sideBranch(report.Repository) != target.branch ||
				report.Running != nil || report.needsRefresh() || !slices.Equal(report.Next, []string{"resolve"}) {
				return sideActionMsg{action, fleetclient.Result{Error: &fleetclient.Failure{
					Code: "CheckoutChanged", Dispatch: "not_sent", Message: "checkout changed. click again.",
				}}}
			}
			if !target.shown.native {
				return sideResolveReady{action, target.shown, workspace}
			}
			result := client.Execute(ctx, fleetclient.Request{
				Operation: "send", Ref: target.ref, Text: resolveCheckoutMessage,
			})
			return sideActionMsg{action, result}
		}
	}
	return func() tea.Msg {
		return sideActionMsg{action, client.CheckoutSteps(ctx, target.ref, target.folder, target.branch, []string{target.value}, target.reviewTarget)}
	}
}

func (m *model) admitSideResolve(ready sideResolveReady) tea.Cmd {
	if m.side.action != ready.action || m.shown() != ready.shown || m.side.shown != ready.shown {
		return nil
	}
	p := m.chat()
	if p == nil || p.latest.WorkspaceCWD != ready.workspace {
		m.status.finish(ready.action.operation, statusFailure{listingChanged})
		m.side.action = nil
		m.side.owe()
		return nil
	}
	command := p.resolveCheckoutConflicts(ready.action.operation)
	if command == nil {
		m.side.action = nil
		m.side.owe()
	} else {
		ready.action.delivery = p.local.DeliveryID
	}
	return command
}

func (m *model) acceptSideAction(message sideActionMsg) tea.Cmd {
	s, action := &m.side, message.action
	if s.action != action || s.shown != m.shown() {
		return nil
	}
	action.pending = false
	result := message.result
	if !result.OK && (result.Error.Dispatch != "unknown" || action.provider != "") {
		action.refused = true
		text := result.Error.Message
		if result.Error.Dispatch == "unknown" {
			text = action.verb + " outcome unknown"
		} else if text == "" {
			text = reviewError(result.Error)
		}
		m.status.finish(action.operation, statusFailure{text})
	}
	if result.OK && action.provider != "" {
		action.asked = m.now
		m.status.finish(action.operation, statusReceipt{"asked " + action.provider + " to resolve conflicts"})
		if index := m.peerIndex(action.ref.Machine); index >= 0 {
			return m.refreshInventory(index, true)
		}
		return nil
	}
	// Only a read started after the start attempt can settle its outcome.
	s.lane.fence()
	s.owe()
	return nil
}

func (a *sideAction) matches(report *sideReport) bool {
	return a.ref == report.shown.ref && a.folder == report.Folder && a.branch == sideBranch(report.Repository) &&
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
		s.owe()
		return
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
			a = &sideAction{ref: report.shown.ref, folder: report.Folder, branch: sideBranch(report.Repository), verb: verb}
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
		if last := report.Last; last != nil && last.At.After(a.previous) && slices.Equal(last.Steps, []string{a.verb}) {
			if a.operation != 0 {
				if f := last.Failed; f != nil {
					m.status.finish(a.operation, statusFailure{f.Step + " · " + f.Line})
				} else {
					outcome := map[string]string{"commit": "committed", "pull": "pulled", "push": "pushed", "pr": "pull request created"}[a.verb]
					if outcome != "" {
						m.status.finish(a.operation, statusReceipt{outcome})
					}
				}
			}
			return
		}
		if a.verb != "pr" {
			if a.operation != 0 {
				m.status.finish(a.operation, statusFailure{a.verb + " outcome unknown"})
			}
		} else if a.reviewTarget != "" && report.PullRequest == nil && !report.CanCreatePullRequest {
			s.unknownReview = a
		}
	}
}

func (m *model) sidePoll() tea.Cmd {
	s := &m.side
	if s.polling || !m.sideDrawn() || s.action == nil && (s.report == nil || s.report.Running == nil) {
		return nil
	}
	s.polling = true
	shown := s.shown
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return sidePollMsg{shown: shown} })
}
