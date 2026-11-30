package review

import (
	"fmt"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// RenderMark expands the retained selection. Context windows never enter the message.
func RenderMark(mark api.ReviewMark) string {
	snap := mark.Snapshot
	var words, labels []string
	line := 1
	for _, p := range snap.Parts {
		part := p.WindowText[p.StartByte-p.WindowStart : p.EndByte-p.WindowStart]
		words = append(words, part)
		s := p.Source
		label := s.Kind
		switch s.Kind {
		case "terminal":
			label += " " + s.PaneID + " " + s.Scope
		case "phoneScreen":
			label = "screen text"
		case "item":
			label += " " + s.Provider + " " + s.Thread + " " + s.Turn + " " + s.Item + " " + s.ItemKind
		case "diff":
			base := s.BaseOID
			if base == "" {
				base = "unborn"
			}
			label += " " + s.Worktree + " " + base + " " + s.OldPath + " → " + s.NewPath + " " + s.Hunk
		case "checkout":
			label += " " + s.Scope + " " + s.Worktree + " " + s.BaseOID
		case "aside":
			label += " " + s.AsideID + " " + s.ExchangeID
		}
		label = strings.TrimSpace(label)
		// Source ranges keep multi-block text contiguous and attributable.
		if len(snap.Parts) > 1 {
			last := line + strings.Count(part, "\n")
			label = fmt.Sprintf("lines %d–%d %s", line, last, label)
			line = last + 1
		}
		labels = append(labels, label)
	}
	location := []string{snap.Session.Machine}
	if snap.WorkspaceLabel != "" {
		location = append(location, snap.WorkspaceLabel)
	}
	location = append(location, snap.TabLabel, strings.Join(labels, ", "))
	result := strings.Join(location, " / ") + "\n> " + strings.ReplaceAll(strings.Join(words, "\n"), "\n", "\n> ")
	if mark.Note != "" {
		result += "\nnote: " + mark.Note
	}
	return result
}

// RenderMarks preserves collection order and inserts a blank line between notes.
func RenderMarks(marks []api.ReviewMark) (string, error) {
	var text strings.Builder
	for i, m := range marks {
		if i > 0 {
			text.WriteString("\n\n")
		}
		text.WriteString(RenderMark(m))
		if text.Len() > api.ReviewTextLimit {
			return "", ErrOversize
		}
	}
	return text.String(), nil
}
