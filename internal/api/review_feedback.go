package api

const ReviewFeedbackPath = "/v1/review-feedback"
const ReviewFeedbackReportLimit = 32 << 10
const ReviewFeedbackCapability = "review-feedback/1"
const ReviewFeedbackLogsCapability = "review-feedback-logs/1"

// Codex bounds the decoded archive to 200 MiB. Allow room for deflate
// and the ZIP directory while keeping the binary transport bounded.
const ReviewFeedbackArchiveLimit = 202 << 20

type ReviewFeedbackRequest struct {
	SessionProtocol string       `json:"sessionProtocol"`
	Target          ReviewTarget `json:"target"`
	Epoch           string       `json:"epoch"`
	Report          string       `json:"report,omitempty"`
	IncludeLogs     *bool        `json:"includeLogs"`
}
