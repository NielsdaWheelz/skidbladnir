// Package displaytext defines single-line rendering and the controls excluded from input fields.
package displaytext

import (
	"strings"
	"unicode"
)

// IsControl reports a terminal control, a bidi control, or a line or paragraph separator.
func IsControl(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
}

// ReplacedOnDisplay reports a control, format, line separator or paragraph separator.
func ReplacedOnDisplay(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// SingleLine replaces each such character with a space.
func SingleLine(text string) string {
	return strings.Map(func(r rune) rune {
		if ReplacedOnDisplay(r) {
			return ' '
		}
		return r
	}, text)
}
