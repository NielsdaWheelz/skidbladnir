package api

import (
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// A provider turn's text uses ECMAScript string length after trimming.
const PromptTextLimit = 120_000

// A citation can carry its selected text and the same bytes in its source anchors.
// The worker also receives the expanded provider text beside those source segments.
const PromptWireLimit = 3*6*PromptTextLimit + RequestBodyLimit

// The private command includes the admitted input and its independently bounded source record.
const PromptWorkerWireLimit = 2*PromptWireLimit + RequestBodyLimit

// Pages and editor results may include several copies of the bounded prompt.
const PromptResponseLimit = 5*6*PromptTextLimit + RequestBodyLimit

// Recovery returns the admitted input, the sealed citations and the original editable source.
const ReviewDeliveryResponseLimit = 3*PromptWireLimit + RequestBodyLimit

func promptSpace(r rune) bool {
	return r == '\uFEFF' || r != '\u0085' && unicode.IsSpace(r)
}

func TrimPromptText(text string) string {
	return strings.TrimFunc(text, promptSpace)
}

func PromptTextLength(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

func ValidPromptString(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func ValidPromptText(text string) bool {
	return ValidPromptString(text) && PromptTextLength(TrimPromptText(text)) <= PromptTextLimit
}

// Keep the exact bytes of existing requests. A newly supported over-length
// draft may discard its surrounding whitespace before JSON encoding.
func FitPromptText(text string) string {
	if PromptTextLength(text) > PromptTextLimit {
		return TrimPromptText(text)
	}
	return text
}
