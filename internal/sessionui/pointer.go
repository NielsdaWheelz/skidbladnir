package sessionui

import (
	"context"
	"os/exec"
	"runtime"

	tea "charm.land/bubbletea/v2"
)

func openDesktopURL(ctx context.Context, url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return exec.CommandContext(ctx, opener, url).Run()
}

type reviewHandoffMsg struct {
	visit  *visit
	target pointerTarget
	err    error
}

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
	if mouse.Mod != 0 || m.busy && m.fold.lost == nil {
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
			case foldNone:
				m.feedback = actionCaption{}
				m.move(delta)
			case foldBranch:
				if painted.preview == m.fold.branch && m.currentPointer(mouse.X, mouse.Y).preview == painted.preview {
					m.scrollBranch(delta)
				}
			}
		case tea.MouseWheelLeft, tea.MouseWheelRight:
			if m.fold.kind == foldNone {
				m.feedback = actionCaption{}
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

// A row click may park a lost draft and act on the clicked row.
func (m *model) admitsClick() bool {
	return !m.busy && m.fold.kind == foldNone || m.fold.lost != nil
}

// click acts on a control its frame admitted: the browser's, or the right
// sidebar's.
func (m *model) click(target pointerTarget) tea.Cmd {
	if m.fold.lost != nil {
		if target.kind != pointerAttach && target.kind != pointerDisclose {
			return nil
		}
		m.parkLostDraft()
	}
	m.feedback = actionCaption{}
	m.activationDisarmed = false
	switch target.kind {
	case pointerEditor:
		return m.openEditor(target.editor, target.folder)
	case pointerFile:
		return m.openFileDiff(target.ref, target.folder, target.file)
	case pointerCopyBranch:
		m.answerSide("copied branch")
		return tea.SetClipboard(target.value)
	case pointerVisitReview:
		visit, ctx := m.side.visit, m.ctx
		return func() tea.Msg { return reviewHandoffMsg{visit, target, openDesktopURL(ctx, target.value)} }
	case pointerCopyReview:
		copyURL := viewerCopy(m.ctx, target.value)
		if copyURL == nil {
			m.answerSide("clipboard unavailable")
			return nil
		}
		m.side.copyReview = pointerTarget{}
		visit := m.side.visit
		return func() tea.Msg {
			result := copyURL()
			if copied, ok := result.(passageClipboardError); ok {
				return reviewHandoffMsg{visit, target, copied.err}
			}
			return result
		}
	case pointerCheckoutDiff:
		return m.openCheckoutReader(target.ref, target.folder, target.section, target.value)
	case pointerCheckoutSteps:
		return m.startSideAction(target)
	case pointerAttach, pointerDisclose:
		if target.kind == pointerDisclose {
			target.ref = m.tree[target.parent].row.Session.Ref.Reference
		}
		m.navigateRow(m.rowIndex(target.ref))
		// Parking input may move the selection while its save still owns the writer.
		if m.busy {
			return nil
		}
		if target.kind == pointerDisclose {
			return m.toggleDisclosure()
		}
		if refusal := rowGuard("attach", true)(m); refusal != "" {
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
