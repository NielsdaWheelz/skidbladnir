// Package nfc implements plain Unicode canonical composition.
package nfc

import (
	"slices"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Normalize implements plain UAX #15 NFC. Whole-string x/text v0.41
// normalization diverges twice: it composes across a backward-combining starter
// (ccc 0, so it blocks), turning "s\u1b35\u0329\u0301" into "\u015b\u1b35\u0329",
// and it inserts CGJ after 30 nonstarters for stream safety. Either would change
// stored labels. Scalar decomposition and pair composition reuse its Unicode
// tables; ordering and blocking follow UAX #15.
func Normalize(text string) string {
	type scalar struct {
		value rune
		class uint8
	}
	decomposed := make([]scalar, 0, len(text))
	for _, value := range text {
		for _, value := range norm.NFD.String(string(value)) {
			decomposed = append(decomposed, scalar{value, norm.NFD.PropertiesString(string(value)).CCC()})
		}
	}
	for start := 0; start < len(decomposed); {
		if decomposed[start].class == 0 {
			start++
			continue
		}
		end := start + 1
		for end < len(decomposed) && decomposed[end].class != 0 {
			end++
		}
		slices.SortStableFunc(decomposed[start:end], func(left, right scalar) int {
			return int(left.class) - int(right.class)
		})
		start = end
	}
	composed := make([]rune, 0, len(decomposed))
	starter := -1
	var blockingClass uint8
	for _, value := range decomposed {
		if starter >= 0 && (blockingClass == 0 || blockingClass < value.class) {
			pair := norm.NFC.String(string(composed[starter]) + string(value.value))
			combined, size := utf8.DecodeRuneInString(pair)
			if size == len(pair) {
				composed[starter] = combined
				continue
			}
		}
		if value.class == 0 {
			starter = len(composed)
		}
		composed = append(composed, value.value)
		blockingClass = value.class
	}
	return string(composed)
}
