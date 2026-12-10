package sessionui

import (
	"context"
	"io"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
)

type visitLaunch struct {
	origin           navBinding
	seed             *createForm
	target           api.LiveTarget
	park             *compositor.NavEvent
	parkAck          compositor.NavKey
	paint            uint64
	cancelPaint      context.CancelFunc
	key              api.OperationKey
	opened           *fleetclient.ObservedSession
	status           string
	ignored, revoked bool
	sample           bool
}

type launchSetup struct {
	visit  *visitLaunch
	result api.NativeLaunchSetup
	err    error
}

type launchKeys struct {
	visit *visitLaunch
	open  *paneOpening
	paint uint64
	input terminalclient.ParkedInput
	err   error
}

func (m *model) requestRowLaunch(row fleetclient.Row) tea.Cmd {
	s := row.Session
	if target, ok := s.ManagedLiveTarget(); ok {
		return m.requestLaunch(nil, target, true, false, nil)
	}
	for _, target := range s.LiveTargets {
		raw, ok := fleetclient.RawTerminalForLive(target)
		if ok && raw.Reference.Target() == s.Ref.Reference.Target() &&
			(s.Open.Generation == "" || raw.Generation == s.Open.Generation) {
			return m.requestLaunch(nil, target, true, false, nil)
		}
	}
	m.fail("setup unavailable")
	return nil
}

func (m *model) nativeLaunchSuffix(event compositor.NavEvent) tea.Cmd {
	if v := m.takeNativePrefix(event); v != nil {
		var target api.LiveTarget
		if v.live != nil {
			target = *v.live
		}
		cmd := m.requestLaunch(navNative{v}, target, event.Key == compositor.NavCloneKey, false, &event)
		if m.launchVisit != nil {
			return cmd
		}
	}
	m.nav, m.navRoute = nil, nil
	m.replyPane(event, compositor.NavResume)
	return nil
}

func (m *model) settleNativeLaunch(v *visitLaunch) tea.Cmd {
	if v.parkAck == 0 || m.rail.moving {
		return nil
	}
	v.park = nil
	if v.parkAck == compositor.NavLost {
		v.origin = nil
		return m.leaveVisitLaunch("session changed · terminal input ended", false)
	}
	if v.parkAck != compositor.NavParked || !m.launchOriginCurrent(v) || m.rail.state.StageKeys || !m.rail.state.Zoomed || !m.rail.state.Focused {
		return m.leaveVisitLaunch("could not park terminal input", false)
	}
	return m.openVisitDraft(v)
}

func (m *model) requestLaunch(origin navBinding, target api.LiveTarget, clone, drawer bool, park *compositor.NavEvent) tea.Cmd {
	if m.busy || m.launchVisit != nil || m.fold.kind != foldNone {
		return nil
	}
	v := &visitLaunch{origin: origin, target: target, park: park}
	if clone {
		seed, refusal := m.launchSeed(target, drawer, origin)
		if refusal != "" {
			m.fail(refusal)
			return nil
		}
		v.seed = &seed
	}
	m.launchVisit = v
	if park != nil {
		return m.parkStage(*park, compositor.NavParkDraft)
	}
	return m.openVisitDraft(v)
}

func (m *model) openVisitDraft(v *visitLaunch) tea.Cmd {
	if v.seed == nil {
		m.openNewDraft()
		if flight := m.form.submission; flight != nil {
			v.key = flight.receipt.Key
		}
		return m.paintLaunchKeys(v)
	}
	if _, native := fleetclient.RawTerminalForLive(v.target); !native {
		return m.showSeededVisit(v, m.openSeededDraft(*v.seed, v.seed.checkout().path))
	}
	v.status = "checking session setup…"
	v.sample = true
	return m.paintLaunchKeys(v)
}

func (m *model) showSeededVisit(v *visitLaunch, refusal string) tea.Cmd {
	if refusal == "" {
		return m.paintLaunchKeys(v)
	}
	if m.standalone && m.chat() == nil {
		v.status = refusal + " · esc returns"
		return nil
	}
	return m.leaveVisitLaunch(refusal, false)
}

func (m *model) paintLaunchKeys(v *visitLaunch) tea.Cmd {
	if v.cancelPaint != nil {
		v.cancelPaint()
	}
	tty := m.inputTTY
	if err := m.releaseInput(); err != nil {
		tty.err = err
		return tea.Quit
	}
	m.navSequence++
	v.paint = m.navSequence
	ctx, cancel := context.WithCancel(m.ctx)
	v.cancelPaint = cancel
	return m.awaitLaunchFrame(ctx, launchKeys{visit: v, paint: v.paint})
}

func (m *model) awaitLaunchFrame(ctx context.Context, result launchKeys) tea.Cmd {
	tty, output := m.inputTTY, m.navOutput
	id := result.paint
	wait := &launchPaint{id: id, done: make(chan struct{})}
	output.launchPaint.Store(wait)
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			output.launchPaint.CompareAndSwap(wait, nil)
			return nil
		case <-wait.done:
		}
		if output.failed.Load() == id {
			result.err = io.ErrShortWrite
			return result
		}
		tty.inputMu.Lock()
		defer tty.inputMu.Unlock()
		if ctx.Err() != nil {
			return nil
		}
		result.input, result.err = tty.reviewInput.Park(ctx, tty.input, nil)
		return result
	}
}

func (m *model) launchOriginCurrent(v *visitLaunch) bool {
	if origin, ok := v.origin.(navManaged); ok {
		return m.samePaneReader(origin)
	}
	return v.origin == nil || m.currentPaneBinding() == v.origin
}

func (m *model) leaveVisitLaunch(reason string, escaped bool) tea.Cmd {
	v := m.launchVisit
	m.launchVisit = nil
	if v.cancelPaint != nil {
		v.cancelPaint()
	}
	t := m.inputTTY
	if err := m.releaseInput(); err != nil {
		t.err = err
		return tea.Quit
	}
	if err := t.resumeParkedInput(escaped); err != nil {
		t.err = err
		return tea.Quit
	}
	if !m.launchOriginCurrent(v) {
		m.fail("session changed")
		return nil
	}
	m.fail(reason)
	switch origin := v.origin.(type) {
	case navNative:
		return m.returnStageKeys(origin.visit.id)
	case navManaged:
		return m.resumePane(origin)
	default:
		if m.standalone && m.chat() == nil {
			return tea.Quit
		}
	}
	return nil
}

func (m *model) updateVisitLaunch(message tea.Msg) (tea.Cmd, bool) {
	if keys, ok := message.(launchKeys); ok && keys.open != nil {
		return m.acceptOpeningInput(keys), true
	}
	v := m.launchVisit
	if v == nil {
		return nil, false
	}
	switch msg := message.(type) {
	case launchSetup:
		if msg.visit != v {
			return nil, true
		}
		v.status = ""
		if msg.err != nil || msg.result.Target != v.target {
			return m.showSeededVisit(v, "setup unavailable"), true
		}
		if !m.launchOriginCurrent(v) {
			return m.leaveVisitLaunch("session changed", false), true
		}
		return m.showSeededVisit(v, m.openNativeSeededDraft(*v.seed, msg.result)), true
	case launchKeys:
		if msg.visit != v || msg.paint != v.paint {
			return nil, true
		}
		t := m.inputTTY
		if msg.err != nil {
			t.err = msg.err
			return tea.Quit, true
		}
		if !v.key.Valid() && (msg.input.Blurred || !m.launchOriginCurrent(v)) {
			if !m.busy {
				m.closeFold()
			}
			return m.leaveVisitLaunch("window lost focus", false), true
		}
		v.ignored = v.ignored || msg.input.Ignored
		v.revoked = v.revoked || msg.input.Blurred
		v.paint = 0
		if v.opened != nil {
			return m.adoptDraftCreated(v.key, *v.opened), true
		}
		if err := t.resumeInput(); err != nil {
			t.err = err
			return tea.Quit, true
		}
		if v.sample {
			v.sample = false
			client, target, ctx := m.client, v.target, m.ctx
			return func() tea.Msg {
				result, err := client.NativeLaunchSetup(ctx, target)
				return launchSetup{v, result, err}
			}, true
		}
		return nil, true
	case tea.BlurMsg:
		if v.key.Valid() {
			v.revoked = true
		}
	case tea.KeyPressMsg:
		if msg.IsRepeat && msg.String() == "enter" {
			return nil, true
		}
		if v.paint != 0 || v.park != nil {
			return nil, true
		}
		if msg.String() == "esc" && m.fold.kind == foldNone {
			return m.leaveVisitLaunch("", true), true
		}
		if msg.String() == "esc" && v.key.Valid() && m.fold.kind == foldDraft {
			v.revoked = true
			return tea.Batch(m.parkCreateDraft("launch parked · N checks the same launch"), m.leaveVisitLaunch("", true)), true
		}
		if v.status != "" {
			return nil, true
		}
		if width, height := m.windowSize(); msg.String() != "esc" && !launchFormFits(width, height) {
			return nil, true
		}
	case tea.PasteMsg, tea.MouseMsg:
		if width, height := m.windowSize(); v.paint != 0 || v.status != "" || v.key.Valid() || !launchFormFits(width, height) {
			return nil, true
		}
	}
	return nil, false
}

func launchFormFits(width, height int) bool {
	return width >= rowNameStart+19 && height >= 9
}

func (m *model) visitLaunchView() tea.View {
	v := m.launchVisit
	width, height := m.windowSize()
	rows := m.visitLaunchRows(v, width, height)
	view := tea.NewView(m.render(rows))
	view.AltScreen, view.ReportFocus = true, true
	view.KeyboardEnhancements.ReportEventTypes = true
	if v.paint != 0 {
		view.WindowTitle = paneFrameTitle + strconv.FormatUint(v.paint, 10)
	}
	if v.paint == 0 && v.status == "" && !v.key.Valid() && launchFormFits(width, height) {
		var fields []fieldHit
		for y, row := range rows {
			fields = row.fieldHits(fields, 0, y)
		}
		view.Cursor = m.ground.fieldCaret(fields)
		view.MouseMode = tea.MouseModeAllMotion
		view.OnMouse = func(input tea.MouseMsg) tea.Cmd {
			if m.launchVisit != v || v.paint != 0 || v.status != "" || v.key.Valid() {
				m.discardMouse = true
				return nil
			}
			mouse := input.Mouse()
			painted := hitField(fields, mouse.X, mouse.Y)
			if painted.marker != nil || m.fieldDrag != nil {
				width, height := m.windowSize()
				var current []fieldHit
				for y, row := range m.visitLaunchRows(v, width, height) {
					current = row.fieldHits(current, 0, y)
				}
				m.discardMouse = m.fieldPointer(input, painted, current)
			}
			return nil
		}
	}
	return view
}

func (m *model) visitLaunchRows(v *visitLaunch, width, height int) []line {
	rows := make([]line, max(0, height))
	if v.status != "" && len(rows) != 0 {
		rows[0] = statusLine(v.status, quietRole, width)
	} else if !launchFormFits(width, height) && len(rows) != 0 {
		rows[0] = statusLine("enlarge for session draft · esc returns", quietRole, width)
	} else if len(rows) > 2 {
		title := "new session"
		if v.seed != nil {
			title = "another like this"
		}
		rows[0] = statusLine(title, quietRole, width)
		copy(rows[1:], m.foldLines(m.fold, height-3, width))
	}
	if len(rows) > 1 {
		if launchFormFits(width, height) {
			rows[len(rows)-1] = m.keyHints(width)
		}
		rows[len(rows)-2] = m.statusFrame(width, width, max(0, height-2)).row
	}
	if v.ignored && len(rows) > 2 && len(rows[len(rows)-2]) == 0 {
		rows[len(rows)-2] = statusLine("early input ignored", quietRole, width)
	}
	return rows
}

func (m *model) adoptDraftCreated(key api.OperationKey, value fleetclient.ObservedSession) tea.Cmd {
	v := m.launchVisit
	peer := m.peerIndex(value.Machine)
	if v == nil {
		if peer >= 0 {
			return m.adoptCreated(peer, value)
		}
		return nil
	}
	if v.key != key {
		m.receipt("session created · open it from sessions")
		return nil
	}
	if v.paint != 0 {
		v.opened = &value
		v.status = "session created · opening…"
		return nil
	}
	if v.revoked {
		return m.finishVisitLaunch("session created · open it from sessions")
	}
	if !m.standalone && peer < 0 {
		return m.finishVisitLaunch("session created · host unavailable")
	}
	if m.standalone {
		if len(value.Session.LiveTargets) != 1 || !value.Session.LiveTargets[0].Valid() {
			return m.finishVisitLaunch("session created · exact target unavailable")
		}
		t := m.inputTTY
		if err := m.releaseInput(); err != nil {
			t.err = err
			return tea.Quit
		}
		parked, err := t.reviewInput.Park(t.ctx, t.input, nil)
		if err != nil {
			t.err = err
			return tea.Quit
		}
		if parked.Blurred {
			if m.chat() != nil {
				return m.finishVisitLaunch("session created · open it from sessions")
			}
			m.directNotice = "session created · open it from sessions"
			return tea.Quit
		}
		m.navOutput.preserveFocus.Store(true)
		m.directNext = value.Session.LiveTargets[0]
	}
	m.launchVisit = nil
	if v.cancelPaint != nil {
		v.cancelPaint()
	}
	if m.standalone {
		return tea.Quit
	}
	m.nav = &paneSelection{origin: v.origin}
	cmd := m.adoptCreated(peer, value)
	if o := m.navOpening; o != nil {
		if _, managed := o.destination.(paneManagedOpening); managed {
			return tea.Batch(cmd, m.holdOpeningInput(o))
		}
	}
	if t := m.inputTTY; t.source == nil {
		if err := t.resumeParkedInput(false); err != nil {
			t.err = err
			return tea.Quit
		}
	}
	return cmd
}

func (m *model) finishVisitLaunch(notice string) tea.Cmd {
	if m.standalone && m.chat() == nil {
		m.directNotice = notice
	}
	return m.leaveVisitLaunch(notice, false)
}
