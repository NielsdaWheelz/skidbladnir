package fleetclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// LinkedFileSource pins one offer from a live block or a saved app message.
type LinkedFileSource struct {
	Machine string
	Live    *api.ReviewPageRequest
	Saved   api.AppHistoryRequest
	Link    api.LinkedFileLink
}

func (s LinkedFileSource) page(ctx context.Context, c *Client, selection api.LinkedFileSelection) (api.LinkedFilePage, error) {
	var page api.LinkedFilePage
	var err error
	if !selection.Valid() {
		return page, errors.New("invalid linked file selection")
	}
	if s.Live != nil {
		request := *s.Live
		request.LinkedFile = &selection
		err = c.Review(ctx, s.Machine, http.MethodPost, "/v1/review-pages", request, &page)
	} else {
		request := s.Saved
		request.LinkedFile = &selection
		err = c.Review(ctx, s.Machine, http.MethodPost, "/v1/app-history", request, &page)
	}
	if err == nil && (page.Machine != s.Machine || !path.IsAbs(page.DisplayPath) || path.Clean(page.DisplayPath) != page.DisplayPath || strings.ContainsFunc(page.DisplayPath, displaytext.ReplacedOnDisplay) || !api.ValidSHA256(page.OpenTarget)) {
		err = errors.New("invalid linked file selection")
	}
	return page, err
}

func (s LinkedFileSource) Select(ctx context.Context, c *Client) (api.LinkedFilePage, error) {
	p, err := s.page(ctx, c, api.LinkedFileSelection{ItemRevision: s.Link.ItemRevision, LinkIndex: s.Link.Index})
	if err == nil && (len(p.Data) != 0 || p.FileRevision != "" || p.Cursor != "" || p.Length != 0 || p.SHA256 != "" || p.Kind != "") {
		err = errors.New("invalid linked file selection")
	}
	return p, err
}

// The caller exposes the private copy only after the final digest check.
func (s LinkedFileSource) Read(ctx context.Context, c *Client, pin api.LinkedFilePage, out io.Writer) (api.LinkedFilePage, error) {
	q := api.LinkedFileSelection{ItemRevision: s.Link.ItemRevision, LinkIndex: s.Link.Index, OpenTarget: pin.OpenTarget}
	var first api.LinkedFilePage
	var size int64
	h := sha256.New()
	for {
		p, err := s.page(ctx, c, q)
		if err != nil {
			return first, err
		}
		if p.DisplayPath != pin.DisplayPath || p.OpenTarget != pin.OpenTarget || !api.ValidSHA256(p.FileRevision) || !api.ValidSHA256(p.SHA256) || p.Length < 0 || p.Kind == "rendered" && p.Length > api.WorkspaceRenderedLimit || p.Kind == "text" && p.Length > api.WorkspaceLargeTextLimit || len(p.Data) > api.ReviewPageSize ||
			(q.FileRevision != "" && (first.FileRevision != p.FileRevision || first.Length != p.Length || first.SHA256 != p.SHA256 || first.MIMEType != p.MIMEType || first.Kind != p.Kind)) {
			return first, errors.New("file changed · select it again")
		}
		if q.FileRevision == "" {
			first = p
			first.Data = nil
		}
		size += int64(len(p.Data))
		if size > p.Length || (p.Cursor == "") != (size == p.Length) || p.Cursor != "" && (len(p.Data) == 0 || p.Cursor == q.Cursor) {
			return first, errors.New("incomplete linked file")
		}
		if _, err := io.MultiWriter(h, out).Write(p.Data); err != nil {
			return first, err
		}
		if p.Cursor == "" {
			if hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
				return first, errors.New("file changed · select it again")
			}
			return first, nil
		}
		q.Cursor, q.FileRevision = p.Cursor, p.FileRevision
	}
}
