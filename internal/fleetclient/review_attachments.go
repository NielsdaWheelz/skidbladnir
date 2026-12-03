package fleetclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

type ReviewAttachmentFile struct {
	Descriptor api.ReviewAttachment
	file       *os.File
}

// OpenReviewAttachment opens a local user-selected file. Upload never passes
// the filename's directory, and the final host verifies the byte digest.
func OpenReviewAttachment(path, kind string) (*ReviewAttachmentFile, error) {
	if kind != "image" && kind != "document" && kind != "file" {
		return nil, Failed("invalid_attachment", "not_sent").Error
	}
	return openAttachment(path, kind)
}

func OpenQuestionAttachment(path string) (*ReviewAttachmentFile, error) {
	return openAttachment(path, "question")
}

func openAttachment(path, kind string) (*ReviewAttachmentFile, error) {
	var limit int64
	switch kind {
	case "question", "file":
		limit = api.QuestionFileLimit
	case "image":
		limit = api.ReviewImageLimit
	case "document":
		limit = api.ReviewClaudeMediaLimit
	default:
		return nil, Failed("invalid_attachment", "not_sent").Error
	}
	before, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, Failed("invalid_attachment", "not_sent").Error
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return nil, Failed("invalid_attachment", "not_sent").Error
	}
	var header [512]byte
	n, err := file.ReadAt(header[:], 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	a := api.ReviewAttachment{
		Kind: kind, MediaType: http.DetectContentType(header[:n]), Name: filepath.Base(path),
		Length: int(info.Size()),
	}
	if kind == "file" || kind == "question" {
		a.Kind = "file"
		if kind == "question" && strings.HasPrefix(a.MediaType, "image/") {
			a.Kind = "image"
		} else {
			a.MediaType = "application/octet-stream"
		}
	}
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))
	if err != nil {
		return nil, err
	}
	if size != info.Size() {
		return nil, Failed("attachment_changed", "not_sent").Error
	}
	a.SHA256 = hex.EncodeToString(hash.Sum(nil))
	if kind == "question" && !a.ValidQuestionFile() || kind != "question" && !a.Valid("Codex") && !a.Valid("Claude") {
		return nil, Failed("invalid_attachment", "not_sent").Error
	}
	ok = true
	return &ReviewAttachmentFile{Descriptor: a, file: file}, nil
}

func (file *ReviewAttachmentFile) Close() error { return file.file.Close() }

// Snapshot seals the verified selection from the open file for private draft custody.
func (file *ReviewAttachmentFile) Snapshot(path string) (*ReviewAttachmentFile, error) {
	if err := privatefile.WriteStream(path, func(w io.Writer) error {
		hash := sha256.New()
		length := int64(file.Descriptor.Length)
		n, err := io.Copy(io.MultiWriter(w, hash), io.NewSectionReader(file.file, 0, length))
		if err != nil {
			return err
		}
		if n != length || hex.EncodeToString(hash.Sum(nil)) != file.Descriptor.SHA256 {
			return Failed("attachment_changed", "not_sent").Error
		}
		return nil
	}); err != nil {
		return nil, err
	}
	sealed, err := privatefile.Open(path)
	if err != nil {
		return nil, err
	}
	return &ReviewAttachmentFile{Descriptor: file.Descriptor, file: sealed}, nil
}

func (client *Client) UploadReviewAttachment(ctx context.Context, target api.ReviewTarget, epoch, action string, index int, file *ReviewAttachmentFile) error {
	return client.uploadAttachment(ctx, target, epoch, action, "", index, file)
}

func (client *Client) UploadQuestionAttachment(ctx context.Context, target api.ReviewTarget, epoch, action, interaction string, index int, file *ReviewAttachmentFile) error {
	if !api.ValidUUID(interaction) || index >= api.QuestionAttachmentCount {
		return Failed("invalid_attachment", "not_sent").Error
	}
	return client.uploadAttachment(ctx, target, epoch, action, interaction, index, file)
}

func (client *Client) uploadAttachment(ctx context.Context, target api.ReviewTarget, epoch, action, interaction string, index int, file *ReviewAttachmentFile) error {
	attachment := file.Descriptor
	if !api.ValidUUID(action) || !api.ValidUUID(epoch) || index < 0 || index >= api.ReviewAttachmentCount ||
		!(api.ReviewAttachmentManifest{Target: target, Attachment: attachment, InteractionID: interaction}).ValidPart() {
		return Failed("invalid_attachment", "not_sent").Error
	}
	in := api.ReviewAttachmentStage{
		InteractionID: interaction, SessionProtocol: api.ManagedSessionProtocol,
		Target:     target,
		Epoch:      epoch,
		Attachment: attachment,
	}
	path := "/v1/review-input/" + action + "/attachments/" + strconv.Itoa(index) + "?offset="
	var buffer [api.ReviewPageSize]byte
	for offset := 0; offset < attachment.Length; {
		page := buffer[:min(len(buffer), attachment.Length-offset)]
		if _, err := file.file.ReadAt(page, int64(offset)); err != nil {
			return Failed("attachment_changed", "not_sent").Error
		}
		in.Page = base64.StdEncoding.EncodeToString(page)
		var out api.ReviewContextProgress
		if err := client.Review(ctx, target.Session.Machine, http.MethodPut, path+strconv.Itoa(offset), in, &out); err != nil {
			return err
		}
		offset += len(page)
		if out.NextOffset < offset || out.NextOffset > attachment.Length ||
			out.Sealed != (out.NextOffset == attachment.Length) ||
			!out.Sealed && out.NextOffset%api.ReviewPageSize != 0 {
			return Failed("attachment_progress_invalid", "not_sent").Error
		}
	}
	return nil
}

// StageRecalledAttachment puts an exact retained part under a new action.
func (client *Client) StageRecalledAttachment(ctx context.Context, target api.ReviewTarget, epoch, action string, index int, attachment api.ReviewAttachment, source api.ReviewAttachmentSource) error {
	path := "/v1/review-input/" + action + "/attachments/" + strconv.Itoa(index)
	in := api.ReviewAttachmentStage{
		SessionProtocol: api.ManagedSessionProtocol, Target: target, Epoch: epoch,
		Attachment: attachment, Source: &source,
	}
	var out api.ReviewContextProgress
	if err := client.Review(ctx, target.Session.Machine, http.MethodPut, path, in, &out); err != nil {
		return err
	}
	if !out.Sealed || out.NextOffset != attachment.Length {
		return Failed("protocol_error", "not_sent").Error
	}
	return nil
}
