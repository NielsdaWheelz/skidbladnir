package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) browserEntryLine(row browserRow, selected bool, width int) line {
	mark := span{text: " "}
	if selected {
		mark = span{text: "▌", role: goldRole}
	}
	if m.closingLip(row.key) {
		mark = span{text: "▌", role: emberRole}
	}
	lineOut := line{mark}
	if width < 2 {
		return lineOut
	}
	if row.key == settledBrowserKey() {
		label := line{{text: ansi.Truncate(row.title, width-1, "…"), role: quietRole, bold: true}}
		if room := width - 2 - label.width(); row.count != "" && room > 0 {
			label = append(label, span{text: " " + ansi.Truncate(row.count, room, "…"), role: quietRole})
		}
		label.mark(pointerTarget{kind: pointerAttach, browser: row.key})
		return append(lineOut, label...)
	}
	if row.attention.id != "" {
		marker := line{signSpan(api.SignRequest)}
		marker.mark(pointerTarget{kind: pointerNeedsInput, browser: row.attention})
		lineOut = append(lineOut, marker...)
	} else {
		lineOut = append(lineOut, span{text: " "})
	}
	if width >= 3 {
		indent := min(max(0, width-6), row.depth*2+1)
		arrow := span{text: " "}
		if row.hasChildren {
			arrow = span{text: "▸", role: quietRole}
			if m.rowDisclosed(row) {
				arrow.text = "▾"
			}
			arrow.pointer = &pointerControl{target: pointerTarget{kind: pointerDisclose, browser: row.key}, cells: 1}
		}
		lineOut = append(lineOut, span{text: strings.Repeat(" ", indent)}, arrow)
	}
	action := ""
	if selected && row.saved != nil && m.view.kind == viewResume {
		action = "row actions"
	}
	available := max(0, width-lineOut.width())
	if action != "" && available > 12 {
		available -= len(action) + 2
	} else {
		action = ""
	}
	age := ""
	ageEnd := lineOut.width() + available
	if r := row.saved; r != nil && r.row.Lifecycle != nil && r.row.Lifecycle.State == "settled" && available >= 8 {
		if at, err := time.Parse(time.RFC3339Nano, r.row.CatalogTimestamp("settled")); err == nil {
			d := m.now.Sub(at)
			switch {
			case d < time.Minute:
				age = "now"
			case d < time.Hour:
				age = fmt.Sprintf("%dm", int(d/time.Minute))
			case d < 24*time.Hour:
				age = fmt.Sprintf("%dh", int(d/time.Hour))
			default:
				age = fmt.Sprintf("%dd", int(d/(24*time.Hour)))
			}
			available -= len(age) + 1
		}
	}
	// Keep project before source when both fit. In a tight row the
	// distinguishing source retains the same reserved space as a work id.
	if row.saved != nil && row.suffix != "" && ansi.StringWidth(row.title+" · "+row.detail+" · "+row.suffix) <= available {
		row.detail += " · " + row.suffix
		row.suffix = ""
	}
	title := ansi.Truncate(displaytext.SingleLine(row.title), available, "…")
	if row.suffix != "" {
		suffix := tail(displaytext.SingleLine(row.suffix), available)
		room := available - ansi.StringWidth(suffix) - 1
		title = suffix
		if room > 0 {
			title = ansi.Truncate(displaytext.SingleLine(row.title), room, "…") + " " + suffix
		}
	}
	role := inkRole
	if !selected && m.view.kind != viewResume && (row.saved != nil || row.key.kind == browserSource && row.key.id == "history") {
		role = quietRole
	}
	label := line{{text: title, role: role, bold: selected}}
	label.mark(pointerTarget{kind: pointerAttach, browser: row.key})
	lineOut = append(lineOut, label...)
	room := available - ansi.StringWidth(title) - 3
	if room > 3 && row.detail != "" {
		lineOut = append(lineOut, span{text: " · " + ansi.Truncate(displaytext.SingleLine(row.detail), room, "…"), role: quietRole})
	}
	if age != "" {
		lineOut = append(lineOut, span{text: strings.Repeat(" ", max(1, ageEnd-lineOut.width()-len(age))) + age, role: quietRole})
	}
	if action != "" {
		tag := line{{text: action, role: goldRole, bold: m.savedBrowser.focusing && m.savedBrowser.actionFocus == row.key}}
		tag.mark(pointerTarget{kind: pointerRowActions, browser: row.key})
		lineOut = append(lineOut, span{text: strings.Repeat(" ", max(1, width-lineOut.width()-len(action)))})
		lineOut = append(lineOut, tag...)
	}
	if selected {
		return lineOut.filled(m.ground.raise, width)
	}
	return lineOut
}

func (m *model) liveActionGuard() string {
	r := m.selectedEntry()
	if r == nil || r.owner == nil || (r.key.kind != browserSession && r.key.kind != browserRaw) {
		return "choose a terminal or agent"
	}
	if !r.owner.Available {
		return "the selected machine is unavailable"
	}
	if r.owner.Session.Connection != nil {
		return "open the owning machine to inspect this checkout"
	}
	return ""
}

func (m *model) openLiveActions() tea.Cmd {
	if why := m.liveActionGuard(); why != "" {
		m.fail(why)
		return nil
	}
	r := m.selectedEntry()
	m.fold = fold{kind: foldLiveActions, browser: r.key}
	return nil
}

func (m *model) liveActions() []string {
	list := []string{"all changes"}
	if m.fold.browser.kind == browserSession && m.fold.browser.actor.PID != 0 {
		list = append(list, "visibility")
	}
	return list
}

func (m *model) liveActionLines(capacity int) []line {
	lines := []line{{{text: "row actions", bold: true}}}
	for i, name := range m.liveActions() {
		row := line{{text: "  " + name}}
		if i == m.fold.actionIndex {
			row[0] = span{text: "› " + name, role: goldRole, bold: true}
		}
		row.mark(pointerTarget{kind: pointerLiveAction, browser: m.fold.browser, value: name})
		lines = append(lines, row)
	}
	return lines[:min(capacity, len(lines))]
}

func (m *model) liveActionKeys() []key {
	move := func(d int) tea.Cmd {
		m.fold.actionIndex = max(0, min(len(m.liveActions())-1, m.fold.actionIndex+d))
		return nil
	}
	return []key{
		{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "choose", act: func(*model) tea.Cmd { return move(-1) }},
		{keys: []string{"down", "tab"}, keepsResult: true, act: func(*model) tea.Cmd { return move(1) }},
		{keys: []string{"enter"}, show: "enter", label: "open", rank: 1, act: func(*model) tea.Cmd { return m.runBrowserAction(m.fold.browser, m.liveActions()[m.fold.actionIndex]) }},
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd { m.fold = fold{}; return nil }},
	}
}

type browserCheckoutRead struct {
	row       *browserRowKey
	authority api.HostAdvertisement
	result    fleetclient.Result
}

func (m *model) runBrowserAction(id browserRowKey, action string) tea.Cmd {
	if m.fold.kind != foldLiveActions || m.fold.browser != id || !slices.Contains(m.liveActions(), action) {
		return nil
	}
	m.fold = fold{}
	row := m.selectedEntry()
	if row == nil || row.key != id || m.liveActionGuard() != "" {
		m.fail("the selected row changed")
		return nil
	}
	if action == "visibility" {
		return m.savedVisibility(row)
	}
	client, ctx := m.client, m.ctx
	authority := m.checkoutAuthority(id.ref.Machine)
	live, ok := row.owner.Session.ManagedLiveTarget()
	if !ok {
		term := row.owner.Session.BindRawTerminal(fleetclient.RawTerminalTarget{Reference: id.ref, Generation: id.id})
		if term.Live != nil {
			live = *term.Live
		}
	}
	m.side.browser = &id
	return func() tea.Msg {
		read := client.CheckoutObservation(ctx, authority, live, "core", nil)
		if read.OK {
			o := read.Value.(checkout.Observation)
			if o.Key != nil {
				read = client.CheckoutObservation(ctx, authority, live, "detail", o.Key)
			}
		}
		return browserCheckoutRead{&id, authority, read}
	}
}
func (m *model) acceptBrowserCheckout(msg browserCheckoutRead) tea.Cmd {
	r := m.selectedEntry()
	if m.side.browser != msg.row || r == nil || r.key != *msg.row || !sameCheckoutHost(m.checkoutAuthority(msg.row.ref.Machine), msg.authority) || m.fold.kind != foldNone || m.chat() != nil {
		return nil
	}
	if !msg.result.OK {
		m.fail("checkout changes unavailable")
		return nil
	}
	m.side.browser = nil
	observation := msg.result.Value.(checkout.Observation)
	if observation.Report == nil {
		m.fail("checkout changes unavailable")
		return nil
	}
	return m.runSideKey(sideDiff, &sideReport{Report: *observation.Report, shown: shownKey{ref: msg.row.ref}})
}
