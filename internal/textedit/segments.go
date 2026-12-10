package textedit

import (
	"reflect"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

// SegmentSize counts one position per grapheme or chip.
func SegmentSize(segment api.ReviewSegment) int {
	if segment.Citation != nil || segment.PullRequest != nil || segment.ReviewComment != nil {
		return 1
	}
	if segment.Text == nil {
		return 0
	}
	count := 0
	for g := graphemes.FromString(*segment.Text); g.Next(); {
		count++
	}
	return count
}

// SegmentsSize counts positions across segment boundaries.
func SegmentsSize(segments []api.ReviewSegment) int {
	count := 0
	for _, segment := range segments {
		count += SegmentSize(segment)
	}
	return count
}

// SplitSegments parts the draft at one editor position, keeping whole chips.
func SplitSegments(segments []api.ReviewSegment, at int) ([]api.ReviewSegment, []api.ReviewSegment) {
	var left, right []api.ReviewSegment
	for i, segment := range segments {
		size := SegmentSize(segment)
		if at >= size {
			left = append(left, segment)
			at -= size
			continue
		}
		if at > 0 && segment.Text != nil {
			clusters := graphemes.FromString(*segment.Text)
			for range at {
				clusters.Next()
			}
			index := clusters.End()
			left = append(left, api.ReviewSegment{Text: new((*segment.Text)[:index])})
			right = append(right, api.ReviewSegment{Text: new((*segment.Text)[index:])})
			i++
		}
		return left, append(right, segments[i:]...)
	}
	return left, nil
}

// JoinSegments folds each run of adjacent text into one segment.
func JoinSegments(segments []api.ReviewSegment) []api.ReviewSegment {
	out := make([]api.ReviewSegment, 0, len(segments))
	var text strings.Builder
	for _, segment := range segments {
		if segment.Text != nil {
			text.WriteString(*segment.Text)
		} else {
			if text.Len() != 0 {
				out = append(out, api.ReviewSegment{Text: new(text.String())})
				text.Reset()
			}
			out = append(out, segment)
		}
	}
	if text.Len() != 0 {
		out = append(out, api.ReviewSegment{Text: new(text.String())})
	}
	return out
}

// SameSegment compares segment values, and identifies citations by ID.
func SameSegment(a, b api.ReviewSegment) bool {
	if a.Text != nil && b.Text != nil {
		return *a.Text == *b.Text
	}
	return sameChip(a, b)
}

func sameChip(a, b api.ReviewSegment) bool {
	if a.PullRequest != nil && b.PullRequest != nil {
		return reflect.DeepEqual(a.PullRequest, b.PullRequest)
	}
	if a.ReviewComment != nil && b.ReviewComment != nil {
		return reflect.DeepEqual(a.ReviewComment, b.ReviewComment) // a chip holds its read by pointer
	}
	return a.Citation != nil && b.Citation != nil && a.Citation.ID == b.Citation.ID
}
