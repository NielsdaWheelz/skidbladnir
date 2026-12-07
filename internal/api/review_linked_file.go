package api

const ReviewLinkedFileCapability = "review-linked-file/1"

// Destination comes from the host's retained source. A client selects only the revision and index.
type LinkedFileLink struct {
	Index        int    `json:"index"`
	Label        string `json:"label"`
	ItemRevision string `json:"itemRevision"`
	Destination  string `json:"destination,omitempty"`
}

type LinkedFileSelection struct {
	ItemRevision string `json:"itemRevision"`
	LinkIndex    int    `json:"linkIndex" required:"true"`
	OpenTarget   string `json:"openTarget,omitempty"`
	FileRevision string `json:"fileRevision,omitempty"`
	Cursor       string `json:"cursor,omitempty"`
}

func (s LinkedFileSelection) Valid() bool {
	return ValidSHA256(s.ItemRevision) && s.LinkIndex >= 0 &&
		(s.OpenTarget == "" || ValidSHA256(s.OpenTarget)) &&
		(s.Cursor == "" && s.FileRevision == "" ||
			s.OpenTarget != "" && s.Cursor != "" && len(s.Cursor) <= 128 && ValidSHA256(s.FileRevision))
}

// The first response contains only the machine, resolved display path and selection digest.
// FileRevision identifies the original bytes. SHA256 and Length identify the returned representation.
type LinkedFilePage struct {
	Machine      string `json:"machine"`
	DisplayPath  string `json:"displayPath"`
	OpenTarget   string `json:"openTarget"`
	FileRevision string `json:"fileRevision,omitempty"`
	Kind         string `json:"kind,omitempty"`
	MIMEType     string `json:"mimeType,omitempty"`
	Length       int64  `json:"length,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Cursor       string `json:"cursor,omitempty"`
	Data         []byte `json:"data,omitempty"`
}
