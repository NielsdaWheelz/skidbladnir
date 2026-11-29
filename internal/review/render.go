package review

import (
	"github.com/apparentlymart/go-textseg/v16/textseg"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// RenderMark expands the retained selection. Context windows never enter the message.
func RenderMark(mark api.ReviewMark) string {
	snap := mark.Snapshot
	var labels, words []string
	for _, p := range snap.Parts {
		s := p.Source
		label := s.Kind
		switch s.Kind {
		case "terminal":
			label += " " + s.PaneID + " " + s.Scope
		case "item":
			label += " " + s.Provider + " " + s.Thread + " " + s.Turn + " " + s.Item + " " + s.ItemKind
		case "diff":
			label += " " + s.Worktree + " " + s.OldPath + " → " + s.NewPath + " " + s.Hunk
		case "aside":
			label += " " + s.AsideID + " " + s.ExchangeID
		}
		label = strings.TrimSpace(label)
		if len(labels) == 0 || labels[len(labels)-1] != label {
			labels = append(labels, label)
		}
		words = append(words, p.WindowText[p.StartByte-p.WindowStart:p.EndByte-p.WindowStart])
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
			count, err := textseg.TokenCount([]byte(*s.Text), textseg.ScanGraphemeClusters)
			if err != nil {
				return "", ErrInvalid
			}
			length += count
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
		if text.Len() > api.JobPageSize {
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
		if text.Len() > api.JobPageSize {
			return "", ErrOversize
		}
	}
	return text.String(), nil
}
