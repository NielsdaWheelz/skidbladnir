package api

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	ReviewAttachmentsCapability = "review-attachments/1"
	ReviewAttachmentCount       = RequestBodyLimit / 128
	ReviewImageLimit            = 1 << 30 // Codex's native local image input limit.
	ReviewClaudeMediaLimit      = 32 << 20
	ReviewFileCount             = 100
	QuestionAttachmentCount     = ReviewFileCount
	QuestionImageLimit          = 10 << 20
	QuestionImagesTotalLimit    = 80 << 20
	ReviewFileLimit             = 50 << 20
	QuestionFileLimit           = ReviewFileLimit
	// Worst-case JSON escaping for the answer, 100 names and MIME types, and their descriptors.
	QuestionAnswerWireLimit = 6*(ReviewTextLimit+QuestionAttachmentCount*(255+255+128)) + RequestBodyLimit
)

// ReviewAttachment identifies exact bytes owned by the execution host. Name is
// a basename. Only the execution host supplies a path to the provider.
type ReviewAttachment struct {
	Kind      string `json:"kind"`
	MediaType string `json:"mediaType"`
	Name      string `json:"name"`
	Length    int    `json:"length"`
	SHA256    string `json:"sha256"`
}

type ReviewAttachmentManifest struct {
	InteractionID string           `json:"interactionId,omitempty"`
	Target        ReviewTarget     `json:"target"`
	Epoch         string           `json:"epoch"`
	Attachment    ReviewAttachment `json:"attachment"`
}

// ReviewAttachmentSource identifies a part restored to the draft by a withdrawal or prompt edit.
type ReviewAttachmentSource struct {
	Edit   string `json:"edit,omitempty"`
	Action string `json:"action"`
	Index  int    `json:"index" required:"true"`
}

type ReviewAttachmentStage struct {
	InteractionID   string                  `json:"interactionId,omitempty"`
	Source          *ReviewAttachmentSource `json:"source,omitempty"`
	SessionProtocol string                  `json:"sessionProtocol"`
	Target          ReviewTarget            `json:"target"`
	Epoch           string                  `json:"epoch"`
	Attachment      ReviewAttachment        `json:"attachment"`
	Page            string                  `json:"page"`
}

func ReviewAttachmentOperation(mode, root string, fresh bool) string {
	if mode == "queue" || fresh {
		return "queue"
	}
	if root != "" {
		return "steer"
	}
	return "send"
}

func (a ReviewAttachment) validNameAndDigest() bool {
	if a.Name == "" || len(a.Name) > 255 || !utf8.ValidString(a.Name) || a.Name == "." || a.Name == ".." ||
		strings.ContainsAny(a.Name, `/\`) || strings.ContainsFunc(a.Name, unicode.IsControl) ||
		a.Length <= 0 || !ValidSHA256(a.SHA256) {
		return false
	}
	return true
}

// Question files travel as host paths for the selected question.
func (a ReviewAttachment) ValidQuestionFile() bool {
	if !a.validNameAndDigest() || a.MediaType == "" || len(a.MediaType) > 255 || strings.ContainsFunc(a.MediaType, unicode.IsControl) {
		return false
	}
	if strings.HasPrefix(a.MediaType, "image/") {
		return a.Kind == "image" && a.Length <= QuestionImageLimit
	}
	return a.Kind == "file" && a.Length <= QuestionFileLimit
}

func (m ReviewAttachmentManifest) ValidPart() bool {
	if m.InteractionID != "" {
		return ValidUUID(m.InteractionID) && m.Attachment.ValidQuestionFile()
	}
	return m.Attachment.Valid(m.Target.Foreground.Provider)
}

func (a ReviewAttachment) Valid(provider string) bool {
	if !a.validNameAndDigest() {
		return false
	}
	switch a.Kind {
	case "image":
		switch a.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			return strings.EqualFold(provider, "Codex") && a.Length <= ReviewImageLimit ||
				strings.EqualFold(provider, "Claude") && a.Length <= ReviewClaudeMediaLimit
		}
	case "file":
		return (strings.EqualFold(provider, "Codex") || strings.EqualFold(provider, "Claude")) &&
			a.MediaType == "application/octet-stream" && a.Length <= ReviewFileLimit
	case "document":
		return strings.EqualFold(provider, "Claude") && a.MediaType == "application/pdf" && a.Length <= ReviewClaudeMediaLimit
	}
	return false
}
