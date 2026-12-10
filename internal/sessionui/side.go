package sessionui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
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

// side owns the checkout lane for the shown session.
type side struct {
	sections  context.CancelFunc // cancel sections when their selection or subject changes
	browser   *browserRowKey
	lane      lane        // the checkout read; trailing owes the session shown one
	shown     shownKey    // whose report and reason these are
	report    *sideReport // nil: not read
	reason    string      // why not, once a read has failed
	readAt    time.Time   // the last reply kept
	drawn     bool        // as followSide last saw it
	pressedAt time.Time   // the last press on it
	editing   bool        // the editor command is running
	popup     popupPhase

	unknownReview *sideAction   // a lost create reply with no scoped host result
	copyReview    pointerTarget // the exact link whose browser handoff failed
	key           sideKey
	action        *sideAction
	polling       bool
}

type sideReport struct {
	checkout.Report
	selectedFolder                         string
	key                                    api.CheckoutKey
	authority                              api.LaunchHostCapabilities
	detailState, reviewState, sharingState string
	core                                   *checkout.Report
	detail, review                         *checkout.Observation
	rows                                   []api.SessionRef
	sectionCtx                             context.Context
	sectionGeneration                      uint64 // sharing and review can finish across a same-subject core refresh
	sectionsAt                             time.Time
	shown                                  shownKey
}

// Compose each visible section from its own observation. A missing detail
// cannot hide a known pull request or sharing result. Only history correction
// requires both local and published heads to agree.
func (r *sideReport) compose() {
	r.Report = *r.core
	if r.Repository == nil {
		return
	}
	var history *checkout.HistorySubject
	if r.detail != nil && r.detail.State == "ready" {
		r.Report, history = *r.detail.Report, r.detail.History
	}
	repo := *r.Repository
	r.Repository = &repo
	repo.SharedWith = r.rows
	review := r.review
	if review == nil || review.Report == nil || review.Report.Repository == nil {
		return
	}
	if history != nil && review.History != nil && *history != *review.History {
		return
	}
	evidence := review.Report
	r.PullRequest, r.PullRequestOutcomeUnknown, r.ReviewCommand, r.Run = evidence.PullRequest, evidence.PullRequestOutcomeUnknown, evidence.ReviewCommand, evidence.Run
	if review.State == "ready" && history != nil && review.History != nil {
		repo.Committed, repo.Pushed = evidence.Repository.Committed, evidence.Repository.Pushed
	}
}

type checkoutMsg struct {
	authority  api.LaunchHostCapabilities
	part       string
	shown      shownKey
	generation uint64
	result     fleetclient.Result
}
type editorMsg struct {
	operation statusOperation
	shown     shownKey
	err       error
}

const (
	sideText        = compositor.SideColumns - 4 // one blank, the sign cell, one blank, the text, one blank
	sideUnavailable = "session binding unverified"
)

func (s *side) owe() { s.lane.trailing = true }

func (s *side) invalidate() {
	s.lane.fence()
	if s.sections != nil {
		s.sections()
		s.sections = nil
	}
	s.report, s.reason, s.action, s.polling = nil, "", nil, false
	s.unknownReview, s.copyReview = nil, pointerTarget{}
	s.owe()
}

// checkoutAfterInventory owes the session shown a read when an inventory no
// longer reads it as working (an agent's turn, and its edits, have ended) or
// names another active pane for it, or none: the folder read is that pane's.
func (m *model) checkoutAfterInventory(previous, received fleetclient.Peer) {
	current := m.shown()
	if current.ref.Machine != received.Machine {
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
	if previous.LifecycleAuthority == nil || received.LifecycleAuthority == nil || !sameCheckoutHost(*previous.LifecycleAuthority, *received.LifecycleAuthority) || before == nil || after == nil || before.Ref != after.Ref || before.CWD != after.CWD {
		s.invalidate()
		return
	}
	nowWorking := after.TerminalStatus.Activity == api.ActivityWorking
	if before.TerminalStatus.Activity == api.ActivityWorking && !nowWorking {
		s.owe()
	}
	if a := s.action; a != nil && after.Ref.Reference == a.ref && !a.asked.IsZero() {
		if a.working && after.TerminalStatus.Activity == api.ActivityIdle {
			s.action = nil
			s.owe()
		}
		a.working = a.working || nowWorking
	}
}

// A chat needs its listed binding. A raw terminal also needs its exact pane
// generation to be the session's active pane.
func (m *model) sideCheckout(row *fleetclient.Row) (folder, reason string) {
	current := m.shown()
	switch {
	case current.ref.IsZero() || row == nil:
		return "", "session unavailable"
	case row.Session.Connection != nil:
		return "", "ssh or mosh connection"
	case !m.rowVisitAllowed(*row):
		return "", sideUnavailable
	}
	if !current.native {
		if row.Session.Ref.Reference != current.ref {
			return "", "session changed"
		}
		if live, _ := row.Session.ManagedLiveTarget(); live != current.live {
			return "", "session changed"
		}
		if actor := sessionBrowserRow(row).key.actor; actor != (api.PeerForeground{}) && actor != current.writer.Foreground {
			return "", "session changed"
		}
		return row.Session.CWD, ""
	}
	if _, imported := current.live.Binding.(api.ImportedBinding); imported && row.Session.Ref.Reference == current.ref {
		return row.Session.CWD, ""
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

// sideDrawn reports whether the frame leaves the shown session a sidebar.
func (m *model) sideDrawn() bool {
	left, _, width, _ := m.stage()
	return m.rail.client != nil && !m.shown().ref.IsZero() && left+width < m.rail.state.Columns
}

func (m *model) onSide(x, y int) bool {
	left, _, width, _ := m.stage()
	return m.sideDrawn() && x > left+width && y >= 0 && y < m.footer().body()
}

// Passive reads run while the panel is drawn. A shortcut can request a read
// for the same binding at smaller widths.
func (m *model) followSide() tea.Cmd {
	if m.rail.err != nil {
		return nil
	}
	s, current, drawn := &m.side, m.shown(), m.sideDrawn()
	seen := s.drawn
	s.drawn = drawn
	if s.shown != current {
		s.invalidate()
		s.shown, s.key, s.polling = current, 0, false
	}
	if drawn && !seen {
		s.owe()
	}
	if current.ref.IsZero() || !drawn && s.key == 0 {
		return nil
	}

	var read tea.Cmd
	row := m.rowForReference(current.ref)
	if _, reason := m.sideCheckout(row); reason != "" {
		if s.reason != reason {
			s.invalidate()
		}
		s.report, s.reason, s.lane.trailing = nil, reason, true
		if s.key != 0 {
			s.key = 0
			m.fail(reason)
		}
	} else if (s.lane.trailing || s.key != 0 && (s.report == nil || s.report.detailState != "pending") || m.now.Sub(s.readAt) >= time.Minute) && m.observing() {
		client := m.client
		authority := m.checkoutAuthority(current.ref.Machine)
		read = s.lane.read(m.ctx, false, func(ctx context.Context, generation uint64) tea.Msg {
			return checkoutMsg{generation: generation, shown: current, part: "core", authority: authority, result: client.CheckoutObservation(ctx, authority, current.live, "core", nil)}
		})
	}
	return tea.Batch(read, m.sidePoll())
}

func sameCheckoutHost(a, b api.LaunchHostCapabilities) bool {
	return a.HostCapabilities == b.HostCapabilities && a.Checkout == b.Checkout
}

func (m *model) checkoutAuthority(machine string) api.LaunchHostCapabilities {
	if i := m.peerIndex(machine); i >= 0 && m.peers[i].LifecycleAuthority != nil {
		return *m.peers[i].LifecycleAuthority
	}
	return api.LaunchHostCapabilities{}
}

// A reply belongs to the exact selection, enrollment, core read and section.
// Each optional section repaints independently, including its own failure.
func (m *model) acceptCheckout(msg checkoutMsg) tea.Cmd {
	s := &m.side
	if msg.part == "core" {
		if _, current := s.lane.land(msg.generation); !current {
			return nil
		}
	}
	generation := s.lane.generation
	if msg.part == "sharing" || msg.part == "review" {
		if s.report == nil {
			return nil
		}
		generation = s.report.sectionGeneration
	}
	if msg.generation != generation || msg.shown != m.shown() || !sameCheckoutHost(msg.authority, m.checkoutAuthority(msg.shown.ref.Machine)) || !m.observing() {
		return nil
	}
	var observation checkout.Observation
	if msg.result.OK {
		observation = msg.result.Value.(checkout.Observation)
	} else {
		f := msg.result.Error
		m.invalidateAccess(msg.shown.ref.Machine, f)
		if msg.part != "core" && (f.Code == "CheckoutChanged" || f.Code == "TerminalTargetChanged" || f.Code == "SessionIdentityMismatch") {
			s.invalidate()
			return nil
		}
		observation.State, observation.Reason = "unavailable", f.Message
	}
	if msg.part == "core" {
		s.readAt = m.now
		r := s.report
		same := r != nil && r.core != nil && observation.Key != nil && *observation.Key == r.key &&
			r.shown == msg.shown && sameCheckoutHost(r.authority, msg.authority) && r.selectedFolder == observation.SelectedFolder
		if !same && s.sections != nil {
			s.sections()
			s.sections = nil
		}
		if observation.Report == nil {
			s.report, s.reason = nil, observation.Reason
			if s.reason == "" {
				s.reason = "checkout unavailable"
			}
			if s.key != 0 {
				s.key = 0
				m.fail(s.reason)
			}
			return nil
		}
		if !same {
			r = &sideReport{selectedFolder: observation.SelectedFolder, shown: msg.shown, authority: msg.authority}
			if observation.Key != nil {
				r.sharingState, r.reviewState = "pending", "pending"
			}
		}
		if !same || !reflect.DeepEqual(r.core.Repository, observation.Report.Repository) {
			r.detail, r.detailState = nil, "pending"
		}
		r.core = observation.Report
		r.compose()
		s.report, s.reason = r, ""
		var parts []tea.Cmd
		if observation.Key == nil || s.key == sideEditor {
			key := s.key
			s.key = 0
			if key != 0 && m.admitsClick(pointerTarget{}) {
				parts = append(parts, m.runSideKey(key, r))
			}
			if observation.Key == nil {
				return tea.Batch(parts...)
			}
		}
		r.key = *observation.Key
		if s.key == sideDiff {
			r.detailState = "pending"
		}
		requested := []string{"detail"}
		if !same || m.now.Sub(r.sectionsAt) >= time.Minute {
			if s.sections != nil {
				s.sections()
			}
			r.sectionCtx, s.sections = context.WithCancel(m.ctx)
			r.sectionGeneration, r.sectionsAt = msg.generation, m.now
			requested = append(requested, "sharing", "review")
		}
		client, ctx, subject := m.client, r.sectionCtx, r.key
		for _, part := range requested {
			parts = append(parts, func() tea.Msg {
				return checkoutMsg{shown: msg.shown, authority: msg.authority, generation: msg.generation, part: part, result: client.CheckoutObservation(ctx, msg.authority, msg.shown.live, part, &subject)}
			})
		}
		return tea.Batch(parts...)
	}
	r := s.report
	if r == nil || r.Repository == nil || observation.Key != nil && *observation.Key != r.key {
		return nil
	}
	if msg.part == "detail" && observation.Report != nil && observation.SelectedFolder != r.selectedFolder {
		s.invalidate()
		return nil
	}
	switch msg.part {
	case "sharing":
		r.rows, r.sharingState = observation.Rows, observation.State
	case "detail":
		r.detail, r.detailState = &observation, observation.State
	case "review":
		r.review, r.reviewState = &observation, observation.State
	}
	r.compose()
	if msg.part == "review" && (r.PullRequest != nil || r.ReviewCommand != nil && r.Run == nil && !r.PullRequestOutcomeUnknown) {
		s.unknownReview = nil
	}
	if run := r.Run; s.action == nil && run != nil && run.Matches(r.authority.StoreIncarnation, r.shown.live, r.key.Worktree, run.ID) {
		action := &sideAction{id: run.ID, ref: r.shown.ref, shown: r.shown, key: r.key, authority: r.authority}
		switch run.Phase {
		case api.CheckoutRunning:
			s.action = action
		case api.CheckoutUnknown:
			s.unknownReview = action
		}
	}
	if a := s.action; msg.part == "detail" && a != nil && a.id == "" && !a.pending &&
		(a.refused || r.Repository.Conflicts == 0) {
		s.action = nil
	}
	if msg.part == "detail" && s.key != 0 {
		key := s.key
		s.key = 0
		if observation.State != "ready" {
			m.fail("checkout details unavailable")
			return nil
		}
		if m.admitsClick(pointerTarget{}) {
			return m.runSideKey(key, r)
		}
	}
	return nil
}

// A passive checkout failure belongs to the currently visible sidebar.
func (m *model) sideError() string {
	s := &m.side
	if !s.drawn || s.shown.ref.IsZero() || s.shown != m.shown() {
		return ""
	}
	if _, reason := m.sideCheckout(m.rowForReference(s.shown.ref)); reason != "" {
		return ""
	}
	if s.reason == "" && (s.report != nil && (s.report.PullRequestOutcomeUnknown || s.unknownReview != nil && s.unknownReview.key == s.report.key)) {
		return "pull request outcome unknown"
	}
	if s.reason == "" && s.report != nil && s.report.UnavailableAction != "" {
		return "cannot bind this worktree safely"
	}
	return s.reason
}

// sideClick acts on a sidebar control a release admitted. The rail may not
// draw the session a link names. Unfold to it, or show it as a guest where the
// view leaves it out; needs input has no place for a child. One that cannot be
// attached to is refused with the rail as it was.
func (m *model) sideClick(target pointerTarget) tea.Cmd {
	if target.shown != m.shown() {
		m.fail(listingChanged)
		return nil
	}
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
	current := m.shown()
	operation := m.status.begin()
	command := hostconfig.EditorCommand(editor, "", folder)
	return func() tea.Msg { return editorMsg{operation: operation, shown: current, err: command.Run()} }
}

func (m *model) onEditor(message editorMsg) {
	m.side.editing = false
	if message.shown != m.shown() {
		return
	}
	var exit *exec.ExitError
	switch {
	case message.err == nil:
		m.status.finish(message.operation, nil)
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
