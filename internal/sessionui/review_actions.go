package sessionui

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type readerAction struct {
	label string
	run   func() tea.Cmd
}

func (m *reader) back() tea.Cmd {
	switch {
	case m.panel == "choose" && m.chooser != nil:
		m.returnFromChooser()
	case m.panel == "resume":
		m.sharedTurn = nil
		m.panel, m.focus, m.control = "question", "question", 0
	case m.panel == "question":
		m.panel, m.focus = "page", "page"
	case m.panel == "note" || m.panel == "search":
		m.panel, m.focus = "page", "page"
	case m.draftReturn && m.panel == "page":
		m.panel, m.focus, m.draftReturn = "draft", "draft", false
		if n := len(m.returns); n > 0 {
			m.replaceReading(m.returns[n-1])
			m.returns = m.returns[:n-1]
			m.mark = m.book.mark
		}
	case m.panel != "page":
		m.panel, m.focus = "page", "page"
	case len(m.returns) > 0:
		n := len(m.returns) - 1
		m.replaceReading(m.returns[n])
		m.returns = m.returns[:n]
		m.mark = m.book.mark
		m.focus = "page"
	default:
		return tea.Quit
	}
	return nil
}
func (m *reader) live(ref fleetclient.Reference) tea.Cmd {
	if ref.PaneID == "" {
		m.notice = "choose a live session"
		return nil
	}
	if err := compositor.WriteHandoff(m.handoff+".return", []byte(ref.Encode())); err != nil {
		m.notice = "could not return to terminal"
		return nil
	}
	return tea.Quit
}
func (m *reader) sendModes() ([]string, bool) {
	if m.panel == "question" {
		return m.aside.modes()
	}
	return m.controls.AvailableModes, m.controls.CurrentRoot != "" || m.controls.Activity == "working"
}
func (m *reader) focusedSend(mode string) tea.Cmd {
	modes, _ := m.sendModes()
	if !slices.Contains(modes, mode) {
		m.notice = "this destination does not offer " + mode
		return nil
	}
	switch m.panel {
	case "note":
		if m.mark == nil {
			return nil
		}
		if m.field != m.mark.Note || m.mark.Revision == 0 {
			return m.keepMark(mode, *m.mark, m.field)
		}
		return m.startSend(mode, "note", []api.ReviewMark{*m.mark})
	case "draft":
		return m.startSend(mode, "draft", nil)
	case "fold":
		return m.startSend(mode, "batch", slices.Collect(m.pendingMarks))
	case "question":
		return m.ask(mode)
	}
	return nil
}
func (m *reader) actions() []readerAction {
	var a []readerAction
	var payload string
	add := func(label string, run func() tea.Cmd) { a = append(a, readerAction{label, run}) }
	switch m.panel {
	case "resume":
		return []readerAction{{"back to aside", m.back}, {"resume saved question", m.resumeShared}}
	case "choose":
		if m.listItem(m.index).choice != nil {
			add("open", m.openSelected)
		}
		add("back", m.back)
	case "page":
		if m.mark != nil || m.book.hasSelection() {
			add("quote", func() tea.Cmd { return m.beginPassage("quote") })
			add("note", func() tea.Cmd { return m.beginPassage("note") })
			add("ask", func() tea.Cmd { return m.beginPassage("ask") })
			add("copy", func() tea.Cmd { return tea.SetClipboard(m.book.selectedText()) })
		}
		if m.draftReturn {
			add("back to draft", m.back)
		} else if len(m.returns) > 0 {
			add("back to passage", m.back)
		}
		if len(m.book.page.Blocks) > 0 {
			add("search", func() tea.Cmd {
				m.panel, m.focus, m.field = "search", "search", m.search
				m.fieldCaret = len(m.field)
				return nil
			})
		}
		if m.book.page.NextCursor != "" {
			add("next page", func() tea.Cmd { return m.capture(m.source, m.continuation()) })
		}
		if m.source.Ref.PaneID != "" {
			add("checkout diff…", m.diffChoices)
			if slices.Contains(m.book.page.Capabilities, "conversation") {
				add("conversation", func() tea.Cmd { return m.capture(m.source, pageRequest(m.source.Ref, "conversation", nil, "")) })
			}
			add("terminal capture", func() tea.Cmd { return m.capture(m.source, pageRequest(m.source.Ref, "terminal", nil, "")) })
		}
		if m.mark != nil && m.mark.Revision > 0 && m.aside.has(m.mark.ID) {
			add("open aside", func() tea.Cmd { return m.openQuestion(*m.mark) })
		}
	case "search":
		add("find next", m.find)
		add("back to passage", m.back)
	case "draft":
		payload = "draft"
		add("edit draft", func() tea.Cmd { m.focus = "draft"; return nil })
		if chip := m.caretMark(); chip != nil {
			add("open capture", func() tea.Cmd { m.openMark(*chip, true); return nil })
			current := slices.IndexFunc(m.marks, func(a api.ReviewMark) bool { return a.ID == chip.ID && a.Revision != chip.Revision })
			if current >= 0 {
				add("replace with revised note", func() tea.Cmd { m.replaceChip(m.marks[current]); return nil })
			}
		}
		add("newline", func() tea.Cmd { m.typeText("\n"); return nil })
	case "note":
		payload = "just this"
		add("keep note", func() tea.Cmd { return m.keepMark("keep", *m.mark, m.field) })
		add("edit note", func() tea.Cmd { m.focus = "note"; return nil })
		add("newline", func() tea.Cmd { m.typeText("\n"); return nil })
		if m.mark.Revision > 0 {
			add("compare latest note", m.compareNote)
			add("delete shared mark", m.deleteMark)
		}
		add("back to passage", m.back)
	case "fold":
		if len(m.marks) > 0 {
			add("open capture", m.openSelected)
			add("insert in draft", func() tea.Cmd {
				if !m.insertMarks(m.marks...) {
					return nil
				}
				m.panel, m.focus = "draft", "draft"
				return m.inspect()
			})
		}
		add("refresh passages", m.loadCollection)
		add("deliveries", m.priorDeliveries)
		if len(m.turns) > 0 || len(m.local.Asides) > 0 {
			add("asides", m.asideChoices)
		}
	case "question":
		a = append(a, m.asideActions()...)
	}
	if payload != "" || m.panel == "fold" {
		modes, busy := m.sendModes()
		for _, mode := range modes {
			label := mode
			switch mode {
			case "insert":
				label = "insert into agent prompt"
			case "direct", "queue":
				if payload == "" {
					n := 0
					for range m.pendingMarks {
						n++
					}
					payload = passageCount(n)
				}
				if mode == "direct" {
					label = "send"
					if busy {
						label = "steer"
					}
				}
				label += " " + payload
			default:
				continue
			}
			add(label+" to "+m.dest.Name, func() tea.Cmd { return m.focusedSend(mode) })
		}
		add("destination · "+m.dest.Name, func() tea.Cmd { return m.terminals(true) })
		add("refresh controls", m.inspect)
	}
	if len(m.local.Pending) > 0 && m.panel != "fold" && m.panel != "choose" {
		add("inspect deliveries", m.priorDeliveries)
	}
	if !m.home.Ref.IsZero() {
		if m.panel != "draft" {
			add("draft", func() tea.Cmd { m.panel, m.focus = "draft", "draft"; return m.inspect() })
		}
		if m.panel != "fold" {
			add(passageCount(len(m.marks)), func() tea.Cmd { m.panel, m.focus, m.index, m.listTop = "fold", "fold", 0, 0; return m.inspect() })
		}
		if m.panel != "choose" {
			add("read from…", func() tea.Cmd { return m.terminals(false) })
		}
		if m.home.Ref.PaneID != "" {
			add("live terminal", func() tea.Cmd { return m.live(m.home.Ref) })
		}
	}
	add("close review", func() tea.Cmd { return tea.Quit })
	return a
}
func (m *reader) compareNote() tea.Cmd {
	old, base, home := *m.mark, m.base(), m.home.Ref.Machine
	return m.task(func() (reviewReply, error) {
		var latest api.ReviewMark
		err := m.client.Review(m.ctx, home, "GET", base+"/marks/"+old.ID, nil, &latest)
		return func(m *reader) tea.Cmd {
			m.choose("latest note · "+latest.Note, []reviewChoice{
				{label: "keep my text and edit against revision " + fmt.Sprint(latest.Revision), selectIt: func() tea.Cmd { m.remember(latest); m.panel, m.focus = "note", "note"; return nil }},
				{label: "use latest note", selectIt: func() tea.Cmd { return m.useMark("note", latest) }},
			})
			return nil
		}, err
	})
}
func (m *reader) deleteMark() tea.Cmd {
	mark := *m.mark
	home, path := m.home.Ref.Machine, m.base()+"/marks/"+url.PathEscape(mark.ID)
	m.choose("delete passage "+fmt.Sprint(mark.Number)+"?", []reviewChoice{
		{label: "keep passage", selectIt: func() tea.Cmd { m.panel, m.focus = "note", "note"; return nil }},
		{label: "delete shared mark", selectIt: func() tea.Cmd {
			return m.task(func() (reviewReply, error) {
				err := m.client.Review(m.ctx, home, "DELETE", path, api.ReviewExpectedRevision{ExpectedRevision: mark.Revision}, nil)
				return func(m *reader) tea.Cmd {
					m.marks = slices.DeleteFunc(m.marks, func(s api.ReviewMark) bool { return s.ID == mark.ID })
					m.panel, m.focus, m.index = "fold", "fold", 0
					m.mark = nil
					return nil
				}, err
			})
		}},
	})
	return nil
}

// Search forward from the caret before wrapping. Only a frozen window of
// this capture can extend the search; another provider capture needs Next.
func (m *reader) find() tea.Cmd {
	query := m.field
	if query == "" {
		return nil
	}
	m.search = query
	if m.selectMatch(query, m.book.caret) {
		return nil
	}
	page := m.book.page
	if page.MoreInCapture && page.NextCursor != "" {
		req := m.continuation()
		machine := m.source.Ref.Machine
		return m.task(func() (reviewReply, error) {
			var next api.ReviewPage
			err := m.client.Review(m.ctx, machine, "POST", "/v1/review-pages", req, &next)
			return func(m *reader) tea.Cmd {
				if next.OmittedBefore {
					if !m.selectMatch(query, bookPos{}) {
						m.notice = "search stopped at omitted text · next page to continue"
					}
					return nil
				}
				m.book.appendPage(next)
				return m.find()
			}, err
		})
	}
	if !m.selectMatch(query, bookPos{}) {
		m.notice = "no match in this capture"
	}
	return nil
}

func (m *reader) selectMatch(query string, from bookPos) bool {
	b := &m.book
	for i := from.block; i < len(b.page.Blocks); i++ {
		s := b.page.Blocks[i].VisibleText
		start := 0
		if i == from.block {
			start = from.offset
		}
		for start < len(s) {
			at := strings.Index(s[start:], query)
			if at < 0 {
				break
			}
			at += start
			cells := b.blockCells(i)
			if cells[at] == 0 {
				start = at + 1
				continue
			}
			end := at + len(query)
			for end < len(cells) && cells[end] == 0 {
				end++
			}
			b.anchor, b.caret = bookPos{i, at}, bookPos{i, end}
			m.mark = nil
			m.panel, m.focus, m.notice = "page", "page", ""
			m.revealCaret()
			return true
		}
	}
	return false
}
func (m *reader) chipPosition() (int, *api.ReviewMark) {
	at := m.local.Draft.Caret
	pos := 0
	var previous *api.ReviewMark
	for _, seg := range m.local.Draft.Segments {
		if at == pos && seg.Reference != nil {
			return pos, seg.Reference
		}
		n := segmentSize(seg)
		if seg.Reference != nil && at == pos+1 {
			previous = seg.Reference
		}
		pos += n
	}
	return at - 1, previous
}
func (m *reader) caretMark() *api.ReviewMark { _, chip := m.chipPosition(); return chip }
func (m *reader) replaceChip(mark api.ReviewMark) {
	pos, chip := m.chipPosition()
	if chip != nil {
		m.updateDraft(pos, pos+1, draftSegment{Reference: &mark})
	}
}
