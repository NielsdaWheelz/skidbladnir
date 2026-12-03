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
)

// ReviewAttachment identifies exact bytes owned by the execution host. Name is
// a display label. It is never a path or a request for the model to read a file.
type ReviewAttachment struct {
	Kind      string `json:"kind"`
	MediaType string `json:"mediaType"`
	Name      string `json:"name"`
	Length    int    `json:"length"`
	SHA256    string `json:"sha256"`
}

type ReviewAttachmentManifest struct {
	Target     ReviewTarget     `json:"target"`
	Epoch      string           `json:"epoch"`
	Attachment ReviewAttachment `json:"attachment"`
}

// ReviewAttachmentSource points to a sealed part of a confirmed recalled note.
type ReviewAttachmentSource struct {
	Action string `json:"action"`
	Index  int    `json:"index" required:"true"`
}

type ReviewAttachmentStage struct {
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

func (a ReviewAttachment) Valid(provider string) bool {
	if a.Name == "" || len(a.Name) > 255 || !utf8.ValidString(a.Name) || a.Name == "." || a.Name == ".." ||
		strings.ContainsAny(a.Name, `/\`) || strings.ContainsFunc(a.Name, unicode.IsControl) ||
		a.Length <= 0 || !ValidSHA256(a.SHA256) {
		return false
	}
	switch a.Kind {
	case "image":
		switch a.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			return strings.EqualFold(provider, "Codex") && a.Length <= ReviewImageLimit ||
				strings.EqualFold(provider, "Claude") && a.Length <= ReviewClaudeMediaLimit
		}
	case "document":
		return strings.EqualFold(provider, "Claude") && a.MediaType == "application/pdf" && a.Length <= ReviewClaudeMediaLimit
	}
	return false
}
