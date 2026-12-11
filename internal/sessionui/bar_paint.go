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
	if !strings.ContainsFunc(text, func(r rune) bool { return r == '\\' || displaytext.ReplacedOnDisplay(r) }) {
		return text
	}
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
	verb := goldRole
	if q.destructive {
		verb = emberRole
	}
	status := line{{text: "▌", role: goldRole}, {text: q.verb, role: verb, bold: true}}
	if f.subject != "" {
		status = append(status, span{text: " " + barValue(f.subject)})
	}
	keys := appendHint(nil, key{show: "enter", label: q.verb})
	var caption line
	whole := true
	if s := q.slot; s != nil {
		if label := cmp.Or(f.label, s.label); label != "" {
			status = append(status, span{text: " " + label, role: quietRole})
		}
		status = append(status, span{text: " "})
		anchor := status.width()
		status = append(status, span{text: "‹", role: goldRole})
		switch s.kind {
		case pickSlot:
			value := "—"
			if at := s.index(f.options); at >= 0 {
				value = f.options[at].label
			}
			status = append(status, span{text: barValue(value), bold: true})
			if s.stepped {
				keys = appendHint(keys, key{show: "←→", label: "choose"})
			} else {
				keys = appendHint(keys, key{show: "↑↓", label: "choose"})
			}
		case textSlot:
			room := width - status.width() - 1
			need := s.inputWidth(s.placeholder)
			whole = need <= room
			status = append(status, s.inputRow(min(room, need), s.placeholder)...)
		}
		status = append(status, span{text: "›", role: goldRole})
		if !s.stepped && (f.options != nil || s.kind == pickSlot) {
			matches := s.ranked(f.options)
			if s.kind == textSlot && len(matches) > 0 {
				keys = appendHint(keys, key{show: "↑↓", label: "suggest"})
			}
			if f.note == "" && q.said == "" {
				caption = s.strip(matches, len(f.options), anchor, width)
			}
		}
	} else {
		status = append(status, span{text: "?"})
	}
	fits := whole && status.width() <= width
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
			caption = line{{text: " " + evidence}}
		}
	}
	if q.said != "" {
		caption = line{{text: " " + displaytext.SingleLine(q.said), role: emberRole}}
	}
	if s := q.slot; s != nil && s.kind == pickSlot && !s.stepped && (f.note != "" || q.said != "") {
		prefix := append(line{{text: " "}}, s.inputRow(min(width/3, s.inputWidth("")), "")...)
		caption = append(prefix, caption...)
	}
	keys = appendHint(keys, key{show: "esc", label: "cancel"})
	if f.warning {
		keys = append(keys, span{text: "  codex may stop unrelated programs"})
		fits = fits && keys.width()+1 <= width
	}
	return [3]line{barClip(status, width).filled(g.raise, width), barClip(caption, width).filled(g.raise, width), barClip(append(line{{text: " "}}, keys...), width)}, fits
}

func (s *slot) inputWidth(placeholder string) int {
	return max(ansi.StringWidth(barValue(s.input.text()))+1, ansi.StringWidth(placeholder))
}

func (s *slot) inputRow(width int, placeholder string) line {
	row := s.input.appendRow(nil, width, true, nil)
	if len(row) == 0 {
		return nil
	}
	for i := range row {
		row[i].bold = true
	}
	if len(s.input.doc) == 0 && placeholder != "" {
		return append(row, span{text: ansi.Truncate(placeholder, width, "…"), role: quietRole})
	}
	return row
}

// Keep the selected option in the strip and give the count its right margin.
func (s *slot) strip(options []barOption, total, anchor, width int) line {
	query := s.filter()
	count := ""
	if query != "" {
		count = fmt.Sprintf("%d/%d", len(options), total)
	}
	end := width - 1 - len(count)
	room := max(0, end-1)
	if count != "" {
		room = max(0, room-1)
	}
	var prefix line
	if s.kind == pickSlot {
		prefix = s.inputRow(min(room, s.inputWidth("")), "")
		if query != "" && len(options) == 0 {
			prefix = append(prefix, span{text: "  no match", role: quietRole})
		}
	}
	first, last := 0, len(options)
	current := s.index(options)
	items := make([]line, last)
	cells := prefix.width() + 2*max(0, last-1)
	if len(prefix) > 0 && last > 0 {
		cells += 2
	}
	for i, o := range options {
		name := barValue(o.label)
		item := line{{text: name, role: quietRole}}
		if i == current {
			item = line{{text: "‹", role: goldRole}, {text: name, bold: true}, {text: "›", role: goldRole}}
		}
		if o.refusal != "" {
			for j := range item {
				item[j].role = faintRole
			}
		}
		items[i] = item
		cells += item.width()
	}
	for cells > room && last-first > 1 {
		if current-first > last-1-current {
			cells -= items[first].width() + 2
			first++
		} else {
			last--
			cells -= items[last].width() + 2
		}
	}
	row := prefix
	for i := first; i < last; i++ {
		if len(row) > 0 {
			row = append(row, span{text: "  "})
		}
		row = append(row, items[i]...)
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
