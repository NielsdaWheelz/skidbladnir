package sessionui

import (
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
	operation  statusOperation
	id         string
	shown      shownKey
	authority  api.LaunchHostCapabilities
	ref        fleetclient.Reference
	folder     string
	key        api.CheckoutKey
	verb       string
	delivery   string // the persisted chat command's action id
	retryDelay time.Duration
	reconcile  bool
	pending    bool   // a request to start has not answered yet
	refused    bool   // the reply refused the request, a fresh checkout read is due
	provider   string // resolve sends a managed message
	asked      time.Time
	working    bool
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

type sidePollMsg struct{ action *sideAction }
type sideRunMsg sideActionMsg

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
		return m.openEditor(m.client.Editor(), report.selectedFolder)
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
	if a.pending {
		return statusWorking{"checking checkout…"}
	}
	if a.id != "" {
		if m.side.report == nil || a.key != m.side.report.key {
			return nil
		}
		if a.retryDelay > 0 || a.reconcile {
			return statusWorking{"checking pull request result…"}
		}
		return statusWorking{"creating pull request…"}
	}
	return statusWorking{a.verb + " in progress…"}
}

func (m *model) sideFooter(report *sideReport, rowCurrent bool) line {
	const leftWidth = 21
	const rightEdge = compositor.SideColumns - 1
	var slot line
	if report != nil && report.UnavailableAction != "" {
		slot = line{{text: " " + report.UnavailableAction + " unavailable", role: quietRole}}
	}
	if report != nil && report.CanResolve && !rowCurrent {
		slot = sideWords("resolve · awaiting sessions", quietRole)
	}
	if report != nil && report.CanResolve && rowCurrent {
		conflicts := report.Repository.Conflicts
		noun := "conflicts"
		if conflicts == 1 {
			noun = "conflict"
		}
		number := ansi.Truncate(strconv.Itoa(conflicts), leftWidth-11, "…")
		slot = line{{text: " → ", role: quietRole}, {text: "resolve "},
			{text: number, role: emberRole, bold: true},
			{text: " " + ansi.Truncate(noun, leftWidth-11-ansi.StringWidth(number), "…")}}
		if m.side.action == nil {
			slot.mark(report.control(pointerCheckoutSteps, "resolve"))
		}
	}
	if report != nil && report.Push != nil {
		return sideRight(slot, "push unavailable", quietRole, false, rightEdge)
	}
	return slot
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
	case a != nil && a.id != "" && a.key == report.key:
		if a.reconcile {
			return line{{text: " checking pull request result…", role: quietRole}}
		}
		return line{{text: " creating pull request…", role: quietRole}}
	case m.side.unknownReview != nil && m.side.unknownReview.key == report.key:
		return pullRequestLine("→", "check pull request", "", report.control(pointerCheckoutSteps, "check-pr"))
	case report.PullRequestOutcomeUnknown:
		return line{{text: " pull request outcome unknown", role: quietRole}}
	case report.ReviewCommand != nil && a == nil:
		target := report.control(pointerCheckoutSteps, "pr")
		target.reviewTarget = *report.ReviewCommand
		return pullRequestLine("→", "create pull request", strings.TrimPrefix(target.reviewTarget.Base, "refs/heads/"), target)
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
	folder := r.Folder
	if kind == pointerEditor {
		folder = r.selectedFolder
	}
	return pointerTarget{kind: kind, ref: r.shown.ref, shown: r.shown, folder: folder, branch: sideBranch(r.Repository), value: value, checkoutKey: r.key}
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
		target.checkoutKey != s.report.key {
		return nil
	}
	if target.value == "resolve" {
		if row := m.rowForReference(target.ref); row == nil || !row.Available {
			m.fail("resolve · awaiting sessions")
			return nil
		}
	}
	if target.value == "check-pr" && s.unknownReview != nil && s.unknownReview.key == target.checkoutKey {
		a := s.unknownReview
		a.operation = m.status.begin()
		a.reconcile = true
		s.action, s.polling = a, true
		return m.readSideRun(a, true)
	}
	action := &sideAction{
		ref: target.ref, folder: target.folder, key: target.checkoutKey, verb: target.value, pending: true,
		shown: target.shown, authority: s.report.authority,
	}

	s.action = action
	action.operation = m.status.begin()
	client, ctx := m.client, m.ctx
	if target.value == "resolve" {
		workspace := s.report.selectedFolder
		var actor *api.PeerForeground
		authority, subject := s.report.authority, s.report.key
		action.provider = "agent"
		if row := m.rowForReference(target.ref); row != nil && row.Session.Agent != nil && row.Session.Agent.Provider != "" {
			a := row.Session.Agent
			actor = &api.PeerForeground{Provider: a.Provider, PID: a.PID, StartIdentity: a.StartIdentity}
			action.provider = a.Provider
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
			if o.SelectedFolder != workspace || !report.CanResolve {
				return sideActionMsg{action, fleetclient.Result{Error: &fleetclient.Failure{
					Code: "CheckoutChanged", Dispatch: "not_sent", Message: "checkout changed. click again.",
				}}}
			}
			if !target.shown.native {
				return sideResolveReady{action, target.shown, workspace}
			}
			result := client.Execute(ctx, fleetclient.Request{
				Operation: "send", Ref: target.ref, Text: resolveCheckoutMessage, NativeInputCWD: workspace, ReviewForeground: actor,
			})
			return sideActionMsg{action, result}
		}
	}
	if target.value != "pr" || s.report.ReviewCommand == nil || *s.report.ReviewCommand != target.reviewTarget {
		m.finishSideAction(action, statusFailure{"branch changed · review again"})
		return nil
	}
	action.id = api.NewUUID()
	request := api.CheckoutCreatePRRequest{
		Action: api.CheckoutActionRequest{Verb: api.CheckoutCreatePR, ID: action.id, Key: target.checkoutKey},
		Review: target.reviewTarget,
	}
	return func() tea.Msg {
		return sideActionMsg{action, client.CreateCheckoutPullRequest(ctx, action.authority, target.shown.live, request)}
	}
}

func (m *model) admitSideResolve(ready sideResolveReady) tea.Cmd {
	if m.side.action != ready.action || m.shown() != ready.shown || m.side.shown != ready.shown {
		return nil
	}
	p, row := m.chat(), m.rowForReference(ready.action.ref)
	if p == nil || row == nil || !row.Available || p.latest.WorkspaceCWD != ready.workspace {
		m.status.finish(ready.action.operation, statusFailure{listingChanged})
		m.side.action = nil
		m.side.owe()
		return nil
	}
	command := p.resolveCheckoutConflicts(ready.action.operation, ready.workspace)
	if command == nil {
		m.side.action = nil
		m.side.owe()
	} else {
		ready.action.delivery = p.local.DeliveryID
	}
	return command
}

func (m *model) acceptSideAction(message sideActionMsg) tea.Cmd {
	s, a := &m.side, message.action
	if s.action != a || a.shown != m.shown() {
		return nil
	}
	a.pending = false
	result := message.result
	if a.id == "" && result.OK {
		a.asked = m.now
		m.status.finish(a.operation, statusReceipt{"asked " + a.provider + " to resolve conflicts"})
		if index := m.peerIndex(a.ref.Machine); index >= 0 {
			return m.refreshInventory(index, true)
		}
		return nil
	}
	if result.OK {
		receipt := result.Value.(api.CheckoutReceipt)
		if receipt.Phase == api.CheckoutAccepted || receipt.Reason == api.CheckoutDuplicate {
			return m.sidePoll()
		}
		note := "branch changed · review again"
		switch receipt.Reason {
		case api.CheckoutBusy:
			note = "checkout action already running"
		case api.CheckoutReadUnavailable:
			note = "could not check pull request · try again"
		case api.CheckoutAwaitingResult:
			note = "checkout already has a pull request or a pending result"
		}
		m.finishSideAction(a, statusFailure{note})
		return nil
	}
	if a.id != "" && result.Error.Dispatch == "unknown" {
		return m.sidePoll()
	}
	m.finishSideAction(a, statusFailure{reviewError(result.Error)})
	return nil
}

func (m *model) finishSideAction(a *sideAction, status statusResult) {
	m.status.finish(a.operation, status)
	m.side.action = nil
	if r := m.side.report; r != nil && a.id != "" {
		r.sectionsAt = m.now.Add(-time.Minute) // reconcile forge evidence after a PR command
	}
	m.side.owe()
}

func (m *model) sidePoll() tea.Cmd {
	s, a := &m.side, m.side.action
	if s.polling || a == nil || a.id == "" || a.pending {
		return nil
	}
	s.polling = true
	return tea.Tick(max(time.Second, a.retryDelay), func(time.Time) tea.Msg { return sidePollMsg{action: a} })
}

func (m *model) readSideRun(a *sideAction, reconcile bool) tea.Cmd {
	if m.side.action != a || a.shown != m.shown() {
		return nil
	}
	client, ctx := m.client, m.ctx
	return func() tea.Msg {
		return sideRunMsg{a, client.CheckoutRun(ctx, a.authority, a.shown.live, api.CheckoutRunRequest{Kind: "run", ID: a.id, Worktree: a.key.Worktree, Reconcile: reconcile})}
	}
}

func (m *model) acceptSideRun(msg sideRunMsg) tea.Cmd {
	s, a := &m.side, msg.action
	if s.action != a || a.shown != m.shown() {
		return nil
	}
	s.polling = false
	if f := msg.result.Error; f != nil && (f.Code == "unavailable" || f.HTTPStatus >= 500) {
		a.retryDelay = min(4*time.Second, max(time.Second, 2*a.retryDelay))
		return m.sidePoll()
	}
	if msg.result.OK {
		a.retryDelay = 0
		receipt := msg.result.Value.(api.CheckoutReceipt)
		switch receipt.Phase {
		case api.CheckoutRunning:
			return m.sidePoll()
		case api.CheckoutSucceeded:
			s.unknownReview = nil
			m.finishSideAction(a, statusReceipt{"pull request open"})
			return nil
		case api.CheckoutFailed:
			m.finishSideAction(a, statusFailure{receipt.Reason})
			return nil
		}
	}
	s.unknownReview = a
	m.finishSideAction(a, statusFailure{"pull request outcome unknown · check result"})
	return nil
}
