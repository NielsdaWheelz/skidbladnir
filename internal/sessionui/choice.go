package sessionui

import (
	"slices"
	"strings"
)

func rankChoices[T any](query string, choices []T, label func(T) string) []T {
	fold := func(text string) string {
		return strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + ('a' - 'A')
			}
			return r
		}, text)
	}
	folded := fold(query)
	var buckets [5][]T
	queryRunes := []rune(folded)
	for _, choice := range choices {
		text := label(choice)
		value := fold(text)
		rank := -1
		switch {
		case text == query:
			rank = 0
		case value == folded:
			rank = 1
		case strings.HasPrefix(value, folded):
			rank = 2
		case strings.Contains(value, folded):
			rank = 3
		default:
			remaining := queryRunes
			for _, scalar := range value {
				if len(remaining) > 0 && scalar == remaining[0] {
					remaining = remaining[1:]
				}
			}
			if len(remaining) == 0 {
				rank = 4
			}
		}
		if rank >= 0 {
			buckets[rank] = append(buckets[rank], choice)
		}
	}
	return slices.Concat(buckets[:]...)
}

func containsWords(text string, words []string) bool {
	return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) })
}

// fieldSelection owns a highlight's identity, never the editable draft. Choice
// values include their domain action kind, so refresh cannot change its meaning.
type fieldSelection[T comparable] struct{ choice *T }

func (selection *fieldSelection[T]) cycle(choices []T, previous bool) {
	if len(choices) == 0 {
		selection.choice = nil
		return
	}
	_, index, _ := selection.current(choices)
	step := 1
	if previous {
		step = -1
		if index < 0 {
			index = 0
		}
	}
	selection.choice = &choices[(index+step+len(choices))%len(choices)]
}

func (selection *fieldSelection[T]) current(choices []T) (T, int, bool) {
	if selection.choice != nil {
		if index := slices.Index(choices, *selection.choice); index >= 0 {
			return choices[index], index, true
		}
	}
	var absent T
	return absent, -1, false
}

type slotKind uint8

const (
	pickSlot slotKind = iota
	textSlot
)

type barOption struct {
	key, label, refusal string
}

type slot struct {
	kind               slotKind
	label, placeholder string
	input              field
	query              string // last typed filter for text suggestions
	before             string // text to restore after the last suggestion
	selected           barOption
	stepped            bool
}

func (s *slot) filter() string {
	if s.kind == pickSlot {
		return s.input.text()
	}
	return s.query
}

func (s *slot) ranked(options []barOption) []barOption {
	return rankChoices(s.filter(), options, func(o barOption) string { return o.label })
}

func (s slot) index(options []barOption) int {
	return slices.IndexFunc(options, func(o barOption) bool { return o.key == s.selected.key })
}

func (s *slot) choose(o barOption) {
	if s.kind == textSlot {
		if s.selected.key == "" {
			s.before = s.input.text()
		}
		value := o.label
		if o.key == "" {
			value = s.before
		}
		s.input.replace(value)
	}
	s.selected = o
}

func (s *slot) cycle(options []barOption, previous bool) {
	choices := slices.DeleteFunc(s.ranked(options), func(o barOption) bool { return o.refusal != "" })
	if len(choices) == 0 {
		return
	}
	if s.kind == textSlot {
		choices = append(choices, barOption{})
	}
	i, step := s.index(choices), 1
	if previous {
		i, step = max(0, i), -1
	}
	s.choose(choices[(i+step+len(choices))%len(choices)])
}

func (s *slot) edited(options []barOption) {
	s.selected = barOption{}
	if s.kind == textSlot {
		s.query = s.input.text()
		return
	}
	for _, o := range s.ranked(options) {
		if o.refusal == "" {
			s.selected = o
			return
		}
	}
}
