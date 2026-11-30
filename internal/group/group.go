// Package group owns canonical session group labels and their display order.
package group

import (
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/nfc"
)

var ErrInvalid = errors.New("use 1–64 nfc characters; only interior ordinary spaces, without display controls.")

// Label is canonical text; its zero value is unassigned.
type Label struct{ text string }

// DecodeMetadata preserves tmux's existing projection: invalid or absent local
// group metadata means unassigned, never an inherited global membership.
func DecodeMetadata(encoded string) Label {
	if encoded == "" || len(encoded) > 342 {
		return Label{}
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || base64.RawURLEncoding.EncodeToString(decoded) != encoded {
		return Label{}
	}
	label, err := Parse(string(decoded))
	if err != nil {
		return Label{}
	}
	return label
}

func Parse(text string) (Label, error) {
	if text == "" {
		return Label{}, nil
	}
	if !utf8.ValidString(text) || len(text) > 256 || utf8.RuneCountInString(text) > 64 ||
		nfc.Normalize(text) != text || text[0] == ' ' || text[len(text)-1] == ' ' {
		return Label{}, ErrInvalid
	}
	for _, value := range text {
		if value <= 0x1f || value >= 0x7f && value <= 0x9f || value == 0x061c ||
			value >= 0x200e && value <= 0x200f || value >= 0x2028 && value <= 0x202e ||
			value >= 0x2066 && value <= 0x2069 || value == 0xa0 || value == 0x1680 ||
			value >= 0x2000 && value <= 0x200a || value == 0x202f || value == 0x205f || value == 0x3000 {
			return Label{}, ErrInvalid
		}
	}
	return Label{text: text}, nil
}

func ParseDraft(text string) (Label, error) {
	if !utf8.ValidString(text) {
		return Label{}, ErrInvalid
	}
	return Parse(nfc.Normalize(text))
}

func (label Label) String() string     { return label.text }
func (label Label) IsUnassigned() bool { return label.text == "" }

func Compare(left, right Label) int {
	if left.IsUnassigned() && !right.IsUnassigned() {
		return 1
	}
	if !left.IsUnassigned() && right.IsUnassigned() {
		return -1
	}
	for index := 0; index < min(len(left.text), len(right.text)); index++ {
		a, b := left.text[index], right.text[index]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
	}
	if len(left.text) < len(right.text) {
		return -1
	}
	if len(left.text) > len(right.text) {
		return 1
	}
	return strings.Compare(left.text, right.text)
}
