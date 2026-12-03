package api

import (
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// A queue edit addresses the original run. An omitted collection preserves its contents.
type ReviewQueueEdit struct {
	Text             string                  `json:"text" required:"true"`
	Base             string                  `json:"base_sha256" required:"true"`
	Attachments      []ReviewAttachment      `json:"attachments,omitempty"`
	ThreadReferences []ReviewThreadReference `json:"threadReferences,omitempty"`
	Model            string                  `json:"model,omitempty"`
}

func (a ReviewAction) QueueEdit() (ReviewQueueEdit, error) {
	var edit ReviewQueueEdit
	raw, err := json.Marshal(a.Arguments)
	if err != nil {
		return edit, err
	}
	for _, value := range a.Arguments {
		if string(value) == "null" {
			return edit, errors.New("invalid queue edit")
		}
	}
	if err := strictjson.Decode(raw, &edit); err != nil {
		return edit, err
	}
	if !ValidUUID(a.TargetID) || !ValidSHA256(edit.Base) || !ValidPromptString(edit.Text) ||
		!ValidReviewThreadReferences(edit.Text, edit.ThreadReferences) || len(edit.Model) > 256 {
		return edit, errors.New("invalid queue edit")
	}
	return edit, nil
}
