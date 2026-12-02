package review

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// ValidateSegments checks wire shape and the exact bounded bytes kept with each chip.
// Source verification happens when a range is sealed or reopened.
func ValidateSegments(segments []api.ReviewSegment) error {
	for _, segment := range segments {
		if (segment.Text == nil) == (segment.Citation == nil) {
			return ErrInvalid
		}
		if segment.Text != nil {
			if !validEditorText(*segment.Text) {
				return ErrInvalid
			}
			continue
		}
		citation := segment.Citation
		if !api.ValidUUID(citation.ID) || citation.Text == "" || !validEditorText(citation.Text) || len(citation.Parts) == 0 ||
			!sessions.ValidSessionRef(citation.Route) {
			return ErrInvalid
		}
		var consumed int
		for i, anchor := range citation.Parts {
			source := anchor.Source
			if anchor.StartByte < 0 || anchor.EndByte <= anchor.StartByte ||
				!api.ValidSHA256(anchor.PrefixDigest) {
				return ErrInvalid
			}
			switch source.Kind {
			case "item":
				if source.Provider == "" || source.Account == "" || source.Thread == "" ||
					source.Turn == "" || source.Item == "" || source.ItemKind == "" ||
					source.Cutoff == "" || source.Projection <= 0 {
					return ErrInvalid
				}
			case "terminal":
				if source.PaneID == "" {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
			if i > 0 {
				previous := citation.Parts[i-1]
				if anchor.Source == previous.Source {
					if anchor.StartByte != previous.EndByte {
						return ErrInvalid
					}
				} else {
					if consumed >= len(citation.Text) || citation.Text[consumed] != '\n' {
						return ErrInvalid
					}
					consumed++
				}
			}
			end := consumed + anchor.EndByte - anchor.StartByte
			if end < consumed || end > len(citation.Text) || !utf8.ValidString(citation.Text[consumed:end]) ||
				anchor.Text != "" && anchor.Text != citation.Text[consumed:end] {
				return ErrInvalid
			}
			consumed = end
		}
		if consumed != len(citation.Text) {
			return ErrInvalid
		}
	}
	return nil
}

func validEditorText(text string) bool {
	return utf8.ValidString(text) && strings.IndexFunc(text, func(r rune) bool {
		return r != '\n' && r != '\t' && unicode.IsControl(r)
	}) < 0
}

// RenderSegments expands citation chips in displayed order without interpreting typed numbers.
func RenderSegments(segments []api.ReviewSegment) (string, error) {
	text, _, err := renderSegments(segments)
	return text, err
}

// The marker positions refer to the sent bytes before soft wrap. Text accepted
// by ValidateSegments has the same offsets under both user-item projections.
func renderSegments(segments []api.ReviewSegment) (string, []int, error) {
	if err := ValidateSegments(segments); err != nil {
		return "", nil, err
	}
	var out strings.Builder
	var markers []int
	number := 0
	for _, segment := range segments {
		if segment.Text != nil {
			out.WriteString(*segment.Text)
		} else {
			citation := segment.Citation
			number++
			if out.Len() != 0 {
				out.WriteByte('\n')
			}
			markers = append(markers, out.Len())
			fmt.Fprintf(&out, "[%d]\n> %s\n", number, strings.ReplaceAll(citation.Text, "\n", "\n> "))
		}
		if out.Len() > api.ReviewTextLimit {
			return "", nil, ErrOversize
		}
	}
	return out.String(), markers, nil
}
