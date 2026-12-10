package api

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const (
	ReviewAttachmentsCapability = "review-attachments/2"
	ReviewAttachmentCount       = 100
	ReviewImageLimit            = 10 << 20
	ReviewImagesTotalLimit      = 80 << 20
	ReviewClaudeMediaLimit      = 32 << 20 // Native media staging, before SDK encoding.
	QuestionAttachmentCount     = ReviewAttachmentCount
	QuestionImageLimit          = ReviewImageLimit
	QuestionImagesTotalLimit    = ReviewImagesTotalLimit
	ReviewFileLimit             = 50 << 20
	QuestionFileLimit           = ReviewFileLimit
	// Worst-case JSON escaping for the answer, names, MIME types, and window provenance.
	QuestionAnswerWireLimit = 6*(ReviewTextLimit+QuestionAttachmentCount*(255+255+128)) +
		12*QuestionAttachmentCount*(255+1000) + RequestBodyLimit
)

// CapturedWindow describes only the selected image. A title or app name may be unavailable.
type CapturedWindow struct {
	AppName     string `json:"appName,omitempty"`
	WindowTitle string `json:"windowTitle,omitempty"`
}

// ReviewAttachment identifies exact bytes owned by the execution host. Name is
// a basename. Only the execution host supplies a path to the provider.
type ReviewAttachment struct {
	Kind      string         `json:"kind"`
	MediaType string         `json:"mediaType"`
	Name      string         `json:"name"`
	Length    int            `json:"length"`
	SHA256    string         `json:"sha256"`
	Window    CapturedWindow `json:"window,omitzero"`
	// A true value records inspected animation. An absent value makes no claim.
	Animated bool `json:"animated,omitempty"`
}

type ReviewAttachmentManifest struct {
	InteractionID string              `json:"interactionId,omitempty"`
	Question      *AttachmentQuestion `json:"question,omitempty"`
	Target        ReviewTarget        `json:"target"`
	Epoch         string              `json:"epoch"`
	Attachment    ReviewAttachment    `json:"attachment"`
}

// ReviewAttachmentSource identifies a part restored to the draft by a withdrawal or prompt edit.
type ReviewAttachmentSource struct {
	Queue  bool   `json:"queue,omitempty"`
	Edit   string `json:"edit,omitempty"`
	Action string `json:"action"`
	Index  int    `json:"index" required:"true"`
}

type ReviewAttachmentStage struct {
	InteractionID   string                  `json:"interactionId,omitempty"`
	Question        *AttachmentQuestion     `json:"question,omitempty"`
	Source          *ReviewAttachmentSource `json:"source,omitempty"`
	SessionProtocol string                  `json:"sessionProtocol"`
	Target          ReviewTarget            `json:"target"`
	Epoch           string                  `json:"epoch"`
	Attachment      ReviewAttachment        `json:"attachment"`
	Page            string                  `json:"page"`
}

func (s *ReviewAttachmentStage) UnmarshalJSON(data []byte) error {
	type wire ReviewAttachmentStage
	var stage wire
	if err := strictjson.Decode(data, &stage); err != nil {
		return err
	}
	if stage.Question != nil && !(ReviewAttachmentManifest{
		InteractionID: stage.InteractionID, Question: stage.Question, Attachment: stage.Attachment,
	}).ValidPart() {
		return errRequests
	}
	*s = ReviewAttachmentStage(stage)
	return nil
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
	if a.Animated && (a.Kind != "image" || a.MediaType != "image/gif" && a.MediaType != "image/png" && a.MediaType != "image/webp") {
		return false
	}
	if w := a.Window; w != (CapturedWindow{}) && (a.Kind != "image" ||
		!utf8.ValidString(w.AppName) || !utf8.ValidString(w.WindowTitle) ||
		utf8.RuneCountInString(w.AppName) > 255 || utf8.RuneCountInString(w.WindowTitle) > 1000) {
		return false
	}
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
	if m.Question != nil {
		return m.InteractionID == "" && m.Question.Valid() && m.Attachment.ValidQuestionFile()
	}
	if m.InteractionID != "" {
		return ValidUUID(m.InteractionID) && m.Attachment.ValidQuestionFile()
	}
	return m.Attachment.Valid(m.Target.Foreground.Provider)
}

func (a ReviewAttachment) Valid(provider string) bool {
	if !a.validNameAndDigest() || a.Animated && strings.EqualFold(provider, "Codex") {
		return false
	}
	switch a.Kind {
	case "image":
		if strings.EqualFold(provider, "Antigravity") {
			return a.MediaType == "image/png" && !a.Animated && a.Length <= ReviewImageLimit
		}
		switch a.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			return a.Length <= ReviewImageLimit && (strings.EqualFold(provider, "Codex") || strings.EqualFold(provider, "Claude"))
		}
	case "file":
		return (strings.EqualFold(provider, "Codex") || strings.EqualFold(provider, "Claude")) &&
			a.MediaType == "application/octet-stream" && a.Length <= ReviewFileLimit
	case "document":
		return strings.EqualFold(provider, "Claude") && a.MediaType == "application/pdf" && a.Length <= ReviewClaudeMediaLimit
	}
	return false
}

// ReviewAttachmentLimitError checks the complete ordinary selection, including
// restored descriptors. File contents travel by host path and use no inline bytes.
func ReviewAttachmentLimitError(provider string, parts []ReviewAttachment) string {
	if len(parts) > ReviewAttachmentCount {
		return "up to 100 attachments per message"
	}
	var images, inline int64
	for _, part := range parts {
		switch part.Kind {
		case "image":
			if part.Animated && strings.EqualFold(provider, "Codex") {
				return "codex flattens this animation · reattach as a file to keep every frame"
			}
			if part.Length > ReviewImageLimit {
				return "each native image must be 10 MiB or smaller"
			}
			images += int64(part.Length)
			inline += int64(part.Length)
		case "document":
			inline += int64(part.Length)
		case "file":
			if part.Length > ReviewFileLimit {
				return "each supplied file must be 50 MiB or smaller"
			}
		}
		if images > ReviewImagesTotalLimit {
			return "native images must total 80 MiB or less"
		}
		if strings.EqualFold(provider, "Claude") && inline > ReviewClaudeMediaLimit {
			return "native images and PDFs exceed the 32 MiB Claude staging limit"
		}
	}
	return ""
}

// Native queue receipts echo encoded images in Codex. Claude and Antigravity
// carry their offered native image routes inline.
func ReviewAttachmentFrameLimit(provider, operation string) int {
	switch {
	case strings.EqualFold(provider, "Claude"):
		return 16 << 20
	case strings.EqualFold(provider, "Antigravity") && operation == "send":
		return 16 << 20
	case strings.EqualFold(provider, "Codex") && operation == "queue":
		return 4 << 20
	default:
		return 0
	}
}

// Media alone can rule out a selection before upload. The worker checks the
// complete encoded frame with resolved references, file paths and provider text.
func ReviewAttachmentFitsFrame(provider, operation string, parts []ReviewAttachment) bool {
	limit := ReviewAttachmentFrameLimit(provider, operation)
	if limit == 0 {
		return true
	}
	encoded := 0
	for _, part := range parts {
		if part.Kind == "file" {
			continue
		}
		if part.Length > limit || part.Length < 0 {
			return false
		}
		encoded += 4 * ((part.Length + 2) / 3)
		if encoded >= limit {
			return false
		}
	}
	return true
}

type ReviewAttachmentLimits struct {
	Operation            string `json:"operation"`
	MaxCount             int    `json:"maxCount"`
	MaxImageBytes        int    `json:"maxImageBytes,omitempty"`
	MaxTotalImageBytes   int    `json:"maxTotalImageBytes,omitempty"`
	MaxFileBytes         int    `json:"maxFileBytes,omitempty"`
	MaxEncodedFrameBytes int    `json:"maxEncodedFrameBytes,omitempty"`
}

func OfferedAttachmentLimits(provider string, types map[string][]string) []ReviewAttachmentLimits {
	var limits []ReviewAttachmentLimits
	for _, operation := range []string{"send", "steer", "queue"} {
		media := types[operation]
		if len(media) == 0 {
			continue
		}
		row := ReviewAttachmentLimits{Operation: operation, MaxCount: ReviewAttachmentCount}
		for _, mime := range media {
			if strings.HasPrefix(mime, "image/") {
				row.MaxImageBytes, row.MaxTotalImageBytes = ReviewImageLimit, ReviewImagesTotalLimit
				break
			}
		}
		if slices.Contains(media, "application/octet-stream") {
			row.MaxFileBytes = ReviewFileLimit
		}
		if row.MaxImageBytes != 0 || slices.Contains(media, "application/pdf") {
			row.MaxEncodedFrameBytes = ReviewAttachmentFrameLimit(provider, operation)
		}
		limits = append(limits, row)
	}
	return limits
}
