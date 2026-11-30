package sessionui

import (
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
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
	ref      fleetclient.Reference
	folder   string
	previous time.Time // the last checkout receipt before the start
	pending  bool      // a request to start has not answered yet
	provider string    // a resolve uses terminal send
	asked    time.Time
	working  bool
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

func (m *model) sideButton(report *sideReport) line {
	s := &m.side
	if s.answer.text != "" && m.now.Before(s.answer.expires) {
		return sideWords(s.answer.text, quietRole)
	}
	if a := s.action; a != nil {
		switch {
		case a.pending:
			return sideWords("starting…", quietRole)
		case !a.asked.IsZero():
			return sideWords("asked "+a.provider+" "+sideTime(a.asked, m.now), quietRole)
		case report == nil || report.Running == nil:
			return sideWords("checking…", quietRole)
		}
	}
	if report == nil {
		return nil
	}
	if running := report.Running; running != nil {
		text := "working…"
		switch running.Step {
		case "message":
			text = "writing the message…"
		case "commit":
			text = "committing…"
		case "push":
			text = "pushing…"
		case "pull":
			text = "pulling…"
		case "pr":
			text = "opening the pull request…"
		}
		return sideWords(text, quietRole)
	}
	label, conflicts := "", 0
	switch {
	case slices.Equal(report.Next, []string{"resolve"}):
		if report.Repository != nil {
			conflicts = report.Repository.Conflicts
		}
	case slices.Equal(report.Next, []string{"commit", "push"}):
		label = "commit, push"
	case len(report.Next) == 1:
		switch word := report.Next[0]; word {
		case "commit", "push", "pull":
			label = word
		case "pr":
			label = "open pr"
		}
	}
	if last := report.Last; last != nil && (label == "" && conflicts == 0 || m.now.Before(s.resultUntil)) {
		if last.Failed != nil {
			return sideWords(last.Failed.Step+" failed: "+last.Failed.Line, quietRole)
		}
		var past []string
		for _, step := range last.Steps {
			switch step {
			case "commit":
				past = append(past, "committed")
			case "push":
				past = append(past, "pushed")
			case "pull":
				past = append(past, "pulled")
			case "pr":
				past = append(past, "pr opened")
			}
		}
		if len(past) > 0 {
			return sideWords(strings.Join(past, ", ")+" "+sideTime(last.At, report.ObservedAt), quietRole)
		}
	}
	if label == "" && conflicts == 0 {
		return nil
	}
	row := line{{text: " "}, {text: "→", role: quietRole}, {text: " "}}
	if conflicts > 0 {
		noun := "conflicts"
		if conflicts == 1 {
			noun = "conflict"
		}
		number := strconv.Itoa(conflicts)
		row = append(row, span{text: "resolve ", under: ansi.UnderlineSingle},
			span{text: number, role: emberRole, bold: true, under: ansi.UnderlineSingle},
			span{text: " " + ansi.Truncate(noun, sideText-len("resolve  ")-len(number), "…"), under: ansi.UnderlineSingle})
	} else {
		row = append(row, span{text: label, under: ansi.UnderlineSingle})
	}
	return sideControl(row, pointerTarget{
		kind: pointerCheckoutSteps, ref: report.ref, folder: report.Folder,
		branch: sideBranch(report.Repository), value: strings.Join(report.Next, ","),
	})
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
	if s.action != nil || s.report == nil {
		return nil
	}
	action := &sideAction{ref: target.ref, folder: target.folder, pending: true}
	if last := s.report.Last; last != nil {
		action.previous = last.At
	}
	s.action = action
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
			report := read.Value.(checkout.Report)
			if report.Folder != target.folder || sideBranch(report.Repository) != target.branch || !slices.Equal(report.Next, []string{"resolve"}) {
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
	steps := strings.Split(target.value, ",")
	return func() tea.Msg {
		return sideActionMsg{action, client.CheckoutSteps(ctx, target.ref, target.folder, target.branch, steps)}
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
		s.action = nil
		text := result.Error.TerminalInputMessage
		if text == "" {
			text = result.Error.Message
		}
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

func (m *model) reconcileSideAction(report *sideReport) {
	s, a := &m.side, m.side.action
	finished := report.Last != nil && (s.report == nil || s.report.Last == nil || !s.report.Last.At.Equal(report.Last.At))
	if finished {
		s.resultUntil = m.now.Add(sideAnswerTime)
	}
	if a != nil && (a.ref != report.ref || a.folder != report.Folder) {
		s.action, a = nil, nil
	}
	switch {
	case a != nil && a.pending:
	case a != nil && a.provider != "":
		if report.Repository == nil || report.Repository.Conflicts == 0 {
			s.action = nil
		}
	case report.Running != nil:
		if a == nil {
			a = &sideAction{ref: report.ref, folder: report.Folder}
			if report.Last != nil {
				a.previous = report.Last.At
			}
			s.action = a
		}
	case a != nil:
		s.action = nil
		if report.Last == nil || report.Last.At.Equal(a.previous) {
			m.answerSide("unknown")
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
