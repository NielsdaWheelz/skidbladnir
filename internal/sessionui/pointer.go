package sessionui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
)

func openDesktopURL(ctx context.Context, url string) error {
	return terminalclient.OpenDesktopURL(ctx, url)
}

type reviewHandoffMsg struct {
	operation statusOperation
	shown     shownKey
	target    pointerTarget
	err       error
}

const (
	// listingChanged answers a click on a control that a newer frame moved or dropped.
	listingChanged = "listing changed. click again."
	// A press on the sidebar this soon after the last one there does nothing.
	repeatPress = 300 * time.Millisecond
)

// touch is the control pressed or hovered on the painted frame.
type touch struct {
	pressed, hovered pointerTarget
	x, y             int  // the pressed or hovered cell
	rested           bool // a tick has passed since the motion
}

// pointerInput serves the list and the sidebar. A release acts on the control
// it was pressed on if the fresh frame still holds it there. A drag cancels a
// press, except one on the sidebar dragged along its row.
func (m *model) pointerInput(message tea.MouseMsg, painted pointerHit) tea.Cmd {
	press := m.touch
	m.touch = touch{}
	mouse := message.Mouse()
	if mouse.Mod != 0 {
		return nil
	}
	if m.keysOwner() == keysList && (!m.busy || m.fold.lost != nil) && (painted.field.marker != nil || m.fieldDrag != nil) &&
		m.fieldPointer(message, painted.field, m.paint().fields) {
		return nil
	}
	if _, wheel := message.(tea.MouseWheelMsg); wheel {
		// Only the list scrolls; beside a visit the wheel also reaches the dividers and the sidebar.
		if m.busy && m.fold.lost == nil || mouse.X >= m.width {
			return nil
		}
		delta := 1
		if mouse.Button == tea.MouseWheelUp || mouse.Button == tea.MouseWheelLeft {
			delta = -1
		}
		switch mouse.Button {
		case tea.MouseWheelUp, tea.MouseWheelDown:
			switch m.fold.kind {
			case foldNone:
				m.leaveClose()
				m.move(delta)
			}
		case tea.MouseWheelLeft, tea.MouseWheelRight:
			if m.fold.kind == foldNone {
				m.leaveClose()
				m.step(delta)
			}
		}
		return nil
	}
	if _, motion := message.(tea.MouseMotionMsg); motion {
		switch {
		// An unfocused terminal can spend the next click on taking focus.
		case mouse.Button == tea.MouseNone && m.rail.state.Focused:
			// An identical picture can keep the old renderer callback, whose hit map
			// can name a replaced control.
			if hovered := m.currentPointer(mouse.X, mouse.Y).target; m.admitsClick(hovered) {
				m.touch = touch{hovered: hovered, x: mouse.X, y: mouse.Y}
			}
		case mouse.Button == tea.MouseLeft && press.pressed.kind != 0 &&
			mouse.Y == press.y && m.onSide(press.x, press.y) && m.onSide(mouse.X, mouse.Y):
			m.touch = touch{pressed: press.pressed, x: press.x, y: press.y}
		}
		return nil
	}
	if mouse.Button != tea.MouseLeft {
		return nil
	}
	side := m.onSide(mouse.X, mouse.Y)
	_, release := message.(tea.MouseReleaseMsg)
	if side && !release {
		last := m.side.pressedAt
		m.side.pressedAt = m.now
		if m.now.Sub(last) < repeatPress {
			return nil
		}
	}
	if release && press.pressed.tab != 0 && mouse.X == press.x && mouse.Y == press.y &&
		m.currentPointer(mouse.X, mouse.Y).target != press.pressed {
		m.refuse(listingChanged)
		return tea.ClearScreen
	}
	// While a fold or a write holds the list, a press on the sidebar still
	// fills its control and its release acts on nothing.
	if !m.admitsClick(painted.target) {
		if side && !release && painted.target.kind != 0 {
			m.touch = touch{pressed: painted.target, x: mouse.X, y: mouse.Y}
		}
		return nil
	}
	// A release answers for a press on the sidebar. A newer frame that put
	// another control where it was pressed, or took it from under a pointer
	// that still sees it, asks for the click again. A control gone to blank,
	// or a release off it, does nothing.
	if release && press.pressed.kind != 0 && m.onSide(press.x, press.y) {
		current := m.currentPointer(press.x, press.y).target
		switch {
		case current != press.pressed && (current.kind != 0 || painted.target == press.pressed):
			m.fail(listingChanged)
			return tea.ClearScreen
		case current != press.pressed || m.currentPointer(mouse.X, mouse.Y).target != press.pressed:
			return nil
		}
		if cmd, handled := m.clickPane(navSidebar, press.pressed); handled {
			return cmd
		}
		return m.sideClick(press.pressed)
	}
	target := painted.target
	if target.kind == 0 || release && press.pressed != target {
		return nil
	}
	if m.currentPointer(mouse.X, mouse.Y).target != target {
		if side {
			m.fail(listingChanged)
		} else {
			m.refuse(listingChanged)
		}
		// An identical picture can keep the old renderer callback. Repaint the hit map too.
		return tea.ClearScreen
	}
	if !release {
		m.touch = touch{pressed: target, x: mouse.X, y: mouse.Y}
		return nil
	}
	if cmd, handled := m.clickPane(navBrowser, target); handled {
		return cmd
	}
	return m.click(target)
}

// fieldPointer handles selection from the field under the press through its
// release. The current frame must still display that same field.
func (m *model) fieldPointer(message tea.MouseMsg, painted fieldHit, fields []fieldHit) bool {
	point := message.Mouse()
	if point.Button != tea.MouseLeft || point.Mod != 0 {
		return false
	}
	switch message.(type) {
	case tea.MouseClickMsg:
		m.fieldDrag = nil
		if painted.marker == nil {
			return false
		}
		current := hitField(fields, point.X, point.Y)
		if current.same(painted) {
			if focus := current.marker.focus; focus != nil && !focus() {
				return true
			}
			current.press(point.X, point.Y, false)
			m.fieldDrag = current.marker.owner
			m.selectField(m.fieldDrag)
		}
		return true
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		drag := m.fieldDrag
		if drag == nil {
			return false
		}
		if _, release := message.(tea.MouseReleaseMsg); release {
			m.fieldDrag = nil
		}
		for _, hit := range fields {
			if hit.marker.owner == drag {
				hit.press(point.X, point.Y, true)
				m.selectField(drag)
				return true
			}
		}
		m.fieldDrag = nil
		return true
	}
	return false
}

// An open browser menu accepts only its own drawn controls.
func (m *model) foldClick(t pointerTarget) bool {
	switch m.fold.kind {
	case foldUsage:
		return t.kind == pointerUsageTab
	case foldLiveActions:
		return t.kind == pointerLiveAction
	case foldConversations:
		return t.kind == pointerLiveAction && t.section == "saved"
	}
	return false
}

// A row click may park a lost draft and act on the clicked row. A click on a
// tab follows its numbered shortcut wherever that shortcut is admitted.
func (m *model) admitsClick(target pointerTarget) bool {
	if !target.shown.ref.IsZero() && target.shown != m.shown() {
		return false
	}
	if target.tab != 0 {
		_, admitted := m.tabKey(target)
		return admitted
	}
	if m.busy && m.fold.lost == nil {
		return m.fold.kind == foldNone && target.kind == pointerAttach && target.browser.kind == browserDraft && m.parkedWrite != nil
	}
	return m.foldClick(target) || m.fold.kind == foldNone || m.fold.lost != nil
}

// click acts on a control its frame admitted: the browser's, or the right
// sidebar's.
func (m *model) click(target pointerTarget) tea.Cmd {
	if !target.shown.ref.IsZero() && target.shown != m.shown() {
		return nil
	}
	m.browserNavigated = true
	if target.tab != 0 {
		if entry, admitted := m.tabKey(target); admitted {
			return m.press(entry)
		}
		return nil
	}
	if m.fold.lost != nil {
		if target.kind != pointerAttach && target.kind != pointerDisclose {
			return nil
		}
		m.parkLostDraft()
	}
	m.status.begin()
	m.leaveClose()
	m.activationDisarmed = false
	switch target.kind {
	case pointerSelection:
		if p := m.chat(); p != nil {
			for _, picked := range p.shelf {
				if picked.ID == target.value {
					m.nav, m.listKeys = nil, false
					p.focus = passageConversation
					return p.jump(picked)
				}
			}
		}
		m.fail(listingChanged)
	case pointerFigure:
		if p := m.chat(); p != nil && p.figureButton.figure.Kind == "html" && target.value == p.figureButton.key() {
			return p.pressFigure(p.figureButton)
		}
	case pointerEditor:
		return m.openEditor(target.editor, target.folder)
	case pointerFile:
		req := pageRequest(target.ref, "diff", &target.file, "")
		req.Worktree = target.folder
		return m.openDiff(target.ref, req)
	case pointerCopyBranch:
		m.status.track(m.status.operation)
		return terminalClipboard(target.value, m.status.operation, "branch")
	case pointerVisitReview:
		shown, ctx, operation := m.shown(), m.ctx, m.status.operation
		return func() tea.Msg { return reviewHandoffMsg{operation, shown, target, openDesktopURL(ctx, target.value)} }
	case pointerCopyReview:
		return m.status.copy(m.ctx, target.value, "pr url")
	case pointerCheckoutDiff:
		return m.openCheckoutReader(target.ref, target.folder, target.section, target.value)
	case pointerCheckoutSteps:
		return m.startSideAction(target)
	case pointerUsageTab:
		// A view name acts as its step key, refused where the key is.
		step := "right"
		if target.value == "quota" {
			step = "left"
		}
		for _, entry := range m.keys() {
			if slices.Contains(entry.keys, step) {
				return m.press(entry)
			}
		}
		return nil
	case pointerLiveAction:
		if target.section == "saved" {
			return m.clickSavedOption(target)
		}
		return m.runBrowserAction(target.browser, target.value)
	case pointerNeedsInput:
		return m.followBrowserDecision(target.browser)
	case pointerAttach, pointerDisclose, pointerRowActions:
		index := m.browserKeyIndex(target.browser)
		if index < 0 {
			m.fail(listingChanged)
			return nil
		}
		m.navigateRow(index)
		entry := *m.selectedEntry()
		if m.busy && entry.key.kind != browserDraft {
			return nil
		}
		switch target.kind {
		case pointerDisclose:
			return m.toggleDisclosure()
		case pointerRowActions:
			if entry.saved != nil {
				return m.openSavedActions(entry)
			}
			return m.openLiveActions()
		}
		if refusal := m.browserAttachGuard(); refusal != "" {
			m.fail(refusal)
			return nil
		}
		return m.attach()
	case pointerChoose:
		// As in step, a search's highlight keeps its row where the view lists it.
		highlighted := m.selectedRef()
		m.endSearch()
		m.chooseView(target.view)
		if row := m.rowIndex(highlighted); row >= 0 {
			m.navigateRow(row)
		}
	}
	return nil
}
