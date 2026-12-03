package api

// An archived prompt link changes only the words in the parked main editor.
type ArchivedDraft struct {
	Conversation ReviewConversation `json:"conversation"`
	Version      string             `json:"version"`
	Title        string             `json:"title,omitempty"`
	Text         string             `json:"text"`
	HasContent   bool               `json:"hasContent"`
}

type ArchivedDraftEdit struct {
	Version string `json:"version"`
	Text    string `json:"text"`
}

func (e ArchivedDraftEdit) Valid() bool {
	return ValidSHA256(e.Version) && ValidPromptString(e.Text) && TrimPromptText(e.Text) != "" && PromptTextLength(e.Text) <= 8000
}
