package sessionui

import (
	"fmt"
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

type rowAction struct {
	row       browserRowKey
	live      api.LiveTarget
	authority api.HostAdvertisement
}

func (m *model) rowActionSelection() (rowAction, string) {
	r := m.selectedEntry()
	if r == nil || r.owner == nil || (r.key.kind != browserSession && r.key.kind != browserRaw) {
		return rowAction{}, "choose a terminal or agent"
	}
	if !r.owner.Available {
		return rowAction{}, "the selected machine is unavailable"
	}
	s := r.owner.Session
	if s.Connection != nil {
		return rowAction{}, "open the owning machine to inspect this checkout"
	}
	var live api.LiveTarget
	if r.key.kind == browserSession && r.key.actor.PID != 0 {
		var ok bool
		if live, ok = s.ManagedLiveTarget(); !ok {
			return rowAction{}, "choose an exact session"
		}
	} else {
		term := s.BindRawTerminal(fleetclient.RawTerminalTarget{Reference: r.key.ref, Generation: r.key.id})
		if term.Live == nil {
			return rowAction{}, "choose an exact session"
		}
		live = *term.Live
	}
	return rowAction{r.key, live, m.checkoutAuthority(r.key.ref.Machine)}, ""
}

func (m *model) liveActionGuard() string {
	_, why := m.rowActionSelection()
	return why
}

func (m *model) openLiveActions() tea.Cmd {
	target, why := m.rowActionSelection()
	if why != "" {
		m.fail(why)
		return nil
	}
	m.rowPrefix = &target
	return nil
}

func (target *rowAction) current(m *model) bool {
	if m.rail.moving || !m.outerFocused() || m.keysOwner() != keysList || m.page() != nil || m.bar != nil || m.rowPrefix != nil ||
		m.fold.kind != foldNone || m.busy || m.closing != nil || m.quotaDetails.pending != nil {
		return false
	}
	current, why := m.rowActionSelection()
	return why == "" && target.row == current.row && target.live == current.live && sameCheckoutHost(target.authority, current.authority)
}

func (m *model) rowActionInput(message tea.Msg) (tea.Cmd, bool) {
	target := m.rowPrefix
	if target == nil {
		return nil, false
	}
	switch input := message.(type) {
	case tea.MouseClickMsg, tea.MouseWheelMsg, tea.BlurMsg:
		m.rowPrefix = nil
	case tea.PasteMsg:
		m.rowPrefix = nil
		return nil, true
	case tea.KeyPressMsg:
		m.rowPrefix = nil
		choice := input.String()
		if input.IsRepeat || choice != "c" && (choice != "v" || target.row.actor.PID == 0) {
			return nil, true
		}
		var observed tea.Cmd
		if m.rail.client != nil && !m.rail.moving {
			observed = m.readRail(nil)
		}
		if !target.current(m) || m.height < minimumHeight || m.rail.err != nil {
			return observed, true
		}
		m.status.begin()
		if choice == "v" {
			return tea.Batch(observed, m.savedVisibility(m.selectedEntry())), true
		}
		return tea.Batch(observed, m.readBrowserCheckout(target)), true
	}
	return nil, false
}

type browserCheckoutRead struct {
	target *rowAction
	result fleetclient.Result
}

func (m *model) readBrowserCheckout(target *rowAction) tea.Cmd {
	client, ctx := m.client, m.ctx
	m.side.browser = target
	return func() tea.Msg {
		read := client.CheckoutObservation(ctx, target.authority, target.live, "core", nil)
		if read.OK {
			o := read.Value.(checkout.Observation)
			if o.Key != nil {
				read = client.CheckoutObservation(ctx, target.authority, target.live, "detail", o.Key)
			}
		}
		return browserCheckoutRead{target, read}
	}
}
func (m *model) acceptBrowserCheckout(msg browserCheckoutRead) tea.Cmd {
	if m.side.browser != msg.target || !msg.target.current(m) || m.chat() != nil {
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
	return m.runSideKey(sideDiff, &sideReport{Report: *observation.Report, shown: shownKey{ref: msg.target.row.ref}})
}
