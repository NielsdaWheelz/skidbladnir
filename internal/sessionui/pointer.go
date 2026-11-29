package sessionui

import tea "charm.land/bubbletea/v2"

// listingChanged answers a click on a control that a newer frame moved or dropped.
const listingChanged = "listing changed. click again."

// touch is the control pressed or hovered on the painted frame.
type touch struct {
	pressed, hovered pointerTarget
	x, y             int  // the hovered cell
	rested           bool // a tick has passed since the motion
}

func (m *model) pointerInput(message tea.MouseMsg, painted pointerHit) tea.Cmd {
	pressed := m.touch.pressed
	m.touch = touch{}
	mouse := message.Mouse()
	if mouse.Mod != 0 || m.busy || m.fold.loss != "" {
		return nil
	}
	if _, wheel := message.(tea.MouseWheelMsg); wheel {
		delta := 1
		if mouse.Button == tea.MouseWheelUp || mouse.Button == tea.MouseWheelLeft {
			delta = -1
		}
		switch mouse.Button {
		case tea.MouseWheelUp, tea.MouseWheelDown:
			switch m.fold.kind {
			case foldNone, foldOpen:
				m.move(delta)
			case foldBranch:
				if painted.preview == m.fold.branch && m.currentPointer(mouse.X, mouse.Y).preview == painted.preview {
					m.scrollBranch(delta)
				}
			}
		case tea.MouseWheelLeft, tea.MouseWheelRight:
			if m.fold.kind == foldNone || m.fold.kind == foldOpen {
				m.step(delta)
			}
		}
		return nil
	}
	if !m.admitsClick() {
		return nil
	}
	if _, motion := message.(tea.MouseMotionMsg); motion {
		// An unfocused terminal can spend the next click on taking focus.
		if mouse.Button == tea.MouseNone && m.rail.state.Focused {
			// An identical picture can keep the old renderer callback, whose hit map
			// can name a replaced control.
			m.touch = touch{hovered: m.currentPointer(mouse.X, mouse.Y).target, x: mouse.X, y: mouse.Y}
		}
		return nil
	}
	if mouse.Button != tea.MouseLeft {
		return nil
	}
	target := painted.target
	if target.kind == 0 {
		return nil
	}
	_, release := message.(tea.MouseReleaseMsg)
	if release && pressed != target {
		return nil
	}
	if m.currentPointer(mouse.X, mouse.Y).target != target {
		m.fail(listingChanged)
		// An identical picture can keep the old renderer callback. Repaint the hit map too.
		return tea.ClearScreen
	}
	if !release {
		m.touch.pressed = target
		return nil
	}
	return m.click(target)
}

// admitsClick is the rule a control of either frame acts under: no write in
// flight, no lost fold, and no fold but the facts.
func (m *model) admitsClick() bool {
	return !m.busy && m.fold.loss == "" && (m.fold.kind == foldNone || m.fold.kind == foldOpen)
}

// click acts on a control its frame admitted: the browser's, or the right
// sidebar's.
func (m *model) click(target pointerTarget) tea.Cmd {
	switch target.kind {
	case pointerEditor:
		return m.openEditor()
	case pointerFile:
		return m.openDiff(target.file)
	case pointerAttach:
		m.navigateRow(m.rowIndex(target.ref))
		if refusal := rowGuard("attach", true)(m); refusal != "" {
			m.fail(refusal)
			return nil
		}
		return m.attach()
	case pointerDisclose:
		m.navigateRow(m.rowIndex(m.tree[target.parent].row.Session.Ref.Reference))
		m.setExpanded(target.parent, !m.expanded[target.parent])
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
