package sessionui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func rankChoices[T any](query string, choices []T, label func(T) string) []T {
	fold := func(text string) string {
		bytes := []byte(text)
		for index, value := range bytes {
			if value >= 'A' && value <= 'Z' {
				bytes[index] += 'a' - 'A'
			}
		}
		return string(bytes)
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
	parent              api.ParentEndpoint
}

type slot struct {
	kind               slotKind
	label, placeholder string
	text               string
	caret              int
	query              string // last typed filter, unchanged while cycling suggestions
	before             string // text to restore after the last suggestion
	selected           barOption
	set                bool
}

func (s *slot) ranked(options []barOption) []barOption {
	return rankChoices(s.query, options, func(o barOption) string { return o.label })
}

func (s slot) index(options []barOption) int {
	return slices.IndexFunc(options, func(o barOption) bool { return o.key == s.selected.key && o.parent == s.selected.parent })
}

func (s *slot) choose(o barOption) {
	if o.refusal != "" {
		return
	}
	if s.kind == textSlot {
		if s.selected.key == "" {
			s.before = s.text
		}
		s.text = o.label
		if o.key == "" {
			s.text = s.before
		}
		s.caret = utf8.RuneCountInString(s.text)
	}
	s.selected, s.set = o, true
}

func (q *question) edit(pressed, insert string, facts barFacts) {
	if len(q.slots) == 0 {
		return
	}
	s := &q.slots[q.focus]
	delta := 1
	switch pressed {
	case "left", "up", "shift+tab":
		delta = -1
	}
	switch pressed {
	case "tab", "shift+tab":
		q.focus = (q.focus + delta + len(q.slots)) % len(q.slots)
		return
	case "left", "right", "up", "down":
		horizontal := pressed == "left" || pressed == "right"
		if horizontal && s.kind == textSlot {
			s.caret = max(0, min(s.caret+delta, utf8.RuneCountInString(s.text)))
			return
		}
		if !horizontal && s.kind == pickSlot {
			return
		}
		choices := slices.DeleteFunc(s.ranked(facts.options), func(o barOption) bool { return o.refusal != "" })
		if len(choices) == 0 {
			return
		}
		if s.kind == textSlot {
			choices = append(choices, barOption{})
		}
		i := s.index(choices)
		if i < 0 && delta < 0 {
			i = 0
		}
		s.choose(choices[(i+delta+len(choices))%len(choices)])
		return
	}
	value := s.text
	if s.kind == pickSlot {
		value = s.query
	}
	runes := []rune(value)
	start, end := s.caret, s.caret
	switch pressed {
	case "backspace":
		start = max(0, start-1)
	case "ctrl+w":
		for start > 0 && unicode.IsSpace(runes[start-1]) {
			start--
		}
		for start > 0 && !unicode.IsSpace(runes[start-1]) {
			start--
		}
	case "ctrl+u":
		start, end = 0, len(runes)
	default:
		if insert == "" {
			return
		}
	}
	edited := string(runes[:start]) + insert + string(runes[end:])
	if edited == value {
		return
	}
	s.query = edited
	s.caret, s.selected, s.set = start+utf8.RuneCountInString(insert), barOption{}, true
	if s.kind == textSlot {
		s.text = s.query
		return
	}
	for _, o := range s.ranked(facts.options) {
		if o.refusal == "" {
			s.choose(o)
			break
		}
	}
}
