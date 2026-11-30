// Package group owns canonical session group labels and their display order.
package group

import (
	"encoding/base64"
	"errors"
	"unicode"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/nfc"
	"github.com/NielsdaWheelz/skidbladnir/internal/textorder"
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
		if displaytext.IsControl(value) || value != ' ' && unicode.IsSpace(value) {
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

func (label Label) MarshalText() ([]byte, error) { return []byte(label.text), nil }
func (label Label) String() string               { return label.text }
func (label Label) IsUnassigned() bool           { return label.text == "" }

func Compare(left, right Label) int {
	if left.IsUnassigned() && !right.IsUnassigned() {
		return 1
	}
	if !left.IsUnassigned() && right.IsUnassigned() {
		return -1
	}
	return textorder.Compare(left.text, right.text)
}
