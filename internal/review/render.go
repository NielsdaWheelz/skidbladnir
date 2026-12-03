package review

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// ValidateSegments checks wire shape and the exact bounded bytes kept with each chip.
// Source verification happens when a range is sealed or reopened.
func ValidateSegments(segments []api.ReviewSegment) error {
	for _, segment := range segments {
		if pr := segment.PullRequest; pr != nil {
			if segment.Text != nil || segment.Citation != nil || !pr.Valid() || !validDisplayText(pr.Prompt()) {
				return ErrInvalid
			}
			continue
		}
		if (segment.Text == nil) == (segment.Citation == nil) {
			return ErrInvalid
		}
		if segment.Text != nil {
			if !api.ValidPromptString(*segment.Text) {
				return ErrInvalid
			}
			continue
		}
		citation := segment.Citation
		if !api.ValidUUID(citation.ID) || citation.Text == "" || !validDisplayText(citation.Text) || len(citation.Parts) == 0 ||
			!sessions.ValidSessionRef(citation.Route) || citation.WorkID != "" && !api.ValidReviewWorkID(citation.WorkID) {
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
				if !tmux.ValidID(source.PaneID, '%') || citation.WorkID != "" {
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

func validDisplayText(text string) bool {
	return utf8.ValidString(text) && strings.IndexFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && !unicode.IsSpace(r)
	}) < 0
}

// RenderSegments expands citation chips in displayed order without interpreting typed numbers.
func RenderSegments(segments []api.ReviewSegment) (string, error) {
	text, _, _, err := renderSegments(segments)
	return text, err
}

// The marker positions refer to the sent bytes before soft wrap. Text accepted
// by ValidateSegments has the same offsets under both user-item projections.
func renderSegments(segments []api.ReviewSegment) (string, []int, []api.PositionedPullRequest, error) {
	var pulls []api.PositionedPullRequest
	if err := ValidateSegments(segments); err != nil {
		return "", nil, nil, err
	}
	var out strings.Builder
	var markers []int
	number := 0
	for _, segment := range segments {
		if segment.Text != nil {
			out.WriteString(*segment.Text)
		} else if pr := segment.PullRequest; pr != nil {
			start := out.Len()
			out.WriteString(pr.Prompt())
			pulls = append(pulls, api.PositionedPullRequest{Offset: start, End: out.Len(), PullRequest: *pr})
		} else {
			citation := segment.Citation
			number++
			if out.Len() != 0 {
				out.WriteByte('\n')
			}
			markers = append(markers, out.Len())
			out.WriteString(renderCitation(number, *citation))
		}
	}
	if !api.ValidPromptText(out.String()) {
		return "", nil, nil, ErrOversize
	}
	return out.String(), markers, pulls, nil
}

func renderCitation(number int, citation api.ReviewCitation) string {
	heading := fmt.Sprintf("[%d]", number)
	if len(citation.Parts) > 0 {
		s := citation.Parts[0].Source
		if s.Kind == "terminal" {
			heading += " terminal " + citation.Route.Handle() + " pane " + s.PaneID
		}
	}
	return heading + "\n> " + strings.ReplaceAll(citation.Text, "\n", "\n> ") + "\n"
}

// ProjectQueueRecovery keeps the immutable original beside an edited withdrawal or refusal.
func (s *Store) ProjectQueueRecovery(delivery *api.ReviewDelivery) {
	receipt, input := delivery.Receipt, delivery.Input
	if (input.Scope != "note" && input.Scope != "main") || receiptMode(input) != "queue" || receipt == nil ||
		input.Home != input.Target.Session.Handle() || delivery.Digest != digest(input) ||
		receipt.ActionID != delivery.ID || receipt.Digest != delivery.Digest ||
		receipt.Target != input.Target || receipt.Epoch != input.Epoch ||
		receipt.ActualRoot != "" || receipt.AcceptedItem != "" {
		return
	}
	recalled := receipt.State == "interrupted" && receipt.Reason == "queue_recalled"
	refused := receipt.State == "refused" || receipt.State == "conflict" && receipt.Reason == "target_changed"
	if !recalled && !refused {
		return
	}
	segments := OriginalSegments(*delivery)
	if claim, _, err := s.Input(receipt.ActionID, false); err == nil && claim.Socket != "" {
		if recovered := managedworker.RecoveredQueue(filepath.Dir(s.path), claim.Socket, *receipt); recovered != nil {
			delivery.EditedQueue = &recovered.Message
			if recovered.TextChanged {
				plain := []api.ReviewSegment{}
				if recovered.Message.Text != "" {
					plain = append(plain, api.ReviewSegment{Text: &recovered.Message.Text})
				}
				segments = &plain
			}
		}
	}
	if input.Scope == "note" {
		if recalled {
			delivery.RecalledNote = segments
		} else {
			delivery.RefusedNote = segments
		}
	}
}

// OriginalSegments uses sealed marker offsets. Typed quote markup stays text.
func OriginalSegments(delivery api.ReviewDelivery) *[]api.ReviewSegment {
	if len(delivery.Markers) != len(delivery.Citations) {
		return nil
	}
	payload := delivery.Input.Payload
	segments := make([]api.ReviewSegment, 0, 2*len(delivery.Markers)+1)
	at := 0
	pulls := delivery.Input.PullRequests
	// The sealed byte ranges belong to the original payload. A later change to
	// the model-facing description must not turn a saved PR chip into text.
	consume := func(until int) bool {
		if until < at || until > len(payload) {
			return false
		}
		for len(pulls) > 0 && pulls[0].Offset < until {
			item := pulls[0]
			if item.Offset < at || item.End <= item.Offset || item.End > until {
				return false
			}
			if at < item.Offset {
				segments = append(segments, api.ReviewSegment{Text: new(payload[at:item.Offset])})
			}
			segments = append(segments, api.ReviewSegment{PullRequest: &item.PullRequest})
			at, pulls = item.End, pulls[1:]
		}
		if at < until {
			segments = append(segments, api.ReviewSegment{Text: new(payload[at:until])})
		}
		at = until
		return true
	}
	for i, marker := range delivery.Markers {
		if marker < at || marker >= len(payload) {
			return nil
		}
		end := marker
		if marker > 0 {
			end--
			if end < at || payload[end] != '\n' {
				return nil
			}
		}
		if !consume(end) {
			return nil
		}
		citation := delivery.Citations[i]
		rendered := renderCitation(i+1, citation)
		if !strings.HasPrefix(payload[marker:], rendered) && len(citation.Parts) > 0 && citation.Parts[0].Source.Kind == "terminal" {
			// Deliveries created by earlier clients stored an unlabelled quote.
			rendered = fmt.Sprintf("[%d]\n> %s\n", i+1, strings.ReplaceAll(citation.Text, "\n", "\n> "))
		}
		if !strings.HasPrefix(payload[marker:], rendered) {
			return nil
		}
		segments = append(segments, api.ReviewSegment{Citation: &citation})
		at = marker + len(rendered)
	}
	if !consume(len(payload)) || len(pulls) != 0 {
		return nil
	}
	if ValidateSegments(segments) != nil {
		return nil
	}
	return &segments
}
