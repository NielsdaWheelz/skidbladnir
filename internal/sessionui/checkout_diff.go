package sessionui

import (
	"context"
	"encoding/json"
	"errors"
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
	operation  statusOperation
	base       string
	cursor     string
	first      bool
	view       *checkoutDiff
	page       api.ReviewPage
	err        error
	comparison *diffComparison
}

func (m *checkoutDiff) bodyBounds() (start, end int) {
	if m.owner == nil {
		return 2, m.height - 2
	}
	return pageBody, m.height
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
	var comparison *diffComparison
	if base == "list" && m.owner != nil {
		p := m.owner
		comparison = &diffComparison{readerQuestion{p, p.tenantKey(), p.latest.Epoch, p.focus, p.activeOverlay()}, m.readStamp()}
	}
	if request.Kind == "edits" {
		request.Latest = cursor == ""
	}
	return func() tea.Msg {
		page, err := m.read(request)
		return checkoutMore{operation: operation, view: m, page: page, err: err, base: base, cursor: cursor, first: cursor == "", comparison: comparison}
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
			first, end := m.bodyBounds()
			if ok && click.Button == tea.MouseLeft && !m.loading && click.Y >= first && click.Y < end {
				matches := picker.matches()
				at := max(0, picker.at-(end-first)+1) + click.Y - first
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
		if msg.view != m || msg.operation != m.readOperation {
			return m, nil
		}
		m.loading = false
		m.windowStatus().finish(msg.operation, nil)
		if msg.err != nil {
			m.loadError = reviewError(msg.err)
			return m, nil
		}
		if m.owner != nil && m.request.Kind == "workspace-diff" &&
			(msg.page.WorkspaceCWD != m.workspace || msg.base != "list" && !comparisonLoaded(msg.base, msg.page.DiffBase)) {
			m.loadError = "the source did not confirm this comparison"
			return m, nil
		}
		if msg.base == "list" {
			if m.owner != nil {
				m.askBase(msg.comparison, msg.page.DiffRefs)
				return m, nil
			}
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
			book := capturedPage(msg.page)
			if m.owner != nil && m.request.Kind == "workspace-diff" && len(m.book.page.Blocks) != 0 {
				old := m.book.page.Blocks[m.book.top.block].Source
				if i := slices.IndexFunc(book.page.Blocks, func(b api.ReviewBlock) bool {
					s := b.Source
					return s.Worktree == old.Worktree && s.NewPath == old.NewPath && s.OldPath == old.OldPath
				}); i >= 0 {
					book.top, book.anchor, book.caret = bookPos{block: i}, bookPos{block: i}, bookPos{block: i}
				}
			}
			m.book, m.cursor = book, msg.cursor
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
			start, end := m.bodyBounds()
			step = -max(1, end-start)
		case "pgdown":
			start, end := m.bodyBounds()
			step = max(1, end-start)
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
		if m.owner == nil && m.copyButton && m.copied != "" && msg.Y == m.height-1 && msg.X >= 1 && msg.X < 5 {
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

func (m *checkoutDiff) View() tea.View {
	if m.height < 2 || m.width <= 0 {
		return tea.NewView("")
	}
	shown := m.noticeFrame()
	room := statusHintRoom(m.width, shown.issueCount)
	paint := m.paint(false, room)
	rows := append(paint.rows, "", "")
	last := len(rows) - 1
	hints := statusHints(m.keyLine(paint.hints, room), shown.issueCount, m.width)
	if m.windowStatus().inspection != nil {
		m.copyButton = false
		clear(rows)
		for i, row := range shown.inspector {
			rows[i] = m.ground.renderLine(row)
		}
		hints = shown.inspectionHints
		paint.caret, paint.pointer = nil, nil
	}
	rows[last], rows[last-1] = m.ground.renderLine(hints), m.ground.renderLine(shown.row)
	view := tea.NewView(strings.Join(rows, "\n"))
	view.AltScreen, view.MouseMode = true, tea.MouseModeCellMotion
	view.Cursor, view.OnMouse = paint.caret, paint.pointer
	return view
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

type paintedCheckout struct {
	stagePaint
	hints string
}

func (m *checkoutDiff) paint(editor bool, hintRoom int) paintedCheckout {
	m.copyButton = false
	start, end := m.bodyBounds()
	paint := paintedCheckout{stagePaint: stagePaint{rows: make([]string, max(0, end))}}
	if m.width < 5 || start >= end {
		return paint
	}
	lines := paint.rows
	title, detail := displaytext.SingleLine(m.book.page.TabLabel)+" · git diff", ""
	if m.request.Kind == "workspace-diff" {
		title = "checkout changes"
		if picker := m.basePicker; picker != nil {
			hits := picker.paint(m, lines)
			paint.hints = " enter select · esc back"
			paint.caret = m.ground.fieldCaret(hits)
			paint.pointer = func(message tea.MouseMsg) tea.Cmd { return picker.pointer(m, message, hits) }
			return paint.clipped(m.width)
		}
		if slices.Contains(m.book.page.Capabilities, api.ReviewDiffBaseCapability) || m.request.DiffBase != "" {
			base := diffBaseLabel(m.request.DiffBase)
			if m.request.DiffBase == "automatic" {
				base += " · HEAD"
				if m.book.page.DiffBase != "" {
					base = "automatic · " + diffBaseLabel(m.book.page.DiffBase)
				}
			}
			title += " · " + displaytext.SingleLine(base)
		}
		detail = " " + displaytext.SingleLine(m.request.WorkspaceCWD)
		if len(m.book.page.Blocks) > 0 {
			at := m.book.top.block
			source := m.book.page.Blocks[at].Source
			file := source.NewPath
			if file == "" {
				file = source.OldPath
			}
			if file != "" {
				detail = " " + displaytext.SingleLine(file) + "  · " + detail
			}
		}
	} else if m.request.Kind == "workspace-file" {
		title = "file · " + displaytext.SingleLine(m.request.File.Path)
		detail = " current working copy"
	} else if m.request.Kind == "edits" {
		title = "native edits"
		scope := "all turns"
		if m.request.WorkID != "" {
			scope = "work " + m.request.WorkID
		}
		if m.request.Turn != "" {
			scope += " · turn " + m.request.Turn
		}
		detail = " " + displaytext.SingleLine(scope)
		if len(m.book.page.Gaps) > 0 || m.book.page.OmittedBefore {
			detail += "  ·  earlier agent edits may be missing"
		}
	} else if chip := m.saved; chip != nil {
		title = "saved lines · " + displaytext.SingleLine(chip.Label())
		detail = " saved copy · revision " +
			ansi.Truncate(displaytext.SingleLine(chip.Revision), 12, "") + " · the current file may differ"
	}
	lines[start-1] = detail
	if m.owner == nil {
		lines[0] = " " + title
	} else {
		lines[pageTitle] = m.ground.renderLine(pageHeading(title, m.book.top.block, len(m.book.page.Blocks), m.width))
	}

	if len(m.book.page.Blocks) == 0 && !m.loading && m.loadError == "" {
		switch m.request.Kind {
		case "workspace-diff":
			lines[start] = " no checkout changes"
		case "edits":
			lines[start] = " no retained edits in this window"
		}
	}
	lo, hi := m.book.sorted()

	m.rows, m.rowsY = nil, nil
	for y, shown := range m.screen() {
		if shown.inserted {
			lines[y+start] = shown.text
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
		lines[y+start] = m.gutter(row) + drawn
	}

	switch {
	case m.quote != nil:
		paint.hints = " " + m.quoteFooter()
	case m.copied != "" && hintRoom >= len(" copy"):
		m.copyButton = true
		paint.hints = " copy"
		if m.quoteOffer != "" && m.canQuote() {
			paint.hints += "  ·  a add these lines to " + m.quoteOffer
		}
	}
	if paint.hints == "" && (m.workspace != "" || m.quoteOffer != "" || m.saved != nil) {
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
		paint.hints = " " + strings.Join(hints, "  ·  ")
	}
	if m.owner != nil && m.quote == nil {
		hints := []string{"esc back", "↑↓ scroll"}
		if m.request.Kind == "workspace-diff" && (slices.Contains(m.book.page.Capabilities, api.ReviewDiffBaseCapability) || m.request.DiffBase != "") {
			hints = append(hints, "b compare")
		}
		if m.request.Kind == "workspace-file" && m.book.page.FilePreview != nil && visualDesktopAvailable() {
			hints = append(hints, "v preview")
		}
		if m.request.Kind == "edits" {
			hints = append(hints, "[ older · ] newer")
		}
		if text := strings.TrimSpace(paint.hints); text != "" {
			if m.copyButton {
				hints = append([]string{text}, hints...)
			} else {
				hints = append(hints, text)
			}
		}
		paint.hints = " " + strings.Join(hints, "  ·  ")
	} else if strings.TrimSpace(paint.hints) == "" {
		paint.hints = " ↑↓ scroll · esc back"
	}
	return paint.clipped(m.width)
}

func (paint paintedCheckout) clipped(width int) paintedCheckout {
	for i, row := range paint.rows {
		paint.rows[i] = ansi.Truncate(row, width, "")
	}
	return paint
}

func (m *checkoutDiff) stagePointer(pointer func(tea.MouseMsg) tea.Cmd) func(tea.MouseMsg) tea.Cmd {
	top, blocks := m.book.top, m.book.page.Blocks
	base, quote := m.basePicker, m.quote
	submitted := quote != nil && quote.sent != nil
	var query string
	var choice int
	if base != nil {
		query, choice = base.query.text(), base.at
	}
	return func(input tea.MouseMsg) tea.Cmd {
		current := m.book.page.Blocks
		if top != m.book.top || len(blocks) != len(current) || len(blocks) != 0 && &blocks[0] != &current[0] ||
			base != m.basePicker || quote != m.quote || base != nil && (base.at != choice || base.query.text() != query) ||
			quote != nil && (quote.sent != nil) != submitted {
			m.owner.browser.discardMouse = true
			m.drag = false
			if quote != nil {
				quote.drag = false
			}
			return nil
		}
		if pointer != nil {
			return pointer(input)
		}
		return nil
	}
}

func (m *checkoutDiff) copyTarget() pointerTarget {
	return pointerTarget{kind: pointerDiffCopy, diff: m, value: m.copied}
}

func (m *checkoutDiff) keyLine(hints string, room int) line {
	if !m.copyButton {
		return line{{text: ansi.Truncate(hints, room, "…")}}
	}
	copy := span{text: "copy", under: ansi.UnderlineSingle}
	if m.owner != nil {
		copy.pointer = &pointerControl{target: m.copyTarget(), cells: len(copy.text)}
	}
	return line{{text: " "}, copy, {text: ansi.Truncate(strings.TrimPrefix(hints, " copy"), room-len(" copy"), "…")}}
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
