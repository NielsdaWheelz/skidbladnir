package sessionui

import (
	"cmp"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

// A text window styles only the visible physical rows of a detail document.
type textWindow struct {
	rows []string
	room int
}

func (w textWindow) last() int { return max(0, len(w.rows)-w.room) }

func (m *model) formCondition() statusCondition {
	problem := func(text string) statusCondition {
		if text == "" {
			return nil
		}
		return statusIssue{kind: "form", source: "browser", text: text}
	}
	if p := m.savedBrowser.detail; p != nil && p.problem != "" {
		return problem(p.problem)
	}
	return nil
}

func trimField(text string, room int, focused bool) string {
	if room <= 0 {
		return ""
	}
	if !focused {
		return ansi.Truncate(text, room, "…")
	}
	if cells := ansi.StringWidth(text); cells > room {
		return "…" + tail(text, room-1)
	}
	return text
}

func sessionFormField(name, value string, width int, focused, choice, keepTail bool) line {
	value = cmp.Or(displaytext.SingleLine(value), "—")
	nameWidth := ansi.StringWidth(name)
	labelWidth := max(9, nameWidth+1)
	name += strings.Repeat(" ", labelWidth-nameWidth)
	room := width - labelWidth - 2
	label, role := name+"  ", inkRole
	if choice {
		// Leave the same room for the value whether or not its arrows show.
		value = ansi.Truncate(value, room-2, "…")
		if focused {
			label, value, role = name, "‹ "+value+" ›", goldRole
		}
	} else if keepTail {
		value = trimField(value, room, true)
	}
	return line{{text: label, role: quietRole}, {text: value, role: role, bold: focused}}
}
