package fleetclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// ReadAttachmentPreview writes only after the full retained part matches the selected descriptor.
func (client *Client) ReadAttachmentPreview(ctx context.Context, ref Reference, target api.ReviewTarget, epoch string, source api.ReviewAttachmentSource, attachment api.ReviewAttachment, out io.Writer) error {
	part := api.ReviewAttachmentPreviewRequest{Target: target, Source: source, Attachment: attachment}
	if !ref.valid() || !managedTargetMatches(ref, target) || !api.ValidUUID(epoch) || !part.Valid() || out == nil {
		return Failed("invalid_attachment", "not_sent").Error
	}
	request := api.ReviewPageRequest{
		Kind: "attachment-preview", Target: api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID},
		Epoch: epoch, AttachmentPreview: &part,
	}
	var contents []byte
	for part.Offset < attachment.Length {
		var page api.ReviewPage
		if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", request, &page); err != nil {
			return err
		}
		chunk := page.AttachmentPreview
		size := min(api.ReviewPageSize, attachment.Length-part.Offset)
		if page.Session != target.Session || page.Target == nil || *page.Target != target || page.Epoch != epoch ||
			chunk == nil || chunk.Offset == nil || *chunk.Offset != part.Offset || len(chunk.Data) != base64.StdEncoding.EncodedLen(size) {
			return Failed("protocol_error", "not_sent").Error
		}
		data, err := base64.StdEncoding.Strict().DecodeString(chunk.Data)
		if err != nil || len(data) != size {
			return Failed("protocol_error", "not_sent").Error
		}
		if contents == nil {
			contents = make([]byte, attachment.Length)
		}
		copy(contents[part.Offset:], data)
		part.Offset += size
	}
	sum := sha256.Sum256(contents)
	if hex.EncodeToString(sum[:]) != attachment.SHA256 {
		return Failed("attachment_changed", "not_sent").Error
	}
	n, err := out.Write(contents)
	if err == nil && n != len(contents) {
		return io.ErrShortWrite
	}
	return err
}
