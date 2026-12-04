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
		if c := segment.ReviewComment; c != nil {
			if segment.Text != nil || segment.PullRequest != nil || segment.Citation != nil || !c.Valid() || !validDisplayText(c.Prompt()) {
				return ErrInvalid
			}
			continue
		}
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
	rendered, err := renderSegments(segments)
	return rendered.text, err
}

type renderedPrompt struct {
	text     string
	markers  []int
	pulls    []api.PositionedPullRequest
	comments []api.PositionedReviewComment
	// The queue editor uses these UTF-8 byte spans to keep immutable chips
	// when their surrounding prose changes. All writers use this formatter.
	protected [][2]int
}

func QueueSegmentOffsets(segments []api.ReviewSegment, payload string) ([][2]int, error) {
	rendered, err := renderSegments(segments)
	if err != nil {
		return nil, err
	}
	if rendered.text != payload || len(rendered.comments) == 0 {
		return nil, ErrStale
	}
	return rendered.protected, nil
}

func renderSegments(segments []api.ReviewSegment) (renderedPrompt, error) {
	var result renderedPrompt
	if err := ValidateSegments(segments); err != nil {
		return result, err
	}
	var out strings.Builder
	for _, segment := range segments {
		if segment.Text != nil {
			out.WriteString(*segment.Text)
			continue
		}
		start := out.Len()
		switch {
		case segment.ReviewComment != nil:
			c := segment.ReviewComment
			out.WriteString(c.Prompt())
			result.comments = append(result.comments, api.PositionedReviewComment{Offset: start, End: out.Len(), ReviewComment: *c})
		case segment.PullRequest != nil:
			pr := segment.PullRequest
			out.WriteString(pr.Prompt())
			result.pulls = append(result.pulls, api.PositionedPullRequest{Offset: start, End: out.Len(), PullRequest: *pr})
		default:
			if start != 0 {
				out.WriteByte('\n')
			}
			result.markers = append(result.markers, out.Len())
			out.WriteString(renderCitation(len(result.markers), *segment.Citation))
		}
		result.protected = append(result.protected, [2]int{start, out.Len()})
	}
	result.text = out.String()
	if !api.ValidPromptText(result.text) {
		return renderedPrompt{}, ErrOversize
	}
	return result, nil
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
	if (input.Scope != "note" && input.Scope != "main") || !canQueue(receiptMode(input)) || receipt == nil ||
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
				switch {
				case len(input.ReviewComments) != 0:
					// The worker owns the edit. Verify its typed reconstruction before
					// exposing it as the editable note.
					if _, err := QueueSegmentOffsets(recovered.Segments, recovered.Message.Text); err == nil {
						segments = &recovered.Segments
					} else {
						segments = nil
					}
				default:
					plain := []api.ReviewSegment{}
					if recovered.Message.Text != "" {
						plain = append(plain, api.ReviewSegment{Text: &recovered.Message.Text})
					}
					segments = &plain
				}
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
	comments := delivery.Input.ReviewComments
	// The sealed byte ranges belong to the original payload. A later change to
	// the model-facing description must not turn a saved PR chip into text.
	consume := func(until int) bool {
		if until < at || until > len(payload) {
			return false
		}
		for len(pulls) > 0 && pulls[0].Offset < until || len(comments) > 0 && comments[0].Offset < until {
			var offset, end int
			var segment api.ReviewSegment
			if len(pulls) != 0 && (len(comments) == 0 || pulls[0].Offset < comments[0].Offset) {
				p := &pulls[0]
				offset, end, segment, pulls = p.Offset, p.End, api.ReviewSegment{PullRequest: &p.PullRequest}, pulls[1:]
			} else {
				c := &comments[0]
				offset, end, segment, comments = c.Offset, c.End, api.ReviewSegment{ReviewComment: &c.ReviewComment}, comments[1:]
			}
			if offset < at || end <= offset || end > until {
				return false
			}
			if at < offset {
				segments = append(segments, api.ReviewSegment{Text: new(payload[at:offset])})
			}
			segments = append(segments, segment)
			at = end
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
	if !consume(len(payload)) || len(pulls) != 0 || len(comments) != 0 {
		return nil
	}
	if ValidateSegments(segments) != nil {
		return nil
	}
	return &segments
}
