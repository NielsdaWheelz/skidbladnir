package api

const ReviewTranscriptPath = "/v1/review-transcript"
const ReviewTranscriptPartial = "Skid-Transcript-Partial"
const ReviewTranscriptLastResponse = "last-response"

type ReviewTranscriptRequest struct {
	Epoch        string              `json:"epoch,omitempty"`
	Target       Target              `json:"target"`
	Conversation *ReviewConversation `json:"conversation,omitempty"`
	WorkID       string              `json:"workId,omitempty"`
	Mode         string              `json:"mode,omitempty"`
}
