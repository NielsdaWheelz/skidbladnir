package sessionui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type diffClosed struct {
	ref fleetclient.Reference
	err error
}

type diffOpening struct {
	Ref      fleetclient.Reference
	Request  api.ReviewPageRequest
	Page     api.ReviewPage
	StateDir string
}

func pageRequest(ref fleetclient.Reference, kind string, file *api.ReviewFile, cursor string) api.ReviewPageRequest {
	return api.ReviewPageRequest{Target: api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID}, Kind: kind, File: file, Cursor: cursor}
}

func checkoutRequest(ref fleetclient.Reference, folder string, file *api.ReviewFile, section, oid string) api.ReviewPageRequest {
	if file != nil {
		req := pageRequest(ref, "diff", file, "")
		req.Worktree = folder
		return req
	}
	req := pageRequest(ref, "checkout", nil, "")
	req.Worktree, req.Checkout = folder, &api.ReviewCheckout{Section: section, OID: oid}
	return req
}

func (m *model) openCheckoutReader(ref fleetclient.Reference, folder, section, oid string) tea.Cmd {
	return m.openDiff(ref, checkoutRequest(ref, folder, nil, section, oid))
}

func (m *model) openFileDiff(ref fleetclient.Reference, folder string, file api.ReviewFile) tea.Cmd {
	return m.openDiff(ref, checkoutRequest(ref, folder, &file, "", ""))
}

func (m *model) openDiff(ref fleetclient.Reference, req api.ReviewPageRequest) tea.Cmd {
	if m.side.popup {
		return nil
	}
	m.side.popup = true
	ctx, client, comp := m.ctx, m.client, m.rail.client
	return func() tea.Msg {
		var page api.ReviewPage
		if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", req, &page); err != nil {
			return diffClosed{ref, err}
		}
		data, err := json.Marshal(diffOpening{ref, req, page, client.StateDirectory()})
		if err != nil {
			return diffClosed{ref, err}
		}
		return diffClosed{ref, comp.CheckoutDiff(ctx, data)}
	}
}

func reviewError(err error) string {
	var failure *fleetclient.Failure
	if errors.As(err, &failure) && failure.Message != "" {
		return failure.Message
	}
	return err.Error()
}

type checkoutDiff struct {
	ctx           context.Context
	client        *fleetclient.Client
	ref           fleetclient.Reference
	request       api.ReviewPageRequest
	book          reading
	rows          bookRows
	width, height int
	loading, drag bool
	copied        string
	notice        string
}

type checkoutMore struct {
	view *checkoutDiff
	page api.ReviewPage
	err  error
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
	model := &checkoutDiff{ctx: ctx, client: client, ref: opening.Ref, request: opening.Request, book: capturedPage(opening.Page)}
	_, err = tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(output)).Run()
	return err
}

func (*checkoutDiff) Init() tea.Cmd { return nil }

func (m *checkoutDiff) fetch(cursor string) tea.Cmd {
	m.loading = true
	m.notice = "reading diff…"
	request := m.request
	request.Cursor = cursor
	if request.Kind == "edits" {
		request.Latest = cursor == ""
	}
	return func() tea.Msg {
		var page api.ReviewPage
		var err error
		if request.Epoch != "" {
			page, err = m.client.ReviewDiff(m.ctx, m.ref, request)
		} else {
			err = m.client.Review(m.ctx, m.ref.Machine, http.MethodPost, "/v1/review-pages", request, &page)
		}
		return checkoutMore{m, page, err}
	}
}

func (m *checkoutDiff) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	step := 0
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height, m.drag = msg.Width, msg.Height, false
	case checkoutMore:
		if msg.view != m {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.notice = reviewError(msg.err)
			return m, nil
		}
		if m.request.Kind == "edits" || m.request.Kind == "workspace-diff" && m.book.page.Epoch == "" {
			m.book = capturedPage(msg.page)
			m.notice, m.copied, m.drag = "", "", false
			return m, nil
		}
		top, anchor, caret := m.book.top, m.book.anchor, m.book.caret
		m.book.page.Blocks = append(m.book.page.Blocks, msg.page.Blocks...)
		m.book.page.NewerCursor, m.book.page.ClippedAfter = msg.page.NewerCursor, msg.page.ClippedAfter
		m.book = capturedPage(m.book.page)
		m.book.top, m.book.anchor, m.book.caret = top, anchor, caret
		m.notice = ""
	case passageClipboardError:
		if msg.err != nil {
			m.notice = "could not copy diff"
		}
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "up":
			step = -1
		case "down":
			step = 1
		case "pgup":
			step = -max(1, m.height-4)
		case "pgdown":
			step = max(1, m.height-4)
		case "[", "]":
			if m.request.Kind == "edits" && !m.loading {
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
		if m.copied != "" && msg.Y == m.height-1 && msg.X >= 1 && msg.X < 5 {
			if command := viewerCopy(m.ctx, m.copied); command != nil {
				return m, command
			}
			m.notice = "clipboard unavailable"
		}
		if msg.Y >= 2 && msg.Y-2 < len(m.rows) {
			m.drag = true
			m.copied = ""
			m.book.anchor = m.book.atX(m.rows[msg.Y-2], max(0, msg.X-1))
			m.book.caret = m.book.anchor
		}
	case tea.MouseMotionMsg:
		if m.drag && len(m.rows) != 0 {
			m.book.caret = m.book.atX(m.rows[max(0, min(len(m.rows)-1, msg.Y-2))], max(0, msg.X-1))
		}
	case tea.MouseReleaseMsg:
		if m.drag {
			m.drag = false
			m.copied = m.book.selectedText()
		}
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
	if m.width < 5 || m.height < 5 {
		return tea.NewView("")
	}
	lines := make([]string, m.height)
	lines[0] = " " + displaytext.SingleLine(m.book.page.TabLabel) + " · git diff"
	if m.request.Kind == "workspace-diff" {
		lines[0] = " checkout changes · esc back"
		lines[1] = " " + displaytext.SingleLine(m.request.WorkspaceCWD)
	} else if m.request.Kind == "edits" {
		lines[0] = " native edits · [ older · ] newer · esc back"
		scope := "conversation"
		if m.request.WorkID != "" {
			scope = "work " + m.request.WorkID
		}
		if m.request.Turn != "" {
			scope += " · turn " + m.request.Turn
		}
		lines[1] = " " + displaytext.SingleLine(scope)
	}
	if len(m.book.page.Blocks) == 0 && m.notice == "" {
		switch m.request.Kind {
		case "workspace-diff":
			lines[2] = " no checkout changes"
		case "edits":
			lines[2] = " no retained edits in this window"
		}
	}
	window := m.book.window(m.width-2, m.book.top, m.height-3)
	from := window.rowOf(m.book.top)
	m.rows = window[from:min(len(window), from+m.height-3)]
	lo, hi := m.book.sorted()
	inverse := ansi.Style{}.Reverse(true)
	for y, row := range m.rows {
		var line strings.Builder
		column := 0
		cells := m.book.blockCells(row.block)
		text := m.book.page.Blocks[row.block].VisibleText
		for start := row.start; start < row.end; {
			end := cells.next(start)
			shown, width := displayCell(text[start:end], cells[start], column)
			pos := bookPos{row.block, start}
			if (m.drag || m.copied != "") && comparePos(lo, pos) <= 0 && comparePos(pos, hi) < 0 {
				shown = inverse.Styled(shown)
			}
			line.WriteString(shown)
			column += width
			start = end
		}
		lines[y+2] = " " + line.String()
	}
	switch {
	case m.notice != "":
		lines[m.height-1] = " " + m.notice
	case m.copied != "":
		lines[m.height-1] = " " + ansi.Style{}.UnderlineStyle(ansi.UnderlineSingle).Styled("copy")
	case len(m.book.page.Gaps) != 0:
		lines[m.height-1] = " omitted · " + displaytext.SingleLine(strings.Join(m.book.page.Gaps, ", "))
	case m.book.page.OmittedBefore:
		lines[m.height-1] = " earlier output unavailable"
	case m.book.page.ClippedAfter:
		if m.request.Kind != "edits" {
			lines[m.height-1] = " output clipped"
		}
	}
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

func viewerCopy(ctx context.Context, text string) tea.Cmd {
	switch viewerClipboard() {
	case "osc52":
		return tea.SetClipboard(text)
	case "pasteboard":
		return func() tea.Msg {
			command := exec.CommandContext(ctx, "/usr/bin/pbcopy")
			command.Stdin = strings.NewReader(text)
			return passageClipboardError{command.Run()}
		}
	default:
		return nil
	}
}
