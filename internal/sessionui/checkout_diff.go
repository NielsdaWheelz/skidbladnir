package sessionui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/charmbracelet/x/ansi"
)

type popupPhase uint8

const (
	popupNone popupPhase = iota
	popupFetching
	popupShown // the browser has dispatched display-popup
)

type diffFetched struct {
	operation statusOperation
	data      []byte
}

type diffClosed struct {
	operation statusOperation
	err       error
}

type diffOpening struct {
	Ref      fleetclient.Reference
	Request  api.ReviewPageRequest
	Page     api.ReviewPage
	StateDir string
}

func pageRequest(ref fleetclient.Reference, kind string, file *api.ReviewFile, cursor string) api.ReviewPageRequest {
	return api.ReviewPageRequest{Target: ref.Target(), Kind: kind, File: file, Cursor: cursor}
}

func (m *model) openCheckoutReader(ref fleetclient.Reference, folder, section, oid string) tea.Cmd {
	req := pageRequest(ref, "checkout", nil, "")
	req.Worktree, req.Checkout = folder, &api.ReviewCheckout{Section: section, OID: oid}
	return m.openDiff(ref, req)
}

func (m *model) openDiff(ref fleetclient.Reference, req api.ReviewPageRequest) tea.Cmd {
	if p := m.chat(); p != nil {
		report := m.side.report
		if p.ref != ref || report == nil || report.shown != m.shown() || report.Folder != req.Worktree ||
			p.latest.Target == nil || !p.workScope(*p.latest.Target, p.latest.Epoch) || p.latest.WorkspaceCWD == "" {
			m.fail(listingChanged)
			return nil
		}
		p.diff = &checkoutDiff{owner: p, ground: p.ground, ctx: p.ctx, client: p.client, ref: ref, request: req,
			width: m.rail.state.Columns, height: m.rail.state.Rows, workspace: p.latest.WorkspaceCWD,
			scope: &checkoutDiffScope{target: *p.latest.Target, epoch: p.latest.Epoch}}
		return p.diff.fetch("")
	}
	if m.side.popup != popupNone {
		return nil
	}
	m.side.popup = popupFetching
	ctx, client, operation := m.ctx, m.client, m.status.operation
	return func() tea.Msg {
		var page api.ReviewPage
		if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", req, &page); err != nil {
			return diffClosed{operation, err}
		}
		data, err := json.Marshal(diffOpening{ref, req, page, client.StateDirectory()})
		if err != nil {
			return diffClosed{operation, err}
		}
		return diffFetched{operation, data}
	}
}

func reviewError(err error) string {
	if _, small := errors.AsType[compositor.ErrStageSmall](err); small {
		return "enlarge to show changes"
	}
	failure, ok := errors.AsType[*fleetclient.Failure](err)
	if !ok {
		return err.Error()
	}
	if failure.Message != "" {
		return failure.Message
	}
	if failure.Dispatch == "unknown" {
		return "request outcome unknown"
	}
	switch failure.Code {
	case "unavailable", "machine_unknown":
		return "machine unavailable"
	case "inventory_incomplete":
		return "session list incomplete"
	case "input_limit":
		return "request too large"
	case "output_limit":
		return "response too large"
	case "protocol_error":
		return "could not read the host’s response"
	}
	return strings.ReplaceAll(failure.Code, "_", " ")
}

// Checkout requests carry a worktree and ref, not a chat epoch. Keep the
// writer that opened a sidebar diff separate from its wire request.
type checkoutDiffScope struct {
	target api.ReviewTarget
	epoch  string
}

type checkoutDiff struct {
	ground     *ground
	basePicker *diffBasePicker
	basePref   string

	quote      *codeQuote
	quoteHits  []fieldHit
	quoteOffer string             // composer the host can add lines to: "draft", "note" or none
	marks      []codeMark         // notes of captured or saved quotes shown beneath their lines
	saved      *api.ReviewComment // this reader shows a chip's saved copy, not a source
	cursor     string             // cursor of the request that produced the book's first page
	codeRows   map[int][]int      // per block, first bytes of its whole source lines
	rowsY      []int              // screen offset of each painted text row

	scope           *checkoutDiffScope
	visualCancel    context.CancelFunc
	visualOperation statusOperation
	workspace       string
	editPath        int
	parent          *checkoutDiff
	ctx             context.Context
	client          *fleetclient.Client
	ref             fleetclient.Reference
	request         api.ReviewPageRequest
	book            reading
	rows            bookRows
	width, height   int
	loading, drag   bool
	copyButton      bool
	copied          string
	owner           *passageView
	status          windowStatus
	loadError       string
	readOperation   statusOperation
}

type checkoutMore struct {
	operation statusOperation
	base      string
	cursor    string
	first     bool
	view      *checkoutDiff
	page      api.ReviewPage
	err       error
}

func RunCheckoutDiff(ctx context.Context, input, output *os.File) error {
	data, err := os.ReadFile(os.Getenv("SKID_CHECKOUT_DIFF"))
	if err != nil {
		return err
	}
	var opening diffOpening
	if err := json.Unmarshal(data, &opening); err != nil {
		return err
	}
	client, err := fleetclient.Open(opening.StateDir)
	if err != nil {
		return err
	}
	ground := terminalGround(output)
	model := &checkoutDiff{ground: &ground, ctx: ctx, client: client, ref: opening.Ref, request: opening.Request, book: capturedPage(opening.Page)}
	_, err = tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(output)).Run()
	return err
}

func (m *checkoutDiff) Init() tea.Cmd {
	m.status.updateClock(nil, time.Now())
	return m.ground.probe()
}

func (m *checkoutDiff) fetch(cursor string) tea.Cmd {
	return m.fetchBase(m.request.DiffBase, cursor)
}

func (m *checkoutDiff) fetchBase(base, cursor string) tea.Cmd {
	m.loading = true
	m.loadError = ""
	var operation statusOperation
	if cursor == "" {
		operation = m.windowStatus().begin()
	}
	m.readOperation = operation
	request := m.request
	request.Cursor, request.DiffBase = cursor, base
	if request.Kind == "edits" {
		request.Latest = cursor == ""
	}
	return func() tea.Msg {
		page, err := m.read(request)
		return checkoutMore{operation: operation, view: m, page: page, err: err, base: base, cursor: cursor, first: cursor == ""}
	}
}

// read asks the source for one page, under the conversation's frozen scope when the request names one.
func (m *checkoutDiff) read(request api.ReviewPageRequest) (api.ReviewPage, error) {
	if request.Epoch != "" {
		return m.client.ReviewDiff(m.ctx, m.ref, request)
	}
	var page api.ReviewPage
	err := m.client.Review(m.ctx, m.ref.Machine, http.MethodPost, "/v1/review-pages", request, &page)
	if err == nil && m.scope != nil && page.Session != m.ref.SessionRef() {
		return api.ReviewPage{}, fleetclient.Failed("ReviewStale", "not_sent").Error
	}
	return page, err
}

func (m *checkoutDiff) Update(message tea.Msg) (view tea.Model, next tea.Cmd) {
	if m.owner == nil {
		defer func() { m.status.record(m.noticeFrame(), false) }()
		if m.status.updateClock(message, time.Now()) {
			return m, m.status.wake(m.statusForeground())
		}
		defer func() { next = tea.Batch(next, m.status.wake(m.statusForeground())) }()
		if k, ok := message.(tea.KeyPressMsg); ok && (k.String() == "f2" || m.status.inspection != nil) {
			if consumed, _ := m.status.inspectKey(k, m.noticeFrame()); consumed {
				return m, nil
			}
		}
		if m.status.inspection != nil {
			switch message.(type) {
			case tea.MouseMsg, tea.PasteMsg:
				return m, nil
			}
		}
	}
	if handled, cmd := m.ground.observe(m.ctx, message); handled || cmd != nil {
		return m, cmd
	}
	if picker := m.basePicker; picker != nil {
		switch input := message.(type) {
		case tea.KeyPressMsg:
			return m, picker.key(m, input)
		case tea.PasteMsg:
			if !m.loading && picker.query.paste(input.Content) {
				picker.at = 0
			}
			return m, nil
		case tea.MouseMsg:
			click, ok := input.(tea.MouseClickMsg)
			if ok && click.Button == tea.MouseLeft && !m.loading && click.Y >= 2 && click.Y < m.height-2 {
				matches := picker.matches()
				at := max(0, picker.at-m.height+5) + click.Y - 2
				if at < len(matches) {
					return m, m.fetchBase(matches[at], "")
				}
			}
			return m, nil
		}
	}
	if m.quote != nil {
		switch msg := message.(type) {
		case tea.KeyPressMsg:
			return m, m.quoteKey(msg)
		case tea.PasteMsg:
			if q := m.quote; q.noting && q.sent == nil {
				if q.note.paste(msg.Content) && m.owner != nil {
					m.owner.browser.selectField(nil)
				}
				m.reveal()
			}
			return m, nil
		case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
			m.quotePointer(msg.(tea.MouseMsg))
			return m, nil
		}
	}
	step := 0
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height, m.drag, m.copyButton = msg.Width, msg.Height, false, false
	case filePreviewClosed:
		if msg.view == m && msg.operation == m.visualOperation {
			m.visualCancel = nil

			if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
				m.windowStatus().finish(msg.operation, statusFailure{reviewError(msg.err)})
			} else {
				m.windowStatus().finish(msg.operation, nil)
			}
		}
		return m, nil
	case checkoutMore:
		if msg.view != m {
			return m, nil
		}
		m.loading = false
		m.windowStatus().finish(msg.operation, nil)
		if msg.err != nil {
			m.loadError = reviewError(msg.err)
			return m, nil
		}
		if msg.base == "list" {
			m.basePicker = &diffBasePicker{refs: append([]string{"", "automatic"}, msg.page.DiffRefs...), query: readerQuery("", 0)}
			m.basePicker.at = max(0, slices.Index(m.basePicker.refs, m.request.DiffBase))

			return m, nil
		}
		m.codeRows = nil
		if m.request.Kind == "edits" || msg.first {
			m.basePicker = nil
			m.copied, m.drag = "", false
			if msg.base != m.request.DiffBase {
				m.request.DiffBase = msg.base
				if m.basePref != "" && privatefile.WriteFile(m.basePref, []byte(msg.base)) != nil {
					m.windowStatus().fail("could not remember this comparison")
				}
			}
			m.book, m.cursor = capturedPage(msg.page), msg.cursor
			m.requote()
			return m, nil
		}
		top, anchor, caret := m.book.top, m.book.anchor, m.book.caret
		m.book.page.Blocks = append(m.book.page.Blocks, msg.page.Blocks...)
		m.book.page.NewerCursor, m.book.page.ClippedAfter = msg.page.NewerCursor, msg.page.ClippedAfter
		if msg.page.CodeRevision != m.book.page.CodeRevision {
			m.book.page.CodeRevision = "" // pages of two revisions cannot anchor a quote
		}
		m.book = capturedPage(m.book.page)
		m.book.top, m.book.anchor, m.book.caret = top, anchor, caret

	case passageClipboardResult:
		if m.owner == nil {
			m.status.completeClipboard(msg)
		}
	case tea.KeyPressMsg:
		switch msg.String() {
		case "b":
			if m.request.Kind == "workspace-diff" && !m.loading &&
				(slices.Contains(m.book.page.Capabilities, api.ReviewDiffBaseCapability) || m.request.DiffBase != "" && m.loadError != "") {
				return m, m.fetchBase("list", "")
			}
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "tab":
			if m.request.Kind == "edits" && len(m.book.page.Blocks) > 0 {
				if n := len(m.book.page.Blocks[m.book.top.block].EditFiles); n > 1 {
					m.editPath = (m.editPath + 1) % n
				}
			}
		case "up":
			step = -1
		case "down":
			step = 1
		case "pgup":
			step = -max(1, m.height-4)
		case "pgdown":
			step = max(1, m.height-4)
		case "[", "]":
			if m.request.Kind == "workspace-diff" && len(m.book.page.Blocks) > 0 {
				at := m.book.top.block - 1
				if msg.String() == "]" {
					at = m.book.top.block + 1
				}
				if at >= 0 && at < len(m.book.page.Blocks) {
					m.book.top = bookPos{block: at}
				}
				if at >= len(m.book.page.Blocks) && !m.loading && m.book.page.NewerCursor != "" {
					return m, m.fetch(m.book.page.NewerCursor)
				}
			} else if m.request.Kind == "edits" && !m.loading {
				cursor := m.book.page.OlderCursor
				if msg.String() == "]" {
					cursor = m.book.page.NewerCursor
				}
				if cursor != "" {
					return m, m.fetch(cursor)
				}
			}
		}
	case tea.MouseWheelMsg:
		if msg.Button == tea.MouseWheelUp {
			step = -3
		} else if msg.Button == tea.MouseWheelDown {
			step = 3
		}
	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return m, nil
		}
		if m.copyButton && m.copied != "" && msg.Y == m.height-1 && msg.X >= 1 && msg.X < 5 {
			return m, m.windowStatus().copy(m.ctx, m.copied, "diff")
		}
		if row, exact := m.rowAt(msg.Y); exact {
			m.drag = true
			m.copied = ""
			m.book.anchor = m.book.atX(row, max(0, msg.X-1))
			m.book.caret = m.book.anchor
		}
	case tea.MouseMotionMsg:
		if m.drag && len(m.rows) != 0 {
			row, _ := m.rowAt(msg.Y)
			m.book.caret = m.book.atX(row, max(0, msg.X-1))
		}
	case tea.MouseReleaseMsg:
		if m.drag {
			m.drag = false
			m.copied = m.book.selectedText()
		}
	}
	if step != 0 {
		m.editPath = 0
	}
	if step == 0 || len(m.book.page.Blocks) == 0 || m.drag {
		return m, nil
	}
	window := m.book.window(max(1, m.width-2), m.book.top, max(1, m.height))
	at := window.rowOf(m.book.top)
	if m.request.Kind != "edits" && at+step >= len(window)-1 && !m.loading && m.book.page.NewerCursor != "" {
		return m, m.fetch(m.book.page.NewerCursor)
	}
	m.book.top = window[max(0, min(len(window)-1, at+step))].pos()
	return m, nil
}

func (m *checkoutDiff) fileHeading() string {
	heading := " " + m.ground.renderLine(line{{text: "current working copy", bold: true}})
	if m.book.page.FilePreview != nil && visualDesktopAvailable() {
		heading += "  ·  " + m.ground.renderLine(line{{text: "v", bold: true}}) + " preview on this device"
	}
	return heading
}

func (m *checkoutDiff) View() tea.View {
	return m.render(false, m.noticeFrame())
}

func (m *checkoutDiff) noticeFrame() statusPresentation {
	return m.status.frame(m.statusForeground(), m.statusConditions(), m.width, m.width, max(0, m.height-2))
}

func (m *checkoutDiff) windowStatus() *windowStatus {
	if m.owner != nil {
		return &m.owner.browser.status
	}
	return &m.status
}

func (m *checkoutDiff) statusForeground() statusForeground {
	if m.loading && m.readOperation == m.windowStatus().operation {
		return statusWorking{"reading diff…"}
	}
	if m.visualCancel != nil && m.visualOperation == m.windowStatus().operation {
		return statusWorking{"opening preview on this device…"}
	}
	if m.quote != nil && m.quote.sent != nil {
		return statusWorking{"verifying lines…"}
	}
	return nil
}

func (m *checkoutDiff) statusConditions() []statusCondition {
	var issue string
	switch {
	case m.loadError != "":
		issue = m.loadError
	case len(m.book.page.Gaps) != 0:
		issue = "partial output · " + strings.Join(m.book.page.Gaps, ", ")
	case m.book.page.OmittedBefore:
		issue = "earlier output unavailable"
	case m.book.page.ClippedAfter && m.request.Kind == "workspace-file":
		issue = "partial source preview"
	}
	if issue == "" {
		return nil
	}
	return []statusCondition{statusIssue{"checkout", m.ref.Machine, m.request.Kind, m.ref.Encode(), issue}}
}

func (m *checkoutDiff) render(editor bool, shown statusPresentation) tea.View {
	m.copyButton = false
	m.quoteHits = nil
	if m.height < 2 || m.width <= 0 {
		return tea.NewView("")
	}
	if m.width < 5 || m.height < 5 {
		return m.frame(make([]string, m.height), shown)
	}
	lines := make([]string, m.height)
	lines[0] = " " + displaytext.SingleLine(m.book.page.TabLabel) + " · git diff"
	if m.request.Kind == "workspace-diff" {
		lines[0] = " checkout changes · esc back"
		if picker := m.basePicker; picker != nil {
			hits := picker.paint(m, lines)
			view := m.frame(lines, shown)
			if m.windowStatus().inspection == nil {
				view.Cursor = m.ground.fieldCaret(hits)
				view.OnMouse = func(message tea.MouseMsg) tea.Cmd { return picker.pointer(m, message, hits) }
			}
			return view
		}
		if slices.Contains(m.book.page.Capabilities, api.ReviewDiffBaseCapability) || m.request.DiffBase != "" {
			base := diffBaseLabel(m.request.DiffBase)
			if m.request.DiffBase == "automatic" {
				base += " · HEAD"
				if m.book.page.DiffBase != "" {
					base = "automatic · " + diffBaseLabel(m.book.page.DiffBase)
				}
			}
			lines[0] = " checkout changes · " + displaytext.SingleLine(base) + " · b compare against · esc back"
		}
		lines[1] = " " + displaytext.SingleLine(m.request.WorkspaceCWD)
		if len(m.book.page.Blocks) > 0 {
			at := m.book.top.block
			source := m.book.page.Blocks[at].Source
			file := source.NewPath
			if file == "" {
				file = source.OldPath
			}
			if file != "" {
				lines[1] = " " + m.ground.renderLine(line{{text: fmt.Sprintf("%d/%d  %s", at+1, len(m.book.page.Blocks), displaytext.SingleLine(file)), bold: true}}) + "  ·  " + displaytext.SingleLine(m.request.WorkspaceCWD)
			}
		}
	} else if m.request.Kind == "workspace-file" {
		lines[0] = " file · " + displaytext.SingleLine(m.request.File.Path) + " · esc back"
		lines[1] = m.fileHeading()
	} else if m.request.Kind == "edits" {
		lines[0] = " native edits · [ older · ] newer · esc back"
		scope := "all turns"
		if m.request.WorkID != "" {
			scope = "work " + m.request.WorkID
		}
		if m.request.Turn != "" {
			scope += " · turn " + m.request.Turn
		}
		lines[1] = " " + displaytext.SingleLine(scope)
		if len(m.book.page.Gaps) > 0 || m.book.page.OmittedBefore {
			lines[1] += "  ·  earlier agent edits may be missing"
		}
	} else if chip := m.saved; chip != nil {
		lines[0] = " saved lines · " + displaytext.SingleLine(chip.Label()) + " · esc back"
		lines[1] = " " + m.ground.renderLine(line{{text: "saved copy", bold: true}}) + " · revision " +
			ansi.Truncate(displaytext.SingleLine(chip.Revision), 12, "") + " · the current file may differ"
	}

	if len(m.book.page.Blocks) == 0 && !m.loading && m.loadError == "" {
		switch m.request.Kind {
		case "workspace-diff":
			lines[2] = " no checkout changes"
		case "edits":
			lines[2] = " no retained edits in this window"
		}
	}
	lo, hi := m.book.sorted()

	m.rows, m.rowsY = nil, nil
	for y, shown := range m.screen() {
		if shown.inserted {
			if shown.editor != nil {
				m.quoteHits = shown.editor.fieldHits(m.quoteHits, 0, y+2)
				lines[y+2] = m.ground.renderLine(shown.editor)
			} else {
				lines[y+2] = shown.text
			}
			continue
		}
		row := shown.span
		m.rows, m.rowsY = append(m.rows, row), append(m.rowsY, y)
		var body strings.Builder
		column := 0
		cells := m.book.blockCells(row.block)
		text := m.book.page.Blocks[row.block].VisibleText
		for start := row.start; start < row.end; {
			end := cells.next(start)
			shown, width := displayCell(text[start:end], cells[start], column)
			pos := bookPos{row.block, start}
			if (m.drag || m.copied != "") && comparePos(lo, pos) <= 0 && comparePos(pos, hi) < 0 {
				shown = m.ground.renderLine(line{{text: shown, inverse: true}})
			}
			body.WriteString(shown)
			column += width
			start = end
		}
		drawn := body.String()
		if m.request.Kind != "workspace-file" && (m.saved == nil || m.saved.Start.Side != "file") && !m.drag && m.copied == "" {
			start := strings.LastIndexByte(text[:row.start], '\n') + 1
			logical := text[start:]
			switch {
			case strings.HasPrefix(logical, "@@"):
				drawn = m.ground.renderLine(line{{text: drawn, role: frostRole}})
			case strings.HasPrefix(logical, "diff --git "), strings.HasPrefix(logical, "index "), strings.HasPrefix(logical, "new file mode "), strings.HasPrefix(logical, "deleted file mode "), strings.HasPrefix(logical, "+++ "), strings.HasPrefix(logical, "--- "):
				drawn = m.ground.renderLine(line{{text: drawn, role: faintRole}})
			case strings.HasPrefix(logical, "+"):
				drawn = m.ground.renderLine(line{{text: drawn, role: mossRole}}.filled(m.ground.add, m.width-1))
			case strings.HasPrefix(logical, "-"):
				drawn = m.ground.renderLine(line{{text: drawn, role: emberRole}}.filled(m.ground.del, m.width-1))
			}
		}
		lines[y+2] = m.gutter(row) + drawn
	}

	switch {
	case m.quote != nil:
		lines[m.height-1] = " " + m.quoteFooter()
	case m.copied != "" && statusHintRoom(m.width, shown.issueCount) >= len(" copy"):
		m.copyButton = true
		lines[m.height-1] = " " + m.ground.renderLine(line{{text: "copy", under: ansi.UnderlineSingle}})
		if m.quoteOffer != "" && m.canQuote() {
			lines[m.height-1] += "  ·  a add these lines to " + m.quoteOffer
		}
	}
	if lines[m.height-1] == "" && (m.workspace != "" || m.quoteOffer != "" || m.saved != nil) {
		var hints []string
		switch {
		case m.saved != nil && m.saved.Source.Code != nil:
			hints = append(hints, "enter current lines")
		case m.quoteOffer != "" && m.canQuote():
			hints = append(hints, "a add lines to "+m.quoteOffer)
		}
		if len(m.book.page.Blocks) > 1 && m.request.Kind == "workspace-diff" {
			hints = append(hints, "[ prev · ] next file")
		}
		if m.request.Kind == "edits" && len(m.book.page.Blocks) > 0 && len(m.book.page.Blocks[m.book.top.block].EditFiles) > 1 {
			hints = append(hints, "tab next file")
		}
		if source, ok := m.selectedFile(); ok {
			if m.request.Kind != "workspace-file" && m.inWorkspace(source) {
				hints = append(hints, "enter view "+displaytext.SingleLine(source.NewPath))
			}
			if editor && m.inWorkspace(source) {
				if m.request.Kind == "edits" {
					hints = append(hints, "o open working file in host editor")
				} else {
					hints = append(hints, "o open in editor on host")
				}
			}
		}
		if editor {
			hints = append(hints, "O open folder")
		}
		lines[m.height-1] = " " + strings.Join(hints, "  ·  ")
	}
	if strings.TrimSpace(lines[m.height-1]) == "" {
		lines[m.height-1] = " ↑↓ scroll · esc back"
	}
	view := m.frame(lines, shown)
	if m.windowStatus().inspection == nil {
		view.Cursor = m.ground.fieldCaret(m.quoteHits)
	}
	return view
}

func (m *checkoutDiff) frame(lines []string, shown statusPresentation) tea.View {
	last := lines[len(lines)-1]
	count := shown.issueCount
	hints := statusHints(line{{text: ansi.Truncate(last, statusHintRoom(m.width, count), "…")}}, count, m.width)
	if m.windowStatus().inspection != nil {
		m.copyButton = false
		clear(lines)
		for i, row := range shown.inspector {
			lines[i] = m.ground.renderLine(row)
		}
		hints = shown.inspectionHints
	}
	lines[len(lines)-1] = m.ground.renderLine(hints)
	lines[len(lines)-2] = m.ground.renderLine(shown.row)
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width, "")
	}
	view := tea.NewView(strings.Join(lines, "\n"))
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	return view
}

func viewerClipboard() string {
	if receiver := os.Getenv("SKID_VIEWER_CLIPBOARD"); receiver != "" {
		return receiver
	}
	return compositor.ViewerClipboard()
}

func viewerCopy(ctx context.Context, text string, operation statusOperation, subject string) tea.Cmd {
	switch viewerClipboard() {
	case "osc52":
		return terminalClipboard(text, operation, subject)
	case "pasteboard":
		return func() tea.Msg {
			command := exec.CommandContext(ctx, "/usr/bin/pbcopy")
			command.Stdin = strings.NewReader(text)
			return passageClipboardResult{statusOperation: operation, subject: subject, err: command.Run()}
		}
	default:
		return nil
	}
}
