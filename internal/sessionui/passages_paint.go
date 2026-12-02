package sessionui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

func (p *passageView) View() tea.View {
	if p.diff != nil {
		return p.diff.View()
	}
	content := p.paint()
	if h := p.familyShelf.press; h.target.kind != 0 && hitFamily(p.familyShelf.hits, h.x, h.y) != h {
		p.familyShelf.pressChanged = true
	}
	if p.browser != nil && p.browser.ground.noColor {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	// The terminal may still show this frame while a later layout is pending.
	hits := p.familyShelf.hits
	x, width, heading, files := p.shelfX, p.gitShelfWidth, p.gitHeadingY, p.gitFiles
	folder, generation := "", p.gitReview
	if p.checkout != nil {
		folder = p.checkout.Folder
	}
	view.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
		mouse := msg.Mouse()
		p.familyShelf.painted = hitFamily(hits, mouse.X, mouse.Y)
		p.gitHit = nil
		click, ok := msg.(tea.MouseClickMsg)
		if ok && click.Button == tea.MouseLeft && click.X >= x && click.X < x+width {
			if file, listed := files[click.Y]; listed || click.Y == heading {
				p.gitHit = &passageCheckoutHit{folder: folder, generation: generation, file: file}
			}
		}
		return nil
	}
	return view
}

// readerRows is the reader's least height: in fewer it draws nothing.
const readerRows = 8

func (p *passageView) paint() string {
	p.shelfX, p.copyY, p.composerY = -1, -1, -1
	p.familyShelf.hits = nil // the last flushed view retains its own hit map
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
	if p.height < readerRows || p.width < 12 {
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
		label := "← " + displaytext.SingleLine(p.previous.reader.name)
		stage(1, dim.Styled(label))
		p.familyShelf.hits = append(p.familyShelf.hits, passageHit{p.startX, 1, min(p.textW, ansi.StringWidth(label)), pointerTarget{kind: pointerPassageBack, ref: p.previous.reader.ref, source: p.ref}, p.previous})
	} else if rail != compositor.SideColumns && p.browser != nil {
		parent, _, _ := p.browser.familyLines(p.ref)
		if len(parent) > 0 {
			p.drawFamily(p.startX, 1, p.textW, parent, place, false)
		}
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
	} else if p.focus == passageShelf && p.familyShelf.tree == nil && p.familyShelf.selected.kind == 0 && len(p.shelf) > 0 {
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
		width := p.shelfWidth()
		shelfLine := func(y int, text string) { place(p.shelfX, y, width, ansi.Truncate(text, width, "…")) }
		header, bottom := 1, labelY
		if rail == compositor.SideColumns {
			bottom = p.height
			if p.familyShelf.tree != nil && p.drawFamilyTree(width, place) {
				return strings.Join(lines, "\n")
			}
			header = p.drawCheckoutShelf(width, bottom, place)
		}
		shelfLine(header, bold.Styled("selections"))
		p.shelfY = header + 2
		p.shelfRows = min(len(p.shelf), max(0, bottom-p.shelfY))
		p.shelfFirst = max(0, p.row-p.shelfRows+1)
		for i := range p.shelfRows {
			index := p.shelfFirst + i
			label := fmt.Sprintf("%d  %s", index+1, displaytext.SingleLine(p.shelf[index].Text))
			if index == p.row && p.focus == passageShelf && p.familyShelf.selected.kind == 0 {
				label = ansi.Style{}.Reverse(true).Styled(label)
				if p.browser != nil && p.browser.ground.noColor {
					place(p.shelfX-1, p.shelfY+i, 1, "▌")
				}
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
