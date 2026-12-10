package sessionui

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

// Escape invisible characters without conflating them with spaces or literal escapes.
func barValue(text string) string {
	var out strings.Builder
	for _, r := range text {
		if r == '\\' || displaytext.ReplacedOnDisplay(r) {
			quoted := strconv.QuoteRuneToASCII(r)
			out.WriteString(quoted[1 : len(quoted)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func (q *question) paint(f barFacts, width int, g *ground) ([3]line, bool) {
	subject := barValue(cmp.Or(f.subject, q.subject))
	fill, verb := g.raise, goldRole
	switch q.tone {
	case creating:
		fill = g.forge
	case destructive:
		verb = emberRole
	}
	status := line{{text: "▌", role: goldRole}, {text: q.verb, role: verb, bold: true}, {text: " " + subject}}
	keys := appendHint(nil, key{show: "enter", label: q.verb})
	middle := keys
	if len(q.slots) > 1 {
		middle = appendHint(middle, key{show: "tab", label: "next"})
	}
	var caption line
	anchor, caretSpan := 0, -1
	for i, s := range q.slots {
		label := s.label
		focused := i == q.focus
		if focused {
			label = cmp.Or(f.label, label)
		}
		if label != "" {
			status = append(status, span{text: " " + label, role: quietRole})
		}
		status = append(status, span{text: " "})
		if focused {
			anchor = status.width()
			status = append(status, span{text: "‹", role: goldRole})
		}
		switch s.kind {
		case pickSlot:
			value := s.selected.label
			if focused {
				value = "—"
				if at := s.index(f.options); at >= 0 {
					value = f.options[at].label
				}
				middle = appendHint(middle, key{show: "←→", label: "choose"})
			}
			status = append(status, span{text: barValue(value), bold: focused})
		case textSlot:
			text := []rune(s.text)
			if focused {
				if s.text != "" {
					caretSpan = len(status)
				}
				status = append(status, span{text: barValue(string(text[:s.caret])), bold: true}, span{text: "▏", role: quietRole}, span{text: barValue(string(text[s.caret:])), bold: true})
			} else {
				status = append(status, span{text: barValue(s.text)})
			}
			if s.text == "" {
				status = append(status, span{text: s.placeholder, role: quietRole})
			}
		}
		if focused {
			status = append(status, span{text: "›", role: goldRole})
			if f.options != nil {
				matches := s.ranked(f.options)
				if s.kind == textSlot && len(matches) > 0 {
					middle = appendHint(middle, key{show: "↑↓", label: "suggest"})
				}
				caption = s.strip(matches, len(f.options), anchor, width)
			}
		}
	}
	if len(q.slots) == 0 {
		status = append(status, span{text: "?"})
	}
	if excess := status.width() - width; excess > 0 && caretSpan >= 0 {
		// Keep the caret between the visible ends of a scrolling text field.
		left, right := &status[caretSpan], &status[caretSpan+2]
		l, r := ansi.StringWidth(left.text), ansi.StringWidth(right.text)
		room := l + r - excess
		leftRoom := min(l, max(room-r, (room+1)/2))
		if (l == 0 || leftRoom > 0) && (r == 0 || room > leftRoom) {
			if l > leftRoom {
				left.text = "…" + ansi.TruncateLeft(left.text, l-leftRoom+1, "")
			}
			right.text = ansi.Truncate(right.text, room-leftRoom, "…")
		}
	}
	fits := status.width() <= width
	if f.note != "" {
		caption = line{{text: " " + displaytext.SingleLine(f.note), role: quietRole}}
	}
	if len(f.evidence) != 0 {
		var evidence string
		for _, level := range f.evidence {
			evidence = barValue(level)
			if ansi.StringWidth(evidence) <= width-2 {
				break
			}
		}
		fits = fits && ansi.StringWidth(evidence) <= width-2
		if len(caption) == 0 && evidence != "" {
			caption = line{{text: " "}}
			for i, part := range strings.Split(evidence, " · ") {
				if i != 0 {
					caption = append(caption, span{text: " · ", role: quietRole})
				}
				caption = append(caption, span{text: part})
			}
		}
	}
	if q.said != "" {
		caption = line{{text: " " + displaytext.SingleLine(q.said), role: emberRole}}
	}
	cancel := key{show: "esc", label: "cancel"}
	if full := appendHint(middle, cancel); full.width() < width {
		keys = full
	} else {
		keys = appendHint(keys, cancel)
	}
	return [3]line{barClip(status, width).filled(fill, width), barClip(caption, width).filled(fill, width), barClip(append(line{{text: " "}}, keys...), width)}, fits
}

// Keep the selected option in the strip and give the count its right margin.
func (s slot) strip(options []barOption, total, anchor, width int) line {
	count := ""
	if s.query != "" {
		count = fmt.Sprintf("%d/%d", len(options), total)
	}
	end := width - 1 - len(count)
	room := max(0, end-1)
	if count != "" {
		room = max(0, room-1)
	}
	var prefix line
	if s.kind == pickSlot && s.query != "" {
		query := barValue(s.query)
		prefix = line{{text: query, bold: true}, {text: "▏", role: quietRole}}
	}
	if len(prefix) != 0 && len(options) == 0 {
		prefix = append(prefix, span{text: "  no match", role: quietRole})
	}
	first, last := 0, len(options)
	current := s.index(options)
	widths := make([]int, last)
	cells := prefix.width() + 2*max(0, last-1)
	if len(prefix) > 0 && last > 0 {
		cells += 2
	}
	for i, o := range options {
		widths[i] = ansi.StringWidth(barValue(o.label))
		if i == current {
			widths[i] += 2
		}
		cells += widths[i]
	}
	for cells > room && last-first > 1 {
		if current-first > last-1-current {
			cells -= widths[first] + 2
			first++
		} else {
			last--
			cells -= widths[last] + 2
		}
	}
	row := prefix
	for i := first; i < last; i++ {
		o := options[i]
		name := barValue(o.label)
		item := line{{text: name, role: quietRole}}
		if i == current {
			item = line{{text: "‹", role: goldRole}, {text: name, bold: true}, {text: "›", role: goldRole}}
		}
		item.mark(pointerTarget{kind: pointerBarOption, value: o.key})
		if o.refusal != "" {
			for j := range item {
				item[j].role = faintRole
			}
		}
		if len(row) > 0 {
			row = append(row, span{text: "  "})
		}
		row = append(row, item...)
	}
	row = barClip(row, room)
	start := max(1, min(anchor, end-row.width()))
	row = append(line{{text: strings.Repeat(" ", start)}}, row...)
	if count != "" && end >= 1 {
		row = append(row, span{text: strings.Repeat(" ", max(0, end-row.width())) + count, role: quietRole})
	}
	return row
}

func barClip(row line, width int) line {
	if row.width() <= width {
		return row
	}
	if width < 1 {
		return nil
	}
	left := width - 1
	out := make(line, 0, len(row))
	for _, part := range row {
		if p := part.pointer; p != nil && p.cells > left {
			part.pointer = nil
		}
		w := ansi.StringWidth(part.text)
		if w > left {
			part.text = ansi.Truncate(part.text, left, "") + "…"
			return append(out, part)
		}
		out = append(out, part)
		left -= w
	}
	return out
}
