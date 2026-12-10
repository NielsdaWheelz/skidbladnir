// Package textedit is the pure editing core behind every desktop text field:
// atoms and docs, the field keymap, motion over words and visual rows, and a
// per-field memory of undo, redo and one kill slot.
package textedit

import (
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/graphemes"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Atom is one grapheme cluster or one chip. Only Plain and FromSegments make
// atoms.
type Atom struct {
	g    string
	chip *api.ReviewSegment
}

// Text returns a grapheme atom's cluster, and false for a chip.
func (a Atom) Text() (string, bool) { return a.g, a.chip == nil }

// Segment returns a chip atom's segment, and false for a grapheme.
func (a Atom) Segment() (api.ReviewSegment, bool) {
	if a.chip == nil {
		return api.ReviewSegment{}, false
	}
	return *a.chip, true
}

// Doc is a field's text. Positions run from 0 to len(d), and a doc is never
// changed in place: Replace returns a new one. The core takes canonical docs,
// which FromSegments(d.Segments()) reads back unchanged, and makes only
// canonical ones. Plain's docs are canonical, and so are FromSegments' from
// joined segments, as the composer's draft always is.
type Doc []Atom

// Plain splits s into grapheme atoms.
func Plain(s string) Doc { return FromSegments([]api.ReviewSegment{{Text: &s}}) }

// FromSegments sizes segments as the composer always has: a citation, pull
// request or review comment is one chip, text is its grapheme clusters
// counted per segment, and anything else is nothing.
func FromSegments(segments []api.ReviewSegment) Doc {
	n := len(segments) // no more atoms than chips plus runes
	for _, s := range segments {
		if s.Text != nil {
			n += utf8.RuneCountInString(*s.Text)
		}
	}
	d := make(Doc, 0, n)
	for _, s := range segments {
		switch {
		case s.Citation != nil || s.PullRequest != nil || s.ReviewComment != nil:
			d = append(d, Atom{chip: &s})
		case s.Text != nil:
			for g := graphemes.FromString(*s.Text); g.Next(); {
				d = append(d, Atom{g: g.Value()})
			}
		}
	}
	return d
}

// Segments joins each run of graphemes into one text segment. An empty doc
// has no segments, but a non-nil slice.
func (d Doc) Segments() []api.ReviewSegment {
	out := []api.ReviewSegment{}
	for i := 0; i < len(d); {
		if d[i].chip != nil {
			out = append(out, *d[i].chip)
			i++
			continue
		}
		var text strings.Builder
		for ; i < len(d) && d[i].chip == nil; i++ {
			text.WriteString(d[i].g)
		}
		out = append(out, api.ReviewSegment{Text: new(text.String())})
	}
	return out
}

// String spells d with each chip as its label.
func (d Doc) String(label func(api.ReviewSegment) string) string {
	var b strings.Builder
	for _, a := range d {
		if a.chip != nil {
			b.WriteString(label(*a.chip))
		} else {
			b.WriteString(a.g)
		}
	}
	return b.String()
}

// Replace returns a new doc with d[start:end] replaced by insert. It always
// allocates, so an empty result is not nil and shares nothing with d.
func (d Doc) Replace(start, end int, insert Doc) Doc {
	out := make(Doc, 0, len(d)-(end-start)+len(insert))
	return append(append(append(out, d[:start]...), insert...), d[end:]...)
}

// cluster returns start, end and insert widened until the edit's result reads
// back from its segments unchanged: every run of text is the grapheme
// clusters FromSegments splits it into. It also returns the caret, after the
// inserted clusters and before any widening to the right, as the composer has
// always counted it.
//
// A cluster boundary depends only on the text before it and the one rune
// after, and that text never reaches back past an earlier boundary. So from
// the left the insert can join only the atom before start, and to the right
// the joined text re-clusters until a boundary falls on one of d's own.
func cluster(d Doc, start, end int, insert Doc) (int, int, Doc, int) {
	if start > 0 && d[start-1].chip == nil {
		start, insert = start-1, slices.Concat(d[start-1:start], insert)
	}
	insert = FromSegments(insert.Segments())
	caret := start + len(insert)
	if n := len(insert); n > 0 && insert[n-1].chip == nil {
		for w := 1; ; w *= 2 {
			hi := end
			for hi < min(end+w, len(d)) && d[hi].chip == nil {
				hi++
			}
			joined := Plain(slices.Concat(insert[n-1:], d[end:hi]).String(nil)) // no chips: hi stops at one
			// Walk the new boundaries c, after i clusters, and d's old ones o,
			// before d[k], to the first they share.
			c, i, o, k := 0, 0, len(insert[n-1].g), end
			for c != o {
				if c < o {
					c, i = c+len(joined[i].g), i+1
				} else {
					o, k = o+len(d[k].g), k+1
				}
			}
			// A boundary at the window's end is certain only at a chip or the
			// doc's end; otherwise the next rune decides it.
			if k < hi || hi == len(d) || d[hi].chip != nil {
				insert, end = slices.Concat(insert[:n-1], joined[:i]), k
				break
			}
		}
	}
	return start, end, insert, caret
}

// Same compares atom values. Chips compare as the composer compares
// segments: pull requests and review comments by value, citations by ID.
func Same(a, b Doc) bool {
	return slices.EqualFunc(a, b, func(x, y Atom) bool {
		if x.chip == nil || y.chip == nil {
			return x.chip == y.chip && x.g == y.g
		}
		p, q := x.chip, y.chip
		switch {
		case p.PullRequest != nil && q.PullRequest != nil:
			return reflect.DeepEqual(p.PullRequest, q.PullRequest)
		case p.ReviewComment != nil && q.ReviewComment != nil:
			return reflect.DeepEqual(p.ReviewComment, q.ReviewComment) // a chip holds its read by pointer
		}
		return p.Citation != nil && q.Citation != nil && p.Citation.ID == q.Citation.ID
	})
}
