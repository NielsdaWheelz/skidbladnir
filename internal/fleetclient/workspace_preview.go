package fleetclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// WorkspacePreview copies one authenticated display file. The caller exposes it only after the digest matches.
func (c *Client) WorkspacePreview(ctx context.Context, ref Reference, in api.ReviewPageRequest, preview api.WorkspaceFilePreview, original bool, out io.Writer) error {
	_, err := c.ReadWorkspacePreview(ctx, ref, in, preview, original, out)
	return err
}

// ReadWorkspacePreview also returns the verified response type for a document's relative resources.
func (c *Client) ReadWorkspacePreview(ctx context.Context, ref Reference, in api.ReviewPageRequest, preview api.WorkspaceFilePreview, original bool, out io.Writer) (string, error) {
	target, ok := c.peerByMachine(ref.Machine)
	if !ok {
		return "", Failed("machine_unknown", "not_sent").Error
	}
	dependency := in.FileDependency != ""
	if dependency && (preview.Kind != "html" || original || in.CompleteSource) {
		return "", Failed("invalid_input", "not_sent").Error
	}
	if in.Kind != "workspace-file" || in.File == nil || !api.ValidSHA256(preview.Revision) || preview.Length < 0 {
		return "", Failed("invalid_input", "not_sent").Error
	}
	in.Target = api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID}
	in.FileRevision = preview.Revision
	in.FileAssets = preview.Assets
	in.Cursor = ""
	body, err := api.EncodeJSON(in)
	if err != nil {
		return "", err
	}
	accept := "*/*"
	rendered := preview.Rendered()
	if original {
		if preview.OriginalLimit() == 0 {
			return "", Failed("invalid_input", "not_sent").Error
		}
		accept = "application/octet-stream"
		rendered = false
	}
	response, failure := c.openResponse(ctx, target, "review_held", wireRoute{method: http.MethodPost, path: "/v1/review-pages", status: http.StatusOK}, body, accept)
	if failure != nil {
		return "", failure
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		payload, err := io.ReadAll(io.LimitReader(response.Body, MaximumControlBytes+1))
		if err == nil && len(payload) <= MaximumControlBytes {
			if failure := decodeFailure("review_held", payload, "not_sent", target.Machine); failure != nil {
				return "", failure
			}
		}
		return "", Failed("protocol_error", "not_sent").Error
	}
	expected := preview.MediaType
	if rendered {
		expected = "text/html"
	}
	got, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	digest := response.Header.Get("Skid-Preview-Digest")
	if err != nil || (!dependency && got != expected) || response.Header.Get("Skid-Preview-Source") != preview.Revision || !api.ValidSHA256(digest) || response.ContentLength < 0 ||
		(!rendered && !dependency && (digest != preview.Revision || response.ContentLength != preview.Length)) ||
		(rendered && (response.ContentLength > api.WorkspaceRenderedLimit || preview.Assets != "" && digest != preview.Assets)) {
		return "", Failed("protocol_error", "not_sent").Error
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(response.Body, response.ContentLength+1))
	if err != nil {
		return "", err
	}
	if n != response.ContentLength || hex.EncodeToString(h.Sum(nil)) != digest {
		return "", Failed("ReviewStale", "not_sent").Error
	}
	return got, nil
}
