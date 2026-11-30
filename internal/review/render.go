package review

import (
	"fmt"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/apparentlymart/go-textseg/v16/textseg"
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

// RenderDraft validates and expands a self-contained revision, including references
// whose shared marks were edited or removed on another device.
func RenderDraft(draft api.ReviewDraft) (string, error) {
	if draft.Revision <= 0 || draft.Caret < 0 {
		return "", ErrInvalid
	}
	var text strings.Builder
	var length int
	for _, s := range draft.Segments {
		if (s.Text == nil) == (s.Reference == nil) {
			return "", ErrInvalid
		}
		if s.Text != nil {
			for bytes := []byte(*s.Text); len(bytes) > 0; length++ {
				size, _, _ := textseg.ScanGraphemeClusters(bytes, true)
				bytes = bytes[size:]
			}
			text.WriteString(*s.Text)
		} else {
			m := s.Reference
			if _, ok := api.JobIDBytes(m.ID); !ok || m.Revision <= 0 || m.Number <= 0 {
				return "", ErrInvalid
			}
			if err := ValidateSnapshot(m.Snapshot); err != nil {
				return "", err
			}
			length++
			text.WriteString(RenderMark(*m))
		}
		if text.Len() > api.ReviewTextLimit {
			return "", ErrOversize
		}
	}
	if draft.Caret > length {
		return "", ErrInvalid
	}
	return text.String(), nil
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
