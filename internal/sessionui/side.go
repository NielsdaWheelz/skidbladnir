package sessionui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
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
	report  *checkout.Report // nil: not read
	reason  string           // why not, once a read has failed
	readAt  time.Time        // the last reply kept
	state   compositor.State // as paintSide last saw it
	paint   int              // the number of the frame last sent,
	sent    string           // its text
	lines   []line           // and its controls
	editing bool             // the editor command is running
	popup   bool             // a diff is open
}

type checkoutMsg struct {
	generation uint64
	result     fleetclient.Result
}
type editorMsg struct {
	subject string
	err     error
}
type diffMsg struct{ err error }

const (
	sideText        = compositor.SideColumns - 4 // one blank, the sign cell, one blank, the text, one blank
	sideUnavailable = "machine unavailable"
)

// checkoutAfterInventory owes the session shown a read when an inventory no
// longer reads it as working (an agent's turn, and its edits, have ended) or
// names another active pane for it, or none: the folder read is that pane's.
func (m *model) checkoutAfterInventory(previous, received fleetclient.Peer) {
	current := m.rail.visit
	if current == nil {
		return
	}
	shown := func(peer fleetclient.Peer) (pane string, working bool) {
		for _, session := range peer.Sessions {
			if session.Ref.SessionEqual(current.ref) {
				return session.Ref.PaneID, session.TerminalStatus.Activity == api.ActivityWorking
			}
		}
		return "", false
	}
	before, working := shown(previous)
	after, still := shown(received)
	if working && !still || after != before {
		m.side.lane.trailing = true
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

// paintSide follows every message. A new visit starts with no report. While the
// right sidebar is drawn it reads the session shown when a read is owed (the
// sidebar appeared, ctrl-r, an agent's turn ended, its active pane changed)
// and, for edits made outside a turn, a minute after the last reply; a narrower
// window or the visit's end stops that. It acts on a click the compositor has
// counted since the last message, then sends the frame if its text or the
// compositor's state has changed. A click alone is no change, nor is the
// terminal's focus: the frame it was made on keeps its number.
func (m *model) paintSide() tea.Cmd {
	if m.rail.err != nil {
		return nil // a failed compositor call is quitting
	}
	s, state := &m.side, m.rail.state
	seen := s.state
	s.state = state
	clicked := state.SideClicks != seen.SideClicks
	// The frame draws neither, and the press that focuses a terminal is recorded
	// before its focus-in wakes the browser.
	seen.SideClicks, seen.SideClick, seen.Focused = state.SideClicks, state.SideClick, state.Focused
	changed := state != seen
	if s.visit != m.rail.visit {
		s.lane.fence()
		s.visit, s.report, s.reason, s.lane.trailing = m.rail.visit, nil, "", true
	}
	if state.Side && !seen.Side {
		s.lane.trailing = true
	}
	if s.visit == nil || !state.Side {
		return nil
	}

	var read tea.Cmd
	if row := m.rowForReference(s.visit.ref); m.sideUnasked(row) != "" {
		// What the browser does not ask it does not know; a read is owed for when it asks again.
		s.report, s.reason, s.lane.trailing = nil, "", true
	} else if (s.lane.trailing || m.now.Sub(s.readAt) >= time.Minute) && m.observing() {
		// The host admits a read by the session's active pane: the row's, not the one at enter.
		client, ref := m.client, s.visit.ref
		if row != nil {
			ref = row.Session.Ref.Reference
		}
		read = s.lane.read(m.ctx, false, func(ctx context.Context, generation uint64) tea.Msg {
			return checkoutMsg{generation: generation, result: client.Checkout(ctx, ref)}
		})
	}

	lines := m.sideLines()
	var act tea.Cmd
	if clicked {
		act = m.sideClick(state.SideClick, lines)
	}

	// Every row has its own cursor address: a parked pane keeps no wrapped row.
	var frame strings.Builder
	frame.WriteString("\x1b[H\x1b[2J\x1b[?25l")
	for y, l := range lines {
		text := m.renderLine(l)
		if m.ground.noColor {
			text = ansi.Strip(text)
		}
		fmt.Fprintf(&frame, "\x1b[%d;1H%s", y+1, text)
	}
	if changed || frame.String() != s.sent {
		s.paint++
		s.sent, s.lines = frame.String(), lines
		if err := m.rail.client.Side(s.sent, s.paint); err != nil {
			m.rail.err = err
			return tea.Quit
		}
	}
	return tea.Batch(read, act)
}

// acceptCheckout keeps a reply of the lane's current generation. A new visit
// fences the lane, so that reply answers the current visit's session. A failed
// read erases the last report.
func (m *model) acceptCheckout(message checkoutMsg) {
	s := &m.side
	if _, current := s.lane.land(message.generation); !current || !m.observing() {
		return
	}
	s.readAt = m.now
	if message.result.OK {
		report := message.result.Value.(checkout.Report)
		s.report, s.reason = &report, ""
		return
	}
	failure := message.result.Error
	m.invalidateAccess(s.visit.ref.Machine, failure)
	s.report, s.reason = nil, failure.Message
	if s.reason == "" { // no gateway answered
		s.reason = sideUnavailable
	}
}

// sideLines is the right sidebar's frame for the session shown, a pure function
// of the model. Four blocks, one blank line between: the place; what is left;
// the files; parent and children. Bold is the name and each nonzero number, the
// underline a button; ink is a branch, a hash and the names, which are links.
// A pane too short gives up its lists before its lines, and the name, the
// sharing line and the counts last.
func (m *model) sideLines() []line {
	const names = sideText - 2 // a name under a heading is indented two cells
	current, report := m.rail.visit, m.side.report
	ink := inkRole
	if m.rail.state.StageKeys {
		ink = quietRole // the session has the keys
	}
	quiet := func(text string) line { return line{{text: "   "}, {text: text, role: quietRole}} }
	count := func(number int, words string) line {
		return line{{text: "   "}, {text: strconv.Itoa(number), role: ink, bold: true}, {text: " " + words, role: quietRole}}
	}
	// A session's name is the rail's own click on that session.
	link := func(node *treeNode) line {
		session := node.row.Session
		text := cutName(attention.SingleLine(session.Name), session.NameMode, names)
		if node.row.Machine != current.ref.Machine {
			text = target(session.Name, node.row.Label, names)
		}
		l := line{{text: "     "}, {text: text, role: ink}}
		l[1:].mark(pointerTarget{kind: pointerAttach, ref: session.Ref.Reference})
		return l
	}

	row := m.rowForReference(current.ref)
	name, mode, label := current.name, "", current.host
	var parent, heading, children []line
	if row != nil {
		name, mode, label = attention.SingleLine(row.Session.Name), row.Session.NameMode, attention.SingleLine(row.Label)
		// Parent and children come from inventory, independent of the browser view.
		if row.Session.ParentUnresolved {
			parent = []line{quiet("parent unresolved")}
		} else if id := row.Session.Parent; id != nil {
			parent = []line{quiet("parent unavailable")}
			if node := m.tree[*id]; node != nil && m.rowAttachable(node.row) {
				parent = []line{quiet("parent"), link(node)}
			}
		}
		node := m.tree[row.Session.Ref.SessionRef()]
		for _, peer := range m.peers {
			sessions := slices.Clone(peer.Sessions)
			slices.SortStableFunc(sessions, fleetclient.CompareSessions) // the rail's order
			for _, session := range sessions {
				if id := session.Parent; !session.ParentUnresolved && id != nil && m.tree[*id] == node {
					children = append(children, link(m.tree[session.Ref.SessionRef()]))
				}
			}
		}
		if len(children) == 1 {
			heading = []line{quiet("child")}
		} else if len(children) > 1 {
			heading = []line{quiet("children")}
		}
	}
	title := []line{{{text: "   "}, {text: cutName(name, mode, sideText), role: ink, bold: true}}}
	machine := []line{quiet(ansi.Truncate(label, sideText, "…"))}

	var unread, folder, worktree, sharing, sharers, editor []line
	var branch, counts, pull, unmerged, fetched, files []line
	sharedWith, changedFiles := 0, 0
	if unasked := m.sideUnasked(row); unasked != "" || report == nil {
		reason := unasked
		if reason == "" {
			reason = m.side.reason
		}
		unread = []line{quiet("—")}
		// Only a host's sentence wraps, and to three rows.
		for _, text := range wrapped(reason, sideText) {
			if text != "" && len(unread) <= 3 {
				unread = append(unread, quiet(text))
			}
		}
	} else {
		where := attention.SingleLine(report.Folder)
		if rest, ok := strings.CutPrefix(where, report.Home); ok && (rest == "" || rest[0] == '/') {
			where = "~" + rest
		}
		if kept := pathTail(where, sideText); kept != "" {
			where = kept
		} else {
			where = "…" + tail(where, sideText-1)
		}
		folder = []line{quiet(where)}
		editor = []line{quiet("no editor for other machines")}
		if current.ref.Machine == m.client.Self() {
			editor = []line{quiet("editor not set")}
			if m.client.Editor() != "" {
				button := line{{text: "   "}, {text: "open in editor", role: ink, under: ansi.UnderlineSingle, underRole: ink}}
				button[1:].mark(pointerTarget{kind: pointerEditor})
				editor = []line{button}
			}
		}
		counts = []line{quiet("not in git")}
		if repository := report.Repository; repository != nil {
			if repository.WorktreeOf != "" {
				worktree = []line{quiet("worktree of " + ansi.Truncate(attention.SingleLine(repository.WorktreeOf), sideText-12, "…"))}
			}
			sharing = []line{quiet("not shared")}
			if sharedWith = len(repository.SharedWith); sharedWith > 0 {
				sessions := " sessions"
				if sharedWith == 1 {
					sessions = " session"
				}
				sharing = []line{{{text: "   "}, {text: "shared with ", role: quietRole}, {text: strconv.Itoa(sharedWith), role: ink, bold: true}, {text: sessions, role: quietRole}}}
				// One with no row is counted and not named.
				for _, ref := range repository.SharedWith {
					if node := m.tree[ref]; node != nil {
						sharers = append(sharers, link(node))
					}
				}
			}

			if repository.Branch != "" {
				branch = []line{{{text: "   "}, {text: cutName(attention.SingleLine(repository.Branch), "", sideText), role: ink}}}
			} else {
				branch = []line{{{text: "   "}, {text: "no branch · ", role: quietRole}, {text: attention.SingleLine(repository.Head), role: ink}}}
			}
			counts = []line{quiet("nothing uncommitted")}
			if repository.Changed > 0 {
				counts = []line{count(repository.Changed, "uncommitted")}
			}
			if upstream := repository.Upstream; upstream == nil {
				if repository.Branch != "" { // detached: nothing to push to
					counts = append(counts, quiet("no remote branch"))
				}
			} else {
				push := quiet("nothing to push")
				if upstream.Ahead > 0 {
					push = count(upstream.Ahead, "to push")
				}
				counts = append(counts, push)
				if upstream.Behind > 0 {
					pull = []line{count(upstream.Behind, "to pull")}
				}
			}
			switch main := repository.Default; {
			case main == nil:
				unmerged = []line{quiet("default branch unknown")}
			case repository.Branch == main.Name: // on it: nothing can be unmerged
			case main.Ahead > 0:
				words := strconv.Itoa(main.Ahead) + " not in "
				unmerged = []line{count(main.Ahead, "not in "+ansi.Truncate(attention.SingleLine(main.Name), sideText-ansi.StringWidth(words), "…"))}
			default:
				unmerged = []line{quiet("all in " + ansi.Truncate(attention.SingleLine(main.Name), sideText-7, "…"))}
			}
			fetched = []line{quiet("no fetch recorded")}
			if at := repository.FetchedAt; at != nil {
				// Today is the host's: the clock that dated the fetch also dated the read.
				local, layout := at.Local(), time.DateOnly
				if local.Format(time.DateOnly) == report.ObservedAt.Local().Format(time.DateOnly) {
					layout = "15:04"
				}
				fetched = []line{quiet("fetched " + local.Format(layout))}
			}

			// A file's letter is in the sign cell; its name is the link, its directory a note.
			changedFiles = repository.Changed
			for _, file := range repository.Files {
				path := attention.SingleLine(file.Path)
				at := strings.LastIndex(strings.TrimSuffix(path, "/"), "/")
				l := line{{text: " "}, {text: file.Code, role: quietRole}, {text: " "}, {text: cutName(path[at+1:], "", sideText), role: ink}}
				l[3:].mark(pointerTarget{kind: pointerFile, file: file})
				if note := pathTail(path[:max(at, 0)], sideText-l[3:].width()-2); note != "" {
					l = append(l, span{text: "  " + note, role: quietRole})
				}
				files = append(files, l)
			}
		}
	}

	// list is the first shown of rows and, when total has more, how many more.
	list := func(rows []line, shown, total int, indent, one, many string) []line {
		if shown == 0 || shown >= total {
			return rows[:shown]
		}
		if total-shown == 1 {
			many = one
		}
		return slices.Concat(rows[:shown], []line{quiet(indent + "… " + strconv.Itoa(total-shown) + " more " + many)})
	}
	shownFiles, shownChildren, shownSharers := len(files), len(children), len(sharers)
	lineage, blanks := true, true
	// What a pane too short gives up after its lists, in this order.
	yielding := []*[]line{&fetched, &worktree, &editor, &machine, &folder, &branch, &pull}
	for {
		blocks := [4][]line{
			slices.Concat(title, machine, unread, folder, worktree, sharing, list(sharers, shownSharers, sharedWith, "  ", "session", "sessions"), editor),
			slices.Concat(branch, counts, pull, unmerged, fetched),
			list(files, shownFiles, changedFiles, "", "file", "files"),
		}
		if lineage {
			blocks[3] = slices.Concat(parent, heading, list(children, shownChildren, len(children), "  ", "child", "children"))
		}
		var lines []line
		for _, block := range blocks {
			if blanks && len(block) > 0 && len(lines) > 0 {
				lines = append(lines, nil)
			}
			lines = append(lines, block...)
		}
		switch height := m.rail.state.Rows; {
		case len(lines) <= height:
			return lines
		case shownFiles > 0:
			shownFiles--
		case shownChildren > 1:
			shownChildren--
		case lineage:
			lineage = false
		case blanks:
			blanks = false
		case shownSharers > 0:
			shownSharers--
		case len(yielding) > 0:
			*yielding[0], yielding = nil, yielding[1:]
		default:
			return lines[:height]
		}
	}
}

// pathTail keeps the end of a path that does not fit: whole components behind
// "…/", or nothing when even the last is too long.
func pathTail(path string, room int) string {
	for ansi.StringWidth(path) > room {
		_, rest, cut := strings.Cut(strings.TrimPrefix(path, "…/"), "/")
		if !cut {
			return ""
		}
		path = "…/" + rest
	}
	return path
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
			m.fail(listingChanged)
		}
		return nil
	}
	if target.kind == 0 || sent.at(click[3], click[4]).target != target {
		return nil
	}
	if current != target {
		// The same text can hold another control: resend, as the rail repaints its hit map.
		s.sent = ""
		m.fail(listingChanged)
		return nil
	}
	// The rail may not draw the session named. Unfold to it, or show it as a
	// guest where the view leaves it out; needs input has no place for a child.
	// One that cannot be attached to is refused with the rail as it was.
	if target.kind == pointerAttach && m.rowIndex(target.ref) < 0 {
		row := m.rowForReference(target.ref)
		if refusal := m.attachGuard(*row); refusal != "" {
			m.fail(refusal)
			return nil
		}
		if m.view.kind == viewNeedsInput && (row.Session.Parent != nil || row.Session.ParentUnresolved) {
			m.chooseView(selectedView{})
		}
		m.selectVisit(target.ref)
		m.rebuild()
	}
	return m.click(target)
}

// openEditor starts the editor command once and waits for it. The folder is
// "$1", never part of the shell text. The child has its own session and no
// terminal, and is never signalled: quitting abandons the wait and leaves it.
func (m *model) openEditor() tea.Cmd {
	s := &m.side
	if s.editing {
		return nil
	}
	s.editing = true
	subject := s.visit.subject()
	m.inform(subject + ": editor command started.")
	command := exec.Command("/bin/sh", "-c", m.client.Editor(), "sh", s.report.Folder)
	command.Env = slices.DeleteFunc(os.Environ(), func(value string) bool {
		return strings.HasPrefix(value, "TMUX=") || strings.HasPrefix(value, "TMUX_PANE=")
	})
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return func() tea.Msg { return editorMsg{subject: subject, err: command.Run()} }
}

func (m *model) onEditor(message editorMsg) {
	m.side.editing = false
	var exit *exec.ExitError
	switch {
	case message.err == nil:
	case errors.As(message.err, &exit):
		status := exit.ExitCode()
		if ended := exit.Sys().(syscall.WaitStatus); ended.Signaled() {
			status = 128 + int(ended.Signal()) // a shell's status for a signal
		}
		m.fail(fmt.Sprintf("%s: editor command exited with status %d.", message.subject, status))
	default:
		m.fail(message.subject + ": editor command could not be started.")
	}
}

// openDiff shows one file's diff in a popup over the window until its pager
// closes. Each word is one argument; git writes nothing.
func (m *model) openDiff(file checkout.File) tea.Cmd {
	s := &m.side
	if s.popup {
		return nil
	}
	refusal := ""
	switch _, err := exec.LookPath("git"); {
	case s.visit.ref.Machine != m.client.Self():
		refusal = "no diff for other machines"
	case err != nil:
		refusal = "git was not found"
	case s.report.Repository.Head == "":
		refusal = "nothing is committed yet"
	case strings.HasSuffix(file.Path, "/"):
		refusal = "a new folder has no diff"
	}
	if refusal != "" {
		m.fail(s.visit.subject() + ": " + refusal + "; nothing was opened.")
		return nil
	}
	// The pager is forced and kept open, whatever the user's git says of a short diff.
	// Git is told the folder, so the popup's own does not matter.
	args := []string{"env", "GIT_PAGER=less -R -+F -+X", "git", "-C", s.report.Folder, "--no-optional-locks", "--literal-pathspecs", "--paginate",
		"-c", "core.fsmonitor=false", "-c", "diff.autoRefreshIndex=false", "diff", "--no-ext-diff"}
	switch file.Code {
	case "R":
		args = append(args, "HEAD", "-M", "--", file.From, file.Path)
	case "N":
		args = append(args, "--no-index", "--", "/dev/null", file.Path)
	default:
		args = append(args, "HEAD", "--", file.Path)
	}
	s.popup = true
	ctx, client := m.ctx, m.rail.client
	return func() tea.Msg { return diffMsg{client.Popup(ctx, args...)} }
}

func (m *model) onDiff(message diffMsg) tea.Cmd {
	m.side.popup = false
	if message.err != nil && m.observing() {
		m.rail.err = message.err
		return tea.Quit
	}
	return nil
}
