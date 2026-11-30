// Package displaytext defines the controls excluded from single-line input fields.
package displaytext

import "unicode"

// IsControl reports a terminal control, a bidi control, or a line or paragraph separator.
func IsControl(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
}
