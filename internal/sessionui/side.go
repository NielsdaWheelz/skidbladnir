package sessionui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
)

// side is the right sidebar: what the folder of the session shown holds. The
// browser draws it right of a visit in a wide window and reads the session's
// checkout for it.
type side struct {
	lane      lane        // the checkout read; trailing owes the session shown one
	visit     *visit      // whose report and reason these are
	report    *sideReport // nil: not read
	reason    string      // why not, once a read has failed
	readAt    time.Time   // the last reply kept
	drawn     bool        // as followSide last saw it
	pressedAt time.Time   // the last press on it
	editing   bool        // the editor command is running
	popup     bool        // a reader is open or capturing

	unknownReview *sideAction   // a lost create reply with no scoped host result
	copyReview    pointerTarget // the exact link whose browser handoff failed
	key           sideKey
	action        *sideAction
	polling       bool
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
	operation statusOperation
	visit     *visit
	err       error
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

// The attached shell owns its directory. Checkout operations on the host also
// require that shell to be the session's active pane.
func (m *model) sideCheckout(row *fleetclient.Row) (folder, reason string) {
	current := m.rail.visit
	switch {
	case current == nil || row == nil:
		return "", "session unavailable"
	case row.Session.Connection != nil:
		return "", "ssh or mosh connection"
	case !m.rowAttachable(*row):
		return "", sideUnavailable
	}
	for _, pane := range row.Session.RawPanes {
		if pane.PaneID == current.ref.PaneID && pane.Generation == current.generation {
			if row.Session.Ref.Reference != current.ref {
				return pane.CWD, "git needs this pane active"
			}
			return pane.CWD, ""
		}
	}
	return "", "terminal changed"
}

// sideDrawn is whether the frame draws the sidebar: right of a visit's session
// where the window leaves it room.
func (m *model) sideDrawn() bool {
	left, _, width, _ := m.stage()
	return m.rail.visit != nil && left+width < m.rail.state.Columns
}

// onSide is whether column x is the drawn sidebar's, right of its divider.
func (m *model) onSide(x int) bool {
	left, _, width, _ := m.stage()
	return m.rail.visit != nil && x > left+width
}

// followSide follows the shown visit. Passive reads run while the panel is
// drawn. A shortcut can request a read for the same visit at smaller widths.
func (m *model) followSide() tea.Cmd {
	if m.rail.err != nil {
		return nil
	}
	s, drawn := &m.side, m.sideDrawn()
	seen := s.drawn
	s.drawn = drawn
	if s.visit != m.rail.visit {
		s.lane.fence()
		s.visit, s.report, s.reason, s.lane.trailing = m.rail.visit, nil, "", true
		s.unknownReview, s.copyReview = nil, pointerTarget{}
		s.key, s.action, s.polling = 0, nil, false
	}
	if drawn && !seen {
		s.lane.trailing = true
	}
	if s.visit == nil || !drawn && s.key == 0 {
		return nil
	}

	var read tea.Cmd
	row := m.rowForReference(s.visit.ref)
	if _, reason := m.sideCheckout(row); reason != "" {
		if s.reason != reason {
			s.lane.fence()
		}
		s.report, s.reason, s.lane.trailing = nil, reason, true
		if s.key != 0 {
			s.key = 0
			m.fail(reason)
		}
	} else if (s.lane.trailing || s.key != 0 || m.now.Sub(s.readAt) >= time.Minute) && m.observing() {
		client, ref := m.client, s.visit.ref
		read = s.lane.read(m.ctx, false, func(ctx context.Context, generation uint64) tea.Msg {
			return checkoutMsg{generation: generation, ref: ref, result: client.Checkout(ctx, ref)}
		})
	}
	return tea.Batch(read, m.sidePoll())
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
		if request != 0 && m.admitsClick(pointerTarget{}) {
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
		m.fail(s.reason)
	}
	return nil
}

// A passive checkout failure belongs to the currently visible sidebar.
func (m *model) sideError() string {
	s := &m.side
	if !s.drawn || s.visit == nil || s.visit != m.rail.visit {
		return ""
	}
	if _, reason := m.sideCheckout(m.rowForReference(s.visit.ref)); reason != "" {
		return ""
	}
	if s.reason == "" && (s.unknownReview != nil || s.report != nil && s.report.PullRequestOutcomeUnknown) {
		return "pull request outcome unknown"
	}
	return s.reason
}

// sideClick acts on a sidebar control a release admitted. The rail may not
// draw the session a link names. Unfold to it, or show it as a guest where the
// view leaves it out; needs input has no place for a child. One that cannot be
// attached to is refused with the rail as it was.
func (m *model) sideClick(target pointerTarget) tea.Cmd {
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
			m.fail(reason)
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
	if row == nil || sessionBrowserRow(row).key != target.browser {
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
	operation := m.status.begin()
	command := hostconfig.EditorCommand(editor, "", folder)
	return func() tea.Msg { return editorMsg{operation: operation, visit: current, err: command.Run()} }
}

func (m *model) onEditor(message editorMsg) {
	m.side.editing = false
	if message.visit != m.side.visit {
		return
	}
	var exit *exec.ExitError
	switch {
	case message.err == nil:
		m.status.finish(message.operation, statusSuccess{"editor command completed"})
	case errors.As(message.err, &exit):
		status := exit.ExitCode()
		if ended := exit.Sys().(syscall.WaitStatus); ended.Signaled() {
			status = 128 + int(ended.Signal()) // a shell's status for a signal
		}
		m.status.finish(message.operation, statusFailure{fmt.Sprintf("editor exited with status %d", status)})
	default:
		m.status.finish(message.operation, statusFailure{"editor could not be started"})
	}
}
