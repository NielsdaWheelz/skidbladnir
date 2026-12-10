package sessionui

import (
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

// groupChoice distinguishes literal acceptance from an observed suggestion.
// The zero label is the explicit unassigned action, never a named suggestion.
type groupChoice struct {
	label   group.Label
	literal bool
}

// groupChoices derives typing assistance from the current draft and inventory.
// Stored equality stays exact; only matching folds ASCII letters.
func groupChoices(draft string, observed []group.Label) []groupChoice {
	canonical, err := group.ParseDraft(draft)
	query := draft
	if err == nil {
		query = canonical.String()
	}
	choices := make([]groupChoice, 0, len(observed)+2)
	for _, label := range rankChoices(query, observed, group.Label.String) {
		if !label.IsUnassigned() {
			choices = append(choices, groupChoice{label: label})
		}
	}
	if err == nil && !canonical.IsUnassigned() && !slices.Contains(observed, canonical) {
		choices = append(choices, groupChoice{label: canonical, literal: true})
	}
	return append(choices, groupChoice{})
}
