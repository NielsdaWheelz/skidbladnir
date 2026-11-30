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

// Bound actions address comparable values. A release must still name the
// operand of the pressed control, even if its button looks identical.
type reviewOperand interface{ changedNotice() string }

func (reviewListItem) changedNotice() string { return listingChanged }

type passageSelection struct {
	reading    uint64
	start, end bookPos
	mark       api.ReviewMarkRef
}

func (passageSelection) changedNotice() string { return "selection changed, choose again" }

// A revised note replaces this occurrence of a frozen quote in the draft.
type draftQuote struct {
	position, draftRevision, replacement int
	mark                                 api.ReviewMarkRef
}

func (draftQuote) changedNotice() string { return "quote changed, choose again" }

type noteControl struct {
	mark api.ReviewMarkRef
	text string
}

func (noteControl) changedNotice() string { return "note changed, choose again" }

type readerSend struct {
	deliveryOffer
	note          noteControl
	draftRevision int
	batch         string
	panel         reviewPanel
}

func (s readerSend) changedNotice() string {
	if s.panel == notePanel {
		return s.note.changedNotice()
	}
	return "submission changed, choose again"
}

// Each editor defines its contents and caret units. They must still identify
// the same insertion point when a held button is released.
type insertionPoint[T comparable] struct {
	editor T
	caret  int
}

func (insertionPoint[T]) changedNotice() string { return "insertion point changed, choose again" }

func newline[T comparable](m *reader, editor T, caret int) readerAction {
	return readerAction{label: "newline", run: func() tea.Cmd { m.typeText("\n"); return nil }, operand: insertionPoint[T]{editor, caret}}
}

type collectionInsert struct {
	order string
	draft insertionPoint[int]
}

func (collectionInsert) changedNotice() string { return "passages or draft changed, choose again" }

type readerAction struct {
	label   string
	run     func() tea.Cmd
	operand reviewOperand
}

func (m *reader) back() tea.Cmd {
	switch {
	case m.focus.panel == choosePanel && m.chooser != nil:
		m.returnFromChooser()
	case m.focus.panel == resumePanel:
		m.sharedTurn = nil
		m.focus, m.control = questionPanel.body(), 0
	case m.draftReturn && m.focus.panel == pagePanel:
		m.focus, m.draftReturn = draftPanel.body(), false
		if n := len(m.returns); n > 0 {
			m.replaceReading(m.returns[n-1])
			m.returns = m.returns[:n-1]
			m.mark = m.book.mark
		}
	case m.focus.panel != pagePanel:
		m.focus = pagePanel.body()
	case len(m.returns) > 0:
		n := len(m.returns) - 1
		m.replaceReading(m.returns[n])
		m.returns = m.returns[:n]
		m.mark = m.book.mark
		m.focus.onActions = false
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
	if m.focus.panel == questionPanel {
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
	switch m.focus.panel {
	case notePanel:
		if m.mark == nil {
			return nil
		}
		if m.field != m.mark.Note || m.mark.Revision == 0 {
			return m.keepMark(mode, *m.mark, m.field)
		}
		return m.startSend(mode, "note", []api.ReviewMark{*m.mark})
	case draftPanel:
		return m.startSend(mode, "draft", nil)
	case foldPanel:
		return m.startSend(mode, "batch", m.pendingMarks)
	case questionPanel:
		return m.ask(m.questionRequest(mode))
	}
	return nil
}
func (m *reader) actions() []readerAction {
	var a []readerAction
	var payload string
	send := readerSend{panel: m.focus.panel}
	add := func(label string, run func() tea.Cmd) *readerAction {
		a = append(a, readerAction{label: label, run: run})
		return &a[len(a)-1]
	}
	switch m.focus.panel {
	case resumePanel:
		return []readerAction{{label: "back to aside", run: m.back}, {label: "resume saved question", run: m.resumeShared, operand: asideExchange{m.sharedTurn.AsideID, m.sharedTurn.ActionID}}}
	case choosePanel:
		if row := m.listItem(m.index); row.choice != nil {
			add("open", m.openSelected).operand = row
		}
		add("back", m.back)
	case pagePanel:
		if m.mark != nil || m.book.hasSelection() {
			start, end := m.book.sorted()
			selection := passageSelection{reading: m.readingID, start: start, end: end}
			if m.mark != nil {
				selection.mark = markRef(*m.mark)
			}
			var target reviewOperand = selection
			add("quote", func() tea.Cmd { return m.beginPassage("quote") }).operand = target
			add("note", func() tea.Cmd { return m.beginPassage("note") }).operand = target
			add("ask", func() tea.Cmd { return m.beginPassage("ask") }).operand = target
			add("copy", func() tea.Cmd { return tea.SetClipboard(m.book.selectedText()) }).operand = target
		}
		if m.draftReturn {
			add("back to draft", m.back)
		} else if len(m.returns) > 0 {
			add("back to passage", m.back)
		}
		if len(m.book.page.Blocks) > 0 {
			add("search", func() tea.Cmd {
				m.focus, m.field = searchPanel.body(), m.search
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
			add("open aside", func() tea.Cmd { return m.openQuestion(*m.mark) }).operand = asidePassage{asideExchange{m.aside.id, m.aside.action}, markRef(*m.mark)}
		}
	case searchPanel:
		add("find next", m.find)
		add("back to passage", m.back)
	case draftPanel:
		payload = "draft"
		send.draftRevision = m.local.Draft.Revision
		add("edit draft", func() tea.Cmd { m.focus.onActions = false; return nil })
		if pos, chip := m.chipPosition(); chip != nil {
			quote := draftQuote{position: pos, mark: markRef(*chip)}
			add("open capture", func() tea.Cmd { m.openMark(*chip, true); return nil }).operand = quote
			current := slices.IndexFunc(m.marks, func(a api.ReviewMark) bool { return a.ID == chip.ID && a.Revision != chip.Revision })
			if current >= 0 {
				quote.draftRevision, quote.replacement = m.local.Draft.Revision, m.marks[current].Revision
				add("replace with revised note", func() tea.Cmd {
					mark := m.marks[current]
					m.updateDraft(pos, pos+1, draftSegment{Reference: &mark})
					return nil
				}).operand = quote
			}
		}
		a = append(a, newline(m, m.local.Draft.Revision, m.local.Draft.Caret))
	case notePanel:
		payload = "just this"
		note := noteControl{mark: markRef(*m.mark), text: m.field}
		send.note = note
		var mark reviewOperand = noteControl{mark: note.mark}
		add("keep note", func() tea.Cmd { return m.keepMark("keep", *m.mark, m.field) }).operand = note
		add("edit note", func() tea.Cmd { m.focus.onActions = false; return nil }).operand = mark
		a = append(a, newline(m, note, m.fieldCaret))
		if m.mark.Revision > 0 {
			add("compare latest note", m.compareNote).operand = mark
			add("delete shared mark", m.deleteMark).operand = mark
		}
		add("back to passage", m.back)
	case foldPanel:
		send.batch = m.pendingOrder
		if len(m.marks) > 0 {
			add("open capture", m.openSelected).operand = m.listItem(m.index)
			add("insert in draft", func() tea.Cmd {
				if !m.insertMarks(m.marks...) {
					return nil
				}
				m.focus = draftPanel.body()
				return m.inspect()
			}).operand = collectionInsert{m.markOrder, insertionPoint[int]{m.local.Draft.Revision, m.local.Draft.Caret}}
		}
		add("refresh passages", m.loadCollection)
		add("deliveries", m.priorDeliveries)
		if len(m.turns) > 0 || len(m.local.Asides) > 0 {
			add("asides", m.asideChoices)
		}
	case questionPanel:
		a = append(a, m.asideActions()...)
	}
	if payload != "" || m.focus.panel == foldPanel {
		modes, busy := m.sendModes()
		for _, mode := range modes {
			label := mode
			switch mode {
			case "insert":
				label = "insert into agent prompt"
			case "direct", "queue":
				if payload == "" {
					payload = passageCount(len(m.pendingMarks))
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
			send.deliveryOffer = m.deliveryOffer(mode)
			add(label+" to "+m.dest.Name, func() tea.Cmd { return m.focusedSend(mode) }).operand = send
		}
		add("destination · "+m.dest.Name, func() tea.Cmd { return m.terminals(true) })
		add("refresh controls", m.inspect)
	}
	if len(m.local.Pending) > 0 && m.focus.panel != foldPanel && m.focus.panel != choosePanel {
		add("inspect deliveries", m.priorDeliveries)
	}
	if !m.home.Ref.IsZero() {
		if m.focus.panel != draftPanel {
			add("draft", func() tea.Cmd { m.focus = draftPanel.body(); return m.inspect() })
		}
		if m.focus.panel != foldPanel {
			add(passageCount(len(m.marks)), func() tea.Cmd { m.focus, m.index, m.listTop = foldPanel.body(), 0, 0; return m.inspect() })
		}
		if m.focus.panel != choosePanel {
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
				{label: "keep my text and edit against revision " + fmt.Sprint(latest.Revision), selectIt: func() tea.Cmd { m.remember(latest); m.focus = notePanel.body(); return nil }},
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
		{label: "keep passage", selectIt: func() tea.Cmd { m.focus = notePanel.body(); return nil }},
		{label: "delete shared mark", selectIt: func() tea.Cmd {
			return m.task(func() (reviewReply, error) {
				err := m.client.Review(m.ctx, home, "DELETE", path, api.ReviewExpectedRevision{ExpectedRevision: mark.Revision}, nil)
				return func(m *reader) tea.Cmd {
					m.setMarks(slices.DeleteFunc(m.marks, func(s api.ReviewMark) bool { return s.ID == mark.ID }), m.states)
					m.focus, m.index = foldPanel.body(), 0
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
			m.focus, m.notice = pagePanel.body(), ""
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
