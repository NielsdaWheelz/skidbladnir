// Package sessionselection owns the model and effort labels verified for one session sample.
package sessionselection

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// Selection has four states given by the independent presence of its labels.
type Selection struct {
	model  string
	effort string
}

func New(model, effort string) Selection {
	return Selection{model: label(model, 256), effort: label(effort, 32)}
}

func (s Selection) Model() string  { return s.model }
func (s Selection) Effort() string { return s.effort }

func label(text string, maxBytes int) string {
	if len(text) > maxBytes || !utf8.ValidString(text) ||
		strings.TrimSpace(text) == "" || strings.ContainsFunc(text, displaytext.IsControl) {
		return ""
	}
	return text
}

func (s Selection) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Model  string `json:"model,omitempty"`
		Effort string `json:"effort,omitempty"`
	}{s.model, s.effort})
}

func (s *Selection) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		*s = Selection{}
		return nil
	}
	read := func(name string) string {
		raw := fields[name]
		var text string
		if !utf8.Valid(raw) || json.Unmarshal(raw, &text) != nil {
			return ""
		}
		return text
	}
	*s = New(read("model"), read("effort"))
	return nil
}
