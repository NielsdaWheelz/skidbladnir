package api

const ReviewFocusPath = "/v1/review-focus"

// ReviewFocusReport is an interactive view's observation of an exact managed root.
type ReviewFocusReport struct {
	SessionProtocol string       `json:"sessionProtocol"`
	Target          ReviewTarget `json:"target" required:"true"`
	Epoch           string       `json:"epoch"`
	Viewer          string       `json:"viewer"`
	Sequence        int64        `json:"sequence" required:"true"`
	Focus           string       `json:"focus"`
}
