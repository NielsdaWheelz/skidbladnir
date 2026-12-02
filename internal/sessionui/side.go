package sessionui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

// side is the right sidebar: what the folder of the session shown holds. The
// compositor shows its pane beside a visit in a wide window; the browser reads
// the session's checkout, paints the frame and acts on the clicks tmux records.
type side struct {
	lane    lane             // the checkout read; trailing owes the session shown one
	visit   *visit           // whose report and reason these are
	report  *sideReport      // nil: not read
	reason  string           // why not, once a read has failed
	readAt  time.Time        // the last reply kept
	state   compositor.State // as paintSide last saw it
	paint   int              // the revision of the last sent controls
	sent    string           // its text
	lines   []line           // and its controls
	editing bool             // the editor command is running
	popup   bool             // a reader is open or capturing

	unknownReview *sideAction   // a lost create reply with no scoped host result
	copyReview    pointerTarget // the exact link whose browser handoff failed
	key           sideKey
	action        *sideAction
	answer        actionCaption
	polling       bool
	resultUntil   time.Time
}

type sideReport struct {
	checkout.Report
	ref fleetclient.Reference // the pane whose folder was read
}

// A receipt can arrive after the Git observation that preceded it.
func (r *sideReport) needsRefresh() bool {
	return r != nil && r.Last != nil && !r.Last.At.Before(r.ObservedAt)
}

type checkoutMsg struct {
	ref        fleetclient.Reference
	generation uint64
	result     fleetclient.Result
}
type editorMsg struct {
	visit *visit
	err   error
}

const (
	sideText        = compositor.SideColumns - 4 // one blank, the sign cell, one blank, the text, one blank
	sideUnavailable = "machine unavailable"
)

// checkoutAfterInventory owes the session shown a read when an inventory no
// longer reads it as working (an agent's turn, and its edits, have ended) or
// names another active pane for it, or none: the folder read is that pane's.
func (m *model) checkoutAfterInventory(previous, received fleetclient.Peer) {
	current := m.rail.visit
	if current == nil || current.ref.Machine != received.Machine {
		return
	}
	shown := func(peer fleetclient.Peer) *fleetclient.Session {
		for _, session := range peer.Sessions {
			if session.Ref.SessionEqual(current.ref) {
				return &session
			}
		}
		return nil
	}
	before, after := shown(previous), shown(received)
	s := &m.side
	if before == nil && after == nil {
		return
	}
	if before == nil || after == nil || before.Ref != after.Ref || before.CWD != after.CWD {
		s.lane.fence()
		s.report, s.reason, s.action, s.lane.trailing = nil, "", nil, true
		s.unknownReview, s.copyReview = nil, pointerTarget{}
		s.answer, s.resultUntil = actionCaption{}, time.Time{}
		return
	}
	nowWorking := after.TerminalStatus.Activity == api.ActivityWorking
	if before.TerminalStatus.Activity == api.ActivityWorking && !nowWorking {
		s.lane.trailing = true
	}
	if a := s.action; a != nil && after.Ref.Reference == a.ref && !a.asked.IsZero() {
		if a.working && after.TerminalStatus.Activity == api.ActivityIdle {
			s.action, s.lane.trailing = nil, true
		}
		a.working = a.working || nowWorking
	}
}

// sideUnasked is the browser's own reason not to read row's checkout, or "".
func (m *model) sideUnasked(row *fleetclient.Row) string {
	switch {
	case row == nil: // its host answers for a session no longer listed
	case row.Session.Connection != nil:
		return "ssh or mosh connection"
	case !m.rowAttachable(*row):
		return sideUnavailable
	}
	return ""
}

// paintSide follows the shown visit. Passive reads run while the panel is
// visible. A shortcut can request a read for the same visit at smaller widths.
func (m *model) paintSide() tea.Cmd {
	if m.rail.err != nil {
		return nil
	}
	s, state := &m.side, m.rail.state
	seen := s.state
	s.state = state
	if s.visit != m.rail.visit {
		s.lane.fence()
		s.visit, s.report, s.reason, s.lane.trailing = m.rail.visit, nil, "", true
		s.unknownReview, s.copyReview = nil, pointerTarget{}
		s.key, s.action, s.answer, s.polling, s.resultUntil = 0, nil, actionCaption{}, false, time.Time{}
	}
	if state.Side && !seen.Side {
		s.lane.trailing = true
	}
	if s.visit == nil || !state.Side && s.key == 0 {
		return nil
	}

	var read tea.Cmd
	row := m.rowForReference(s.visit.ref)
	if reason := m.sideUnasked(row); reason != "" {
		if s.reason != reason {
			s.lane.fence()
		}
		s.report, s.reason, s.lane.trailing = nil, reason, true
		if s.key != 0 {
			s.key = 0
			m.answerSide(reason)
		}
	} else if (s.lane.trailing || s.key != 0 || m.now.Sub(s.readAt) >= time.Minute) && m.observing() {
		client, ref := m.client, s.visit.ref
		if row != nil {
			ref = row.Session.Ref.Reference
		}
		read = s.lane.read(m.ctx, false, func(ctx context.Context, generation uint64) tea.Msg {
			return checkoutMsg{generation: generation, ref: ref, result: client.Checkout(ctx, ref)}
		})
	}
	if !state.Side {
		return read
	}

	lines := m.sideLines()
	var act tea.Cmd
	if state.SideClicks != seen.SideClicks {
		act = m.sideClick(state.SideClick, lines)
		lines = m.sideLines()
	}
	next := paintedBrowser{lines: lines, width: compositor.SideColumns}
	prior := paintedBrowser{lines: s.lines, width: compositor.SideColumns}
	controlsChanged := !sameSideControls(prior, next)
	down := state.SideDown
	var frame strings.Builder
	frame.WriteString("\x1b[H\x1b[2J\x1b[?25l")
	for y, l := range lines {
		if down[2] == s.paint && y == down[1] && !controlsChanged {
			hit := next.at(down[0], y)
			if hit.target.kind != 0 {
				l = slices.Clone(l)
				cells := l[hit.first].pointer.cells
				for i := hit.first; cells > 0; i++ {
					l[i].background = m.ground.raise
					l[i].inverse = m.ground.raise == nil
					cells -= ansi.StringWidth(l[i].text)
				}
			}
		}
		text := m.renderLine(l)
		if m.ground.noColor {
			text = ansi.Strip(text)
		}
		fmt.Fprintf(&frame, "\x1b[%d;1H%s", y+1, text)
	}
	if controlsChanged {
		s.paint++
	}
	if controlsChanged || state.Side != seen.Side || state.Rows != seen.Rows || frame.String() != s.sent {
		s.sent, s.lines = frame.String(), lines
		if err := m.rail.client.Side(s.sent, s.paint); err != nil {
			m.rail.err = err
			return tea.Quit
		}
	}
	return tea.Batch(read, act, m.sidePoll())
}

// Only the cells and operands of the controls name a frame revision.
func sameSideControls(first, second paintedBrowser) bool {
	for y := range max(len(first.lines), len(second.lines)) {
		for x := 1; x < compositor.SideColumns-1; x++ {
			if first.at(x, y).target != second.at(x, y).target {
				return false
			}
		}
	}
	return true
}

// The lane fences replies across visits and active-pane changes.
func (m *model) acceptCheckout(message checkoutMsg) tea.Cmd {
	s := &m.side
	if _, current := s.lane.land(message.generation); !current || !m.observing() {
		return nil
	}
	s.readAt = m.now
	request := s.key
	s.key = 0
	if message.result.OK {
		report := &sideReport{Report: message.result.Value.(checkout.Report), ref: message.ref}
		m.reconcileSideAction(report)
		s.report, s.reason = report, ""
		if request != 0 && m.admitsClick() {
			return m.runSideKey(request, report)
		}
		return nil
	}
	failure := message.result.Error
	m.invalidateAccess(s.visit.ref.Machine, failure)
	s.report, s.reason = nil, failure.Message
	if s.reason == "" {
		s.reason = sideUnavailable
	}
	if request != 0 {
		m.answerSide(s.reason)
	}
	return nil
}

// sideClick acts when the press and the release lie on one control of the
// frame that was on screen, and a fresh frame still has it there. A frame sent
// in between asks for a click on a control again; a release off the control
// does nothing, and neither does a press on no control.
func (m *model) sideClick(click [5]int, fresh []line) tea.Cmd {
	s := &m.side
	if m.rail.moving || !m.admitsClick() {
		return nil
	}
	sent := paintedBrowser{lines: s.lines, width: compositor.SideColumns}
	target := sent.at(click[0], click[1]).target
	current := (paintedBrowser{lines: fresh, width: compositor.SideColumns}).at(click[0], click[1]).target
	if click[2] != s.paint {
		// The frame pressed is gone: the last one sent and the fresh one stand in for it.
		if target.kind != 0 || current.kind != 0 {
			m.answerSide(listingChanged)
		}
		return nil
	}
	if target.kind == 0 || sent.at(click[3], click[4]).target != target {
		return nil
	}
	if current != target ||
		(paintedBrowser{lines: fresh, width: compositor.SideColumns}).at(click[3], click[4]).target != target {
		m.answerSide(listingChanged)
		return nil
	}
	// The rail may not draw the session named. Unfold to it, or show it as a
	// guest where the view leaves it out; needs input has no place for a child.
	// One that cannot be attached to is refused with the rail as it was.
	switch target.kind {
	case pointerFamilyReveal:
		if m.busy || m.fold.lost != nil {
			return nil
		}
		return m.revealFamily(target.source)
	case pointerAttach, pointerFamilyParent, pointerFamilyChild:
		if m.busy {
			return nil
		}
		row, reason := m.sessionLinkRow(target)
		if reason == "" {
			reason = m.attachGuard(*row)
		}
		if reason != "" {
			m.answerSide(reason)
			return nil
		}
		m.selectLinkedRow(row)
		target.kind = pointerAttach
	}
	return m.click(target)
}

// A session link can outlive a fleet update or a reader's keyboard selection.
// Revalidate its exact pane and the structural edge before changing focus.
// A sharer's membership comes from the freshly painted checkout report.
func (m *model) sessionLinkRow(target pointerTarget) (*fleetclient.Row, string) {
	row := m.rowForReference(target.ref)
	if row == nil || row.Session.Ref.Reference != target.ref {
		return nil, listingChanged
	}
	switch target.kind {
	case pointerFamilyParent:
		parent := m.family(target.source).parent
		if parent == nil || parent.Session.Ref.Reference != target.ref {
			return nil, listingChanged
		}
	case pointerFamilyChild:
		children := m.family(target.source).children
		if !slices.ContainsFunc(children, func(child fleetclient.Row) bool { return child.Session.Ref.Reference == target.ref }) {
			return nil, listingChanged
		}
	}
	if !m.rowAttachable(*row) || target.kind == pointerFamilyChild && !row.Available {
		return nil, m.rowRefusal(*row, "attach")
	}
	return row, ""
}

// openEditor starts the editor command once and waits for it. The folder is
// "$1", never part of the shell text. The child has its own session and no
// terminal, and is never signalled: quitting abandons the wait and leaves it.
func (m *model) openEditor(editor, folder string) tea.Cmd {
	s := &m.side
	if s.editing {
		return nil
	}
	s.editing = true
	current := s.visit
	command := exec.Command("/bin/sh", "-c", editor, "sh", folder)
	command.Env = slices.DeleteFunc(os.Environ(), func(value string) bool {
		return strings.HasPrefix(value, "TMUX=") || strings.HasPrefix(value, "TMUX_PANE=")
	})
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return func() tea.Msg { return editorMsg{visit: current, err: command.Run()} }
}

func (m *model) onEditor(message editorMsg) {
	m.side.editing = false
	if message.visit != m.side.visit {
		return
	}
	var exit *exec.ExitError
	switch {
	case message.err == nil:
		m.answerSide("editor command completed")
	case errors.As(message.err, &exit):
		status := exit.ExitCode()
		if ended := exit.Sys().(syscall.WaitStatus); ended.Signaled() {
			status = 128 + int(ended.Signal()) // a shell's status for a signal
		}
		m.answerSide(fmt.Sprintf("editor exited with status %d", status))
	default:
		m.answerSide("editor could not be started")
	}
}
