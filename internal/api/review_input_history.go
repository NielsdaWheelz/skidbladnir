package api

const ReviewInputHistoryPath = "/v1/review-input-history"
const ReviewInputHistoryCapability = "review-input-history/1"
const ReviewInputHistoryQueryLimit = 4096

type ReviewInputHistoryQuery struct {
	SessionProtocol string       `json:"sessionProtocol"`
	Target          ReviewTarget `json:"target"`
	Epoch           string       `json:"epoch"`
	Scope           string       `json:"scope,omitempty"`
	Query           string       `json:"query" required:"true"`
}

type ReviewInputHistoryEntry struct {
	Text        string `json:"text"`
	Unavailable string `json:"unavailable,omitempty"`
}

type ReviewInputHistory struct {
	Entries []ReviewInputHistoryEntry `json:"entries"`
	More    bool                      `json:"more,omitempty"`
}

type ReviewDraftReplacement struct {
	Conversation     ReviewConversation `json:"conversation"`
	Epoch            string             `json:"epoch"`
	EditorID         string             `json:"editorId"`
	ExpectedRevision int64              `json:"expectedRevision"`
	Start            *int               `json:"start,omitempty"`
	End              int                `json:"end" required:"true"`
	Text             string             `json:"text"`
}
