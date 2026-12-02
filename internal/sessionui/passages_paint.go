package sessionui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

func (p *passageView) View() tea.View {
	if p.diff != nil {
		return p.diff.View()
	}
	view := tea.NewView(p.paint())
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	if p.gitShelfWidth > 0 {
		// The terminal can still show this frame while a newer layout is pending.
		// paint allocates a new row map each time, so these operands stay frozen.
		x, width, heading, files := p.shelfX, p.gitShelfWidth, p.gitHeadingY, p.gitFiles
		folder, generation := p.checkout.Folder, p.gitReview
		view.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
			p.gitHit = nil
			click, ok := msg.(tea.MouseClickMsg)
			if !ok || click.Button != tea.MouseLeft || click.X < x || click.X >= x+width {
				return nil
			}
			file, listed := files[click.Y]
			if listed || click.Y == heading {
				p.gitHit = &passageCheckoutHit{folder: folder, generation: generation, file: file}
			}
			return nil
		}
	}
	return view
}

func (p *passageView) paint() string {
	p.shelfX, p.copyY, p.composerY, p.parentY = -1, -1, -1, -1
	p.rows, p.chips, p.shelfRows = nil, nil, 0
	p.gitFiles, p.gitHeadingY, p.gitShelfWidth = nil, -1, 0
	p.startX, p.startY = 1, 2
	rail := 0
	switch {
	case p.width >= compositor.WideColumns:
		rail = compositor.SideColumns
		p.shelfX = p.width - rail + 1
	case p.width >= compositor.SplitColumns:
		rail = compositor.RailColumns
		p.startX += rail
		p.shelfX = 1
	case len(p.shelf) > 0 && p.focus == passageShelf:
		p.shelfX = max(4, p.width-compositor.SideColumns)
	}
	p.textW = max(1, p.width-rail-2)
	if p.height < 8 || p.width < 12 {
		return ""
	}

	lines := make([]string, p.height)
	place := func(x, y, width int, value string) {
		if y < 0 || y >= len(lines) || x < 0 || x >= p.width || width <= 0 {
			return
		}
		prior := ansi.Truncate(lines[y], x, "")
		after := ansi.Cut(lines[y], x+width, p.width)
		fragment := ansi.Truncate(value, width, "")
		lines[y] = prior + strings.Repeat(" ", max(0, x-ansi.StringWidth(prior))) + fragment
		if after != "" {
			lines[y] += strings.Repeat(" ", max(0, width-ansi.StringWidth(fragment))) + after
		}
	}
	stage := func(y int, s string) { place(p.startX, y, p.textW, s) }
	bold := ansi.Style{}.Bold()
	dim := ansi.Style{}.Faint()
	title := p.name
	if p.latest.Activity != "" {
		title += " · " + p.latest.Activity
	}
	stage(0, bold.Styled(displaytext.SingleLine(title)))
	if p.previous != nil {
		p.parentY = 1
		stage(1, dim.Styled("← "+displaytext.SingleLine(p.previous.name)))
	} else if p.parent != nil {
		p.parentY = 1
		stage(1, dim.Styled("← parent"))
	}
	if p.answer != nil {
		stage(3, bold.Styled(displaytext.SingleLine(p.answer.Message)))
		for i, instruction := range strings.Split(p.answer.Instructions, "\n") {
			stage(5+i, displaytext.SingleLine(instruction))
		}
		stage(p.height-3, "answer  "+displaytext.SingleLine(p.answerText))
		stage(p.height-2, "enter confirms · esc returns")
		return strings.Join(lines, "\n")
	}
	caption := "message to " + p.name
	if p.note {
		caption = "note to " + p.name
	} else if editor := p.latest.Editor; editor != nil && editor.PendingClaimed || p.local.WaitRevision != 0 ||
		p.local.Delivery != nil && p.local.Delivery.Scope == "main" {
		caption = "next message to " + p.name
	}
	if p.child != nil && p.focus == passageEditor {
		stage(2, bold.Styled("new session"))
		child := p.childLines()
		if p.child.preview {
			for i, text := range child {
				if 4+i >= p.height-2 {
					break
				}
				stage(4+i, displaytext.SingleLine(text))
			}
			if p.notice != "" {
				stage(p.height-1, p.notice)
			}
			return strings.Join(lines, "\n")
		}
		for i, text := range child {
			stage(4+i, displaytext.SingleLine(text))
		}
		caption = "question"
	} else {
		height := max(0, p.height-8-p.startY)
		if len(p.book.page.Blocks) > 0 && height > 0 {
			window := p.book.window(p.textW, p.book.top, height-1)
			top := window.rowOf(p.book.top)
			if p.follow {
				top = max(0, len(window)-height)
			}
			p.rows = window[top:min(len(window), top+height)]
			for row, span := range p.rows {
				stage(p.startY+row, p.line(span, p.startY+row))
			}
		}
	}

	labelY := p.height - 6
	p.composerY = labelY
	stage(labelY, dim.Styled(displaytext.SingleLine(caption)))
	for i, text := range p.composer(p.textW, labelY+1, 3) {
		stage(labelY+1+i, text)
	}
	if p.copy != "" {
		p.copyY = p.height - 2
		stage(p.copyY, ansi.Style{}.UnderlineStyle(ansi.UnderlineSingle).Styled("copy"))
	} else if p.focus == passageShelf && len(p.shelf) > 0 {
		stage(p.height-2, dim.Styled("q quote  n note  a ask  j jump  x remove"))
	} else if p.focus == passageEditor && p.child == nil {
		hints := []string{}
		if slices.Contains(p.latest.Modes, "direct") {
			label := "enter send"
			if p.latest.CurrentRoot != "" {
				label = "enter steer"
				if p.latest.Conversation != nil && strings.EqualFold(p.latest.Conversation.Provider, "Claude") {
					label = "enter steer if possible"
				}
			}
			hints = append(hints, label)
		}
		if slices.Contains(p.latest.Modes, "queue") {
			hints = append(hints, "tab queue")
		}
		stage(p.height-2, dim.Styled(strings.Join(hints, "  ·  ")))
	}
	if p.notice != "" {
		stage(p.height-1, displaytext.SingleLine(p.notice))
	} else if p.latest.Interaction != nil {
		stage(p.height-1, "agent needs an answer · option+i")
	} else if editor := p.latest.Editor; editor != nil && editor.Pending != "" {
		if editor.PendingClaimed {
			stage(p.height-1, "sending…")
		} else {
			stage(p.height-1, "draft waiting to send · option+enter retry · option+x cancel")
		}
	}
	if p.shelfX >= 0 {
		width := min(compositor.SideColumns-2, p.width-p.shelfX)
		shelfLine := func(y int, text string) { place(p.shelfX, y, width, ansi.Truncate(text, width, "…")) }
		header := 1
		if rail == compositor.SideColumns {
			folder, title := p.cwd, p.profile
			var repo *checkout.Repository
			if report := p.checkout; report != nil {
				folder = sideFolder(report.Folder, report.Home, "", false)
				repo = report.Repository
				if repo != nil {
					title = defaultLabel(repo.Branch, repo.Head)
				}
			}
			// Keep the selections heading and, when present, one citation in reach.
			available := max(0, labelY-1)
			if len(p.shelf) != 0 {
				available = max(0, labelY-3)
			}
			dirty := repo != nil && repo.Changed > 0
			header = min(3, available)
			if dirty || p.gitError != "" {
				header = min(header, max(0, available-1))
			}
			if header > 0 {
				shelfLine(0, bold.Styled(displaytext.SingleLine(title)))
			}
			if header > 1 {
				shelfLine(1, dim.Styled(displaytext.SingleLine(folder)))
			}
			if dirty && header < available {
				files := checkoutFiles(repo)
				count := min(len(files), 3, max(0, available-header-2))
				rows := uncommittedRows(repo, files[:count], width, false)
				p.gitHeadingY, p.gitShelfWidth = header, width
				p.gitFiles = make(map[int]api.ReviewFile, count)
				for i, row := range rows {
					shelfLine(header+i, p.ground.renderLine(row))
					if i > 0 {
						p.gitFiles[header+i] = files[i-1].File
					}
				}
				header = min(available, header+len(rows)+1)
			} else if p.gitError != "" && header < available {
				shelfLine(header, dim.Styled(displaytext.SingleLine(p.gitError)))
				header = min(available, header+2)
			}
		}
		shelfLine(header, bold.Styled("selections"))
		p.shelfY = header + 2
		p.shelfRows = min(len(p.shelf), max(0, labelY-p.shelfY))
		p.shelfFirst = max(0, p.row-p.shelfRows+1)
		for i := range p.shelfRows {
			index := p.shelfFirst + i
			label := fmt.Sprintf("%d  %s", index+1, displaytext.SingleLine(p.shelf[index].Text))
			if index == p.row && p.focus == passageShelf {
				label = ansi.Style{}.Reverse(true).Styled(label)
			}
			shelfLine(p.shelfY+i, label)
		}
	}
	return strings.Join(lines, "\n")
}

func (p *passageView) line(row blockSpan, y int) string {
	block := p.book.page.Blocks[row.block]
	index := p.book.blockCells(row.block)
	lo, hi := p.book.sorted()
	selected := p.drag || p.copy != "" || p.reveal != nil || p.jumpBack || p.focus == passageConversation
	style := ansi.Style{}.Reverse(true)
	var text strings.Builder
	binding := p.bindings[api.ReviewBindingItem{Turn: block.Source.Turn, Item: block.Source.Item}]
	column := 0
	for start := row.start; start < row.end; {
		end := index.next(start)
		shown, width := displayCell(block.VisibleText[start:end], index[start], column)
		if selected && comparePos(lo, bookPos{row.block, start}) <= 0 && comparePos(bookPos{row.block, start}, hi) < 0 {
			shown = style.Styled(shown)
		}
		if len(binding.Markers) == len(binding.Citations) {
			for i, marker := range binding.Markers {
				relative := marker - block.StartByte
				if relative < 0 {
					continue
				}
				label := fmt.Sprintf("[%d]", i+1)
				if start >= relative && start < relative+len(label) && relative+len(label) <= len(block.VisibleText) &&
					block.VisibleText[relative:relative+len(label)] == label {
					shown = ansi.Style{}.UnderlineStyle(ansi.UnderlineSingle).Styled(shown)
					p.chips = append(p.chips, passageChip{p.startX + column, y, width, binding.Citations[i]})
					break
				}
			}
		}
		text.WriteString(shown)
		column += width
		start = end
	}
	return text.String()
}

func (p *passageView) composer(width, y, height int) []string {
	current, caret := p.editorText()
	var row strings.Builder
	var lines []string
	var chips []passageChip
	at, column, number, caretRow := 0, 0, 0, 0
	cursor := ansi.Style{}.Reverse(true)
	chip := ansi.Style{}.UnderlineStyle(ansi.UnderlineSingle)
	newLine := func() {
		lines = append(lines, row.String())
		row.Reset()
		column = 0
	}
	write := func(value string, cellWidth int, cite *api.ReviewCitation) {
		if column+cellWidth > width && column > 0 {
			newLine()
		}
		style := ansi.Style{}
		if cite != nil {
			style = chip
			chips = append(chips, passageChip{p.startX + column, len(lines), cellWidth, *cite})
		}
		if at == *caret {
			caretRow = len(lines)
			if p.focus == passageEditor {
				style = style.Reverse(true)
			}
		}
		row.WriteString(style.Styled(value))
		column += cellWidth
		at++
	}
	for _, seg := range *current {
		if seg.Citation != nil {
			number++
			label := fmt.Sprintf("[%d]", number)
			write(label, len(label), seg.Citation)
			continue
		}
		if seg.Text == nil {
			continue
		}
		for g := graphemes.FromString(*seg.Text); g.Next(); {
			value := g.Value()
			if value == "\n" || value == "\r\n" {
				if at == *caret {
					caretRow = len(lines)
					if p.focus == passageEditor {
						row.WriteString(cursor.Styled(" "))
					}
				}
				at++
				newLine()
				continue
			}
			shown, w := displayCell(value, clusterCell(value, ansi.StringWidth(value)), column)
			write(shown, w, nil)
		}
	}
	if at == *caret {
		caretRow = len(lines)
		if p.focus == passageEditor {
			write(" ", 1, nil)
			caretRow = len(lines)
		}
	}
	newLine()
	top := max(0, caretRow-height+1)
	for _, mark := range chips {
		if mark.y >= top && mark.y < top+height {
			mark.y += y - top
			p.chips = append(p.chips, mark)
		}
	}
	return lines[top:min(len(lines), top+height)]
}
