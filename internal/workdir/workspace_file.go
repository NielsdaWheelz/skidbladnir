package workdir

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// WorkspaceFile resolves the physical target once against the currently verified host root.
func WorkspaceFile(root, relative string) (string, error) {
	if !filepath.IsAbs(root) || !validPathText(relative) || !fs.ValidPath(relative) {
		return "", Invalid
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", Unavailable
	}
	name, err := workspacePath(root, relative)
	if err != nil {
		return "", err
	}
	target := filepath.Join(root, name)
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() && !(relative == "." && info.IsDir()) {
		return "", Unavailable
	}
	return target, nil
}

// OpenWorkspaceFile holds the checked regular file below the live provider root.
func OpenWorkspaceFile(workspace, path string) (*os.File, error) {
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, Unavailable
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(relative) {
		return nil, Unavailable
	}
	f, err := os.OpenInRoot(root, relative)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, Unavailable
	}
	return f, nil
}

const TextPreviewLimit = 1 << 20
const completeSourceLimit = 8 << 20

// FileText is the read-only text and its truncation state for the receiving client.
type FileText struct {
	Text    string
	Clipped bool
}

// InspectFile preserves the source reader, and pins the bytes for an explicit visual read.
func InspectFile(f *os.File, name string, decodeText func([]byte, bool) (*FileText, error)) (string, bool, *api.WorkspaceFilePreview, error) {
	info, err := f.Stat()
	if err != nil {
		return "", false, nil, err
	}
	limit := TextPreviewLimit
	if decodeText != nil && info.Size() <= completeSourceLimit {
		limit = completeSourceLimit
	}
	data, err := io.ReadAll(io.NewSectionReader(f, 0, int64(limit)+1))
	if err != nil {
		return "", false, nil, err
	}
	if int64(len(data)) != min(info.Size(), int64(limit)+1) {
		return "", false, nil, Unavailable
	}
	raw := data
	clipped := len(data) > limit
	if clipped {
		data = data[:limit]
		i := len(data) - 1
		for i > 0 && !utf8.RuneStart(data[i]) {
			i--
		}
		if !utf8.FullRune(data[i:]) {
			data = data[:i]
		}
	}
	binary := bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
	kind, mime := visualFormat(name)
	var decoded *FileText
	if binary && decodeText != nil && (kind == "" || kind == "markdown" || kind == "table" || kind == "mermaid") {
		if bytes.IndexByte(raw[:min(len(raw), TextPreviewLimit)], 0) < 0 {
			bounded := raw[:min(len(raw), limit)]
			decoded, err = decodeText(bounded, int64(len(bounded)) < info.Size())
			if err != nil {
				return "", false, nil, err
			}
		}
		if decoded == nil {
			return "Binary file · text preview unavailable", false, nil, nil
		}
		binary = false
	}
	if kind == "" && !binary {
		kind, mime = "text", "text/plain"
	}
	var preview *api.WorkspaceFilePreview
	if kind != "" {
		h := sha256.New()
		h.Write(raw)
		rest := info.Size() - int64(len(raw))
		if n, err := io.Copy(h, io.NewSectionReader(f, int64(len(raw)), rest)); err != nil || n != rest {
			return "", false, nil, Unavailable
		}
		preview = &api.WorkspaceFilePreview{Kind: kind, MediaType: mime, Length: info.Size(), Revision: hex.EncodeToString(h.Sum(nil)),
			SourceText: !binary && decoded == nil && (kind == "text" || kind == "markdown" || kind == "table" || kind == "html" || kind == "mermaid")}
	}
	if binary {
		if preview != nil {
			format := strings.ToUpper(strings.TrimPrefix(filepath.Ext(name), "."))
			label := format + " " + preview.Kind
			if preview.Kind == "image" {
				if size, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
					label += fmt.Sprintf(" · %d × %d", size.Width, size.Height)
				}
			}
			return label, false, preview, nil
		}
		return "Binary file · text preview unavailable", false, nil, nil
	}
	if decoded != nil {
		return decoded.Text, decoded.Clipped, preview, nil
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	return string(data), clipped, preview, nil
}

// These are display formats, never a choice of an executable for the host to run.
var visualMedia = map[string]map[string]string{
	"image": {".avif": "image/avif", ".bmp": "image/bmp", ".gif": "image/gif", ".ico": "image/x-icon", ".heic": "image/heic", ".heif": "image/heif", ".jpeg": "image/jpeg", ".jpg": "image/jpeg", ".png": "image/png", ".tif": "image/tiff", ".tiff": "image/tiff", ".webp": "image/webp"},
	"audio": {".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac", ".opus": "audio/ogg", ".aif": "audio/aiff", ".aiff": "audio/aiff", ".weba": "audio/webm"},
	"video": {".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime", ".ogv": "video/ogg", ".mkv": "video/x-matroska", ".avi": "video/x-msvideo"},
	"font":  {".ttf": "font/ttf", ".otf": "font/otf", ".woff": "font/woff", ".woff2": "font/woff2"},
}

func visualFormat(path string) (kind, mediaType string) {
	ext := strings.ToLower(filepath.Ext(path))
	for kind, types := range visualMedia {
		if mime := types[ext]; mime != "" {
			return kind, mime
		}
	}
	switch ext {
	case ".mmd", ".mermaid":
		return "mermaid", "text/plain"
	case ".svg":
		return "svg", "image/svg+xml"
	case ".pdf":
		return "pdf", "application/pdf"
	case ".htm", ".html":
		return "html", "text/html"
	case ".md", ".mdx", ".markdown", ".mdown", ".mkd":
		return "markdown", "text/markdown"
	case ".csv", ".tsv":
		return "table", "text/plain"
	case ".ipynb":
		return "notebook", "application/x-ipynb+json"
	case ".rtf", ".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp", ".epub":
		return "document", "application/octet-stream"
	case ".zip", ".jar", ".tar", ".gz", ".tgz":
		return "archive", "application/octet-stream"
	case ".sqlite", ".sqlite3", ".db":
		return "sqlite", "application/vnd.sqlite3"
	}
	return "", ""
}
