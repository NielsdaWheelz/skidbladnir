package sessionui

import (
	"cmp"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

func paintCreate(f *createForm, w createWorld, width int, refusal string, retained *retainedSelection) []line {
	labels := [...]string{"machine", "profile", "interface", "directory", "group", "parent", "name", "extra dirs"}
	if f.checkout().worktree {
		labels[formPaths] = "repos"
	}
	compact := width+rowNameStart < 40
	column, lmark, rmark := 12, "‹ ", " ›"
	if compact {
		column, lmark, rmark = 11, "‹", "›"
	}
	padding := func(field formField, to int) span {
		label := labels[field]
		return span{text: label + strings.Repeat(" ", max(0, to-len(label))), role: quietRole}
	}

	value := func(field formField) formCandidate {
		switch field {
		case formName:
			return formCandidate{label: cmp.Or(f.name.text(), "—")}
		case formPaths:
			return formCandidate{label: cmp.Or(strings.Join(f.activePaths().selected(), " · "), "—")}
		default:
			return f.current(w, field)
		}
	}
	reason := func(field formField, c formCandidate) string {
		if c.reason != "" {
			return c.reason
		}
		switch field {
		case formProfile:
			if retained != nil {
				return retainedLabel(retained.row)
			}
		case formInterface:
			if c.key == textValue(api.LaunchManaged) && f.profile(w).Provider == "Antigravity" && f.parent == (api.SessionRef{}) && retained == nil {
				return "active login"
			}
		case formDirectory:
			if f.checkout().worktree {
				return "new worktree"
			}
			if reply, ok := f.search.(searchReady); ok && reply.omitted {
				return "some directories are not shown"
			}
		case formParent:
			if c.key != (parentValue{}) && f.agent().mode == api.LaunchManaged {
				return "supervised"
			}
		case formPaths:
			if !f.checkout().worktree && f.trustedExtraDirs.account != "" && f.trustedExtraDirs == f.pathScope(w) {
				return "trust for this launch"
			}
		}
		return ""
	}
	row := func(field formField) line {
		if field != f.focus || !f.fieldPresent(w, field) {
			c := value(field)
			return line{padding(field, column), {text: trimField(displaytext.SingleLine(c.label), width-column, false)}, createReason(reason(field, c))}
		}
		out := line{padding(field, column)}
		if field >= formName {
			if fields := f.input().paint(width-column, 1, true, nil); len(fields) > 0 {
				out = append(out, fields[0]...)
			}
			note := reason(field, value(field))
			if field == formPaths && len(f.activePaths().kept) != 0 {
				note = "kept " + strings.Join(f.activePaths().kept, " · ") + createReason(note).text
			}
			return append(out, createReason(cmp.Or(refusal, note)))
		}
		choices := f.candidates(w)
		picked, ok := f.chosen(w, choices)
		query := f.filter.text()
		if fields := f.filter.paint(max(1, (width-column)/3), 1, true, nil); len(fields) > 0 {
			out = append(out, fields[0]...)
		}
		out = append(out, span{text: " "})
		if !ok {
			return append(out, span{text: displaytext.SingleLine(f.choiceProblem()), role: quietRole})
		}
		if query != "" {
			refusal = ""
		}
		note := createReason(cmp.Or(refusal, reason(field, picked)))
		room := width - out.width()
		room -= min(ansi.StringWidth(note.text), max(0, room/2))
		mark := func(text string) span { return span{text: lmark + text + rmark, role: goldRole, bold: true} }
		var all, following line
		for _, c := range choices {
			if c.key == picked.key {
				following = line{mark(trimField(displaytext.SingleLine(c.label), max(0, room-ansi.StringWidth(lmark+rmark)), field == formDirectory))}
				if len(all) > 0 {
					all = append(all, span{text: "   "})
				}
				all = append(all, mark(displaytext.SingleLine(c.label)))
				continue
			}
			label := displaytext.SingleLine(c.label)
			if len(all) > 0 {
				label = "   " + label
			}
			all = append(all, span{text: label, role: quietRole})
			if len(following) > 0 && !compact {
				if left := room - following.width(); left > 3 {
					following = append(following, span{text: ansi.Truncate(label, left, "…"), role: quietRole})
				}
			}
		}
		if !compact && len(all) > 0 && all[0].role != goldRole && query == "" && all.width()+ansi.StringWidth(lmark) <= room {
			following = all
		} else if !compact && len(all) > 0 && all.width() <= room && (all[0].role == goldRole || query != "") {
			following = all
		}
		return append(append(out, following...), note)
	}
	rows := make([]line, 0, 6)
	for field := formMachine; field <= formGroup; field++ {
		rows = append(rows, row(field))
	}
	if f.focus >= formParent && f.fieldPresent(w, f.focus) {
		return append(rows, row(f.focus))
	}
	var rare line
	for field := formParent; field < formFieldCount; field++ {
		if len(rare) > 0 {
			rare = append(rare, span{text: "  ·  ", role: quietRole})
		}
		c := formCandidate{label: "—"}
		if f.fieldPresent(w, field) {
			c = value(field)
		}
		role := inkRole
		if c.label == "—" {
			role = quietRole
		}
		rare = append(rare, span{text: labels[field] + " ", role: quietRole}, span{text: displaytext.SingleLine(c.label), role: role})
		if c.label != "—" {
			rare = append(rare, createReason(reason(field, c)))
		}
	}
	return append(rows, rare)
}

func createReason(reason string) span {
	if reason == "" {
		return span{}
	}
	return span{text: " · " + displaytext.SingleLine(reason), role: quietRole}
}
