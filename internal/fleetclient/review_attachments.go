package fleetclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (client *Client) stageQueueParts(ctx context.Context, ref Reference, request Request, view ManagedView, action *api.ReviewAction) error {
	if action.Operation != "queue.edit" || action.Arguments["attachments"] != nil {
		return Failed("invalid_input", "not_sent").Error
	}
	edit, err := action.QueueEdit()
	if err != nil {
		return Failed("invalid_input", "not_sent").Error
	}
	t := *view.Target
	request.WorkID, request.Epoch = action.TargetID, view.Epoch
	request.Conversation = &api.ReviewConversation{Thread: t.Thread, Provider: t.Foreground.Provider, Account: t.Account}
	result := client.managedWorkPage(ctx, ref, request)
	if !result.OK {
		return result.Error
	}
	row := result.Value.(api.ReviewPage).QueuedMessage
	if row == nil || !row.RichEdit || row.Digest != edit.Base {
		return Failed("ReviewStale", "not_sent").Error
	}
	parts := make([]api.ReviewAttachment, len(request.QueueParts)+len(request.Attachments))
	next := 0
	for i := range parts {
		if from, retained := request.QueueParts[i]; retained {
			if from < 0 || from >= len(row.Attachments) {
				return Failed("invalid_attachment", "not_sent").Error
			}
			parts[i] = row.Attachments[from]
		} else {
			file := request.Attachments[next]
			route := AttachmentRoute{Provider: t.Foreground.Provider, Operation: "queue", Types: view.AttachmentTypes["queue"]}
			if err := file.resolve(ctx, []AttachmentRoute{route}, parts[:i]); err != nil {
				return selectionFailure(err).Error
			}
			parts[i] = file.Descriptor
			next++
		}
	}
	if api.ReviewAttachmentLimitError(t.Foreground.Provider, parts) != "" || !api.ReviewAttachmentFitsFrame(t.Foreground.Provider, "queue", parts) {
		return Failed("ReviewAttachmentLimit", "not_sent").Error
	}
	next = 0
	for i, part := range parts {
		if from, retained := request.QueueParts[i]; retained {
			err = client.StageRecalledAttachment(ctx, t, view.Epoch, request.ID, i, part, api.ReviewAttachmentSource{Queue: true, Action: action.TargetID, Index: from})
		} else {
			err = client.UploadReviewAttachment(ctx, t, view.Epoch, request.ID, i, request.Attachments[next])
			next++
		}
		if err != nil {
			return err
		}
	}
	action.Arguments["attachments"], err = json.Marshal(parts)
	return err
}

type ReviewAttachmentFile struct {
	Descriptor api.ReviewAttachment
	SourceName string
	FileOnly   bool
	automatic  bool
	restored   bool
	file       *os.File
}

// OpenReviewAttachment opens a local user-selected file. Upload never passes
// the filename's directory, and the final host verifies the byte digest.
func OpenReviewAttachment(path, kind string) (*ReviewAttachmentFile, error) {
	if kind == "attach" {
		file, err := openAttachment(path, "file")
		if err == nil {
			file.automatic = true
		}
		return file, err
	}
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
		limit = api.ReviewFileLimit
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

// Restore the name of a private copy and the selected window's original metadata
// only after the reopened file matches the draft's content, size and type.
func (file *ReviewAttachmentFile) MatchDraft(expected api.ReviewAttachment, privateCopy bool) bool {
	actual := file.Descriptor
	if privateCopy {
		actual.Name = expected.Name
	}
	actual.Window = expected.Window
	actual.Animated = expected.Animated // Matches below only if the sealed bytes still have the same digest.
	if actual != expected {
		return false
	}
	file.Descriptor = actual
	file.restored = true
	return true
}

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
	return &ReviewAttachmentFile{Descriptor: file.Descriptor, SourceName: file.SourceName, FileOnly: file.FileOnly, restored: file.restored, file: sealed}, nil
}

func (client *Client) UploadReviewAttachment(ctx context.Context, target api.ReviewTarget, epoch, action string, index int, file *ReviewAttachmentFile) error {
	return client.uploadAttachment(ctx, action, index, file, api.ReviewAttachmentStage{Target: target, Epoch: epoch}, true)
}

func (client *Client) UploadQuestionAttachment(ctx context.Context, target api.ReviewTarget, epoch, action, interaction, responseMode string, index int, file *ReviewAttachmentFile) error {
	if !api.ValidUUID(interaction) || index >= api.QuestionAttachmentCount {
		return Failed("invalid_attachment", "not_sent").Error
	}
	return client.uploadAttachment(ctx, action, index, file, api.ReviewAttachmentStage{Target: target, Epoch: epoch, InteractionID: interaction}, responseMode == "message")
}

// UploadAnswerAttachment stages one file at its index in the canonical answer.
func (client *Client) UploadAnswerAttachment(ctx context.Context, target api.ReviewTarget, epoch, action string, index int, question api.AttachmentQuestion, file *ReviewAttachmentFile) error {
	return client.uploadAttachment(ctx, action, index, file, api.ReviewAttachmentStage{Target: target, Epoch: epoch, Question: &question}, question.Kind == api.AttachmentMessageQuestion)
}

func (client *Client) uploadAttachment(ctx context.Context, action string, index int, file *ReviewAttachmentFile, in api.ReviewAttachmentStage, visual bool) error {
	if file == nil || !api.ValidUUID(action) || !api.ValidUUID(in.Epoch) || index < 0 || index >= api.ReviewAttachmentCount {
		return Failed("invalid_attachment", "not_sent").Error
	}
	attachment := file.Descriptor
	if !(api.ReviewAttachmentManifest{Target: in.Target, Attachment: attachment, InteractionID: in.InteractionID, Question: in.Question}).ValidPart() {
		return Failed("invalid_attachment", "not_sent").Error
	}
	if visual && file.restored && review.NeedsStillImage(in.Target.Foreground.Provider, attachment) {
		lib, err := InstalledManagedLibexec()
		if err != nil || review.VerifyStillImage(ctx, filepath.Join(lib, "skid-image-prepare"), file.file, attachment) != nil {
			return &Failure{Code: "ReviewAttachmentReattach", Message: review.ErrReattachImage.Error(), Dispatch: "not_sent"}
		}
	}
	in.SessionProtocol, in.Attachment = api.ManagedSessionProtocol, attachment
	path := "/v1/review-input/" + action + "/attachments/" + strconv.Itoa(index) + "?offset="
	var buffer [api.ReviewPageSize]byte
	for offset := 0; offset < attachment.Length; {
		page := buffer[:min(len(buffer), attachment.Length-offset)]
		if _, err := file.file.ReadAt(page, int64(offset)); err != nil {
			return Failed("attachment_changed", "not_sent").Error
		}
		in.Page = base64.StdEncoding.EncodeToString(page)
		var out api.ReviewContextProgress
		if err := client.Review(ctx, in.Target.Session.Machine, http.MethodPut, path+strconv.Itoa(offset), in, &out); err != nil {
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
