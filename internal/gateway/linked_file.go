package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
	"golang.org/x/sys/unix"
)

var errorLinkedUnavailable = apiError{api.Error{Code: "LinkedFileUnavailable", Message: "this linked file is unavailable on its original machine."}, http.StatusNotFound}
var errorLinkedChanged = apiError{api.Error{Code: "LinkedFileChanged", Message: "this linked file changed. select it again to review the current target."}, http.StatusConflict}
var errorLinkedUnreadable = apiError{api.Error{Code: "LinkedFileNotReadable", Message: "the host account does not have permission to read this file."}, http.StatusForbidden}
var errorLinkedUnsupported = apiError{api.Error{Code: "LinkedFileUnsupported", Message: "this file has no supported offline preview."}, http.StatusUnsupportedMediaType}
var errLinkedFormat = errors.New("unsupported linked file format")

// Cache only the last immutable representation. Every page still rechecks its
// authoritative message, symlink path, local read access and opened file identity.
type linkedFileCache = atomic.Pointer[linkedRepresentation]

type linkedRepresentation struct {
	page     api.LinkedFilePage
	rendered []byte
}

func hideLinkDestinations(links []api.LinkedFileLink) {
	for i := range links {
		links[i].Destination = ""
	}
}

func linkedDigest(parts ...any) string {
	data, _ := json.Marshal(parts) // strings, integers and OS timestamps only
	return fmtDigest(data)
}

func fmtDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func linkedTarget(machine, path string, scope []string, selection api.LinkedFileSelection, s *unix.Stat_t) string {
	return linkedDigest(machine, scope, selection.ItemRevision, selection.LinkIndex, path, s.Dev, s.Ino, s.Size, s.Mtim, s.Ctim)
}

// A cursor addresses a byte range in this representation of this selected source.
func linkedCursor(p api.LinkedFilePage, offset int64) string {
	return strconv.FormatInt(offset, 10) + "." + linkedDigest(p.OpenTarget, p.SHA256, offset)
}

func (g *Gateway) readLinkedFile(w http.ResponseWriter, ctx context.Context, scope []string, links []api.LinkedFileLink, q api.LinkedFileSelection, currentSource func() bool) {
	var destination string
	for _, link := range links {
		if link.Index == q.LinkIndex {
			if link.ItemRevision != q.ItemRevision || destination != "" {
				writeError(w, errorLinkedChanged)
				return
			}
			destination = link.Destination
		}
	}
	dirs, err := appdir.All()
	if err != nil || destination == "" {
		writeError(w, errorLinkedUnavailable)
		return
	}
	private := []string{g.stateDir, dirs.State, dirs.Data, dirs.Config}
	path, info, err := workdir.ResolveLinkedFile(destination, private)
	var st unix.Stat_t
	if err != nil || unix.Lstat(path, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		if errors.Is(err, os.ErrPermission) {
			writeError(w, errorLinkedUnreadable)
		} else if q.OpenTarget != "" {
			writeError(w, errorLinkedChanged)
		} else {
			writeError(w, errorLinkedUnavailable)
		}
		return
	}
	page := api.LinkedFilePage{Machine: g.machine.String(), DisplayPath: path}
	page.OpenTarget = linkedTarget(page.Machine, path, scope, q, &st)
	if q.OpenTarget == "" {
		writeJSON(w, http.StatusOK, page, nil)
		return
	}
	if q.OpenTarget != page.OpenTarget {
		writeError(w, errorLinkedChanged)
		return
	}
	f, err := workdir.OpenLinkedFile(path, info)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			writeError(w, errorLinkedUnreadable)
		} else {
			writeError(w, errorLinkedChanged)
		}
		return
	}
	defer f.Close()
	sameFile := func() bool {
		return unix.Fstat(int(f.Fd()), &st) == nil && linkedTarget(page.Machine, path, scope, q, &st) == q.OpenTarget
	}
	if !sameFile() {
		writeError(w, errorLinkedChanged)
		return
	}
	repr := g.linkedFile.Load()
	if repr == nil || repr.page.OpenTarget != q.OpenTarget {
		repr, err = g.linkedRepresentation(ctx, f, page)
		if err != nil {
			if errors.Is(err, errLinkedFormat) || errors.Is(err, review.ErrFilePreview) {
				writeError(w, errorLinkedUnsupported)
			} else if errors.Is(err, review.ErrOversize) || errors.Is(err, review.ErrStale) {
				reviewError(w, err)
			} else {
				writeError(w, errorLinkedUnavailable)
			}
			return
		}
	}
	page = repr.page
	var offset int64
	if q.Cursor != "" {
		head, _, _ := strings.Cut(q.Cursor, ".")
		offset, err = strconv.ParseInt(head, 10, 64)
		if err != nil || q.FileRevision != page.FileRevision || offset <= 0 || offset%api.ReviewPageSize != 0 ||
			offset >= page.Length || q.Cursor != linkedCursor(page, offset) {
			writeError(w, errorLinkedChanged)
			return
		}
	}
	var src io.ReaderAt = f
	if page.Kind == "rendered" {
		src = bytes.NewReader(repr.rendered)
	}
	n := min(page.Length-offset, int64(api.ReviewPageSize))
	page.Data = make([]byte, n)
	if _, err = io.ReadFull(io.NewSectionReader(src, offset, n), page.Data); err != nil {
		writeError(w, errorLinkedChanged)
		return
	}
	resolved, current, err := workdir.ResolveLinkedFile(destination, private)
	if err != nil || resolved != path || !os.SameFile(info, current) || !sameFile() {
		writeError(w, errorLinkedChanged)
		return
	}
	if currentSource != nil && !currentSource() {
		reviewError(w, review.ErrStale)
		return
	}
	if offset+n < page.Length {
		page.Cursor = linkedCursor(page, offset+n)
	}
	g.linkedFile.Store(repr)
	writeJSON(w, http.StatusOK, page, nil)
}

func (g *Gateway) linkedRepresentation(ctx context.Context, f *os.File, page api.LinkedFilePage) (*linkedRepresentation, error) {
	_, _, p, err := workdir.InspectFile(f, page.DisplayPath, nil)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errLinkedFormat
	}
	page.FileRevision, page.Kind, page.MIMEType = p.Revision, p.Kind, p.MediaType
	page.SHA256, page.Length = p.Revision, p.Length
	switch p.Kind {
	case "svg", "text":
		if p.Length > api.WorkspaceLargeTextLimit {
			return nil, review.ErrOversize
		}
		page.Kind, page.MIMEType = "text", "text/plain"
	case "audio", "video", "pdf", "image":
		head, err := io.ReadAll(io.NewSectionReader(f, 0, min(p.Length, 512)))
		if err != nil {
			return nil, err
		}
		kind := http.DetectContentType(head)
		if strings.HasPrefix(kind, "text/") {
			if p.Length > api.WorkspaceLargeTextLimit {
				return nil, review.ErrOversize
			}
			// A filename cannot turn an authored text document into a media playlist.
			page.Kind, page.MIMEType = "text", "text/plain"
		} else if p.Kind == "pdf" && kind != "application/pdf" ||
			(p.Kind == "audio" || p.Kind == "video") && !standaloneMedia(head, kind) {
			return nil, errLinkedFormat
		}
	default:
		// The parser receives this one descriptor via stdin and only its basename.
		// Never invoke the site viewer or the workspace image/dependency resolver.
		data, err := g.reviews.RenderWorkingFile(ctx, f, *p, filepath.Base(page.DisplayPath), nil)
		if err != nil {
			return nil, err
		}
		page.Kind, page.MIMEType, page.SHA256, page.Length = "rendered", "text/html", fmtDigest(data), int64(len(data))
		return &linkedRepresentation{page: page, rendered: data}, nil
	}
	return &linkedRepresentation{page: page}, nil
}

func standaloneMedia(head []byte, detected string) bool {
	if strings.HasPrefix(detected, "audio/") || strings.HasPrefix(detected, "video/") || detected == "application/ogg" {
		return true
	}
	// The standard sniffer omits several containers accepted by the platform media readers.
	if bytes.HasPrefix(head, []byte("fLaC")) || bytes.HasPrefix(head, []byte{0x1a, 0x45, 0xdf, 0xa3}) ||
		len(head) >= 4 && head[0] == 0xff && head[1]&0xe0 == 0xe0 {
		return true
	}
	if len(head) >= 12 {
		switch string(head[4:8]) {
		case "ftyp", "moov", "mdat", "wide", "free":
			return true
		}
	}
	return false
}
