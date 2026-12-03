package review

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

// MarkdownSnapshot embeds only image bytes opened below the same verified workspace.
// The caller pins the completed document, including missing images, before offering it.
func (s *Store) MarkdownSnapshot(ctx context.Context, file *os.File, preview api.WorkspaceFilePreview, workspace, document string, text *workdir.FileText) ([]byte, error) {
	parsed, err := s.parseWorkingFile(ctx, file, preview, document, "markdown-images", text)
	if err != nil {
		return nil, err
	}
	var fragments struct {
		Images []struct{ Before, Path, Alt string }
		End    string
	}
	if err := json.Unmarshal(parsed, &fragments); err != nil {
		return nil, ErrFilePreview
	}
	if len(fragments.Images) == 0 {
		return nil, nil
	}
	images := make(map[string]string)
	var out bytes.Buffer
	for _, fragment := range fragments.Images {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out.WriteString(fragment.Before)
		alt := html.EscapeString(fragment.Alt)
		u, err := url.Parse(fragment.Path)
		path := ""
		if err == nil && u.Scheme == "" && u.Host == "" && u.Path != "" && !filepath.IsAbs(u.Path) {
			path = filepath.Join(filepath.Dir(document), filepath.FromSlash(u.Path))
		}
		source, seen := images[path]
		if !seen {
			source = workspaceImage(workspace, path, api.WorkspaceRenderedLimit-out.Len())
			images[path] = source
		}
		if source == "" {
			if alt != "" {
				out.WriteString(alt + " · ")
			}
			out.WriteString("<small>Image unavailable</small>")
		} else if len(source)+out.Len() <= api.WorkspaceRenderedLimit {
			out.WriteString(`<img alt="` + alt + `" src="` + source + `">`)
		} else {
			return nil, ErrOversize
		}
	}
	if out.Len()+len(fragments.End) > api.WorkspaceRenderedLimit {
		return nil, ErrOversize
	}
	out.WriteString(fragments.End)
	return out.Bytes(), nil
}

func workspaceImage(workspace, path string, room int) string {
	file, err := workdir.OpenWorkspaceFile(workspace, path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > int64(room/4*3) {
		return ""
	}
	head, err := io.ReadAll(io.NewSectionReader(file, 0, min(info.Size(), 512)))
	if err != nil {
		return ""
	}
	mime := http.DetectContentType(head)
	if !strings.HasPrefix(mime, "image/") {
		switch {
		case bytes.HasPrefix(head, []byte("II\x2a\x00")), bytes.HasPrefix(head, []byte("MM\x00\x2a")):
			mime = "image/tiff"
		case len(head) >= 12 && string(head[4:8]) == "ftyp":
			switch string(head[8:12]) {
			case "avif", "avis":
				mime = "image/avif"
			case "heic", "heix", "hevc", "hevx":
				mime = "image/heic"
			case "mif1", "msf1":
				mime = "image/heif"
			default:
				return ""
			}
		case strings.EqualFold(filepath.Ext(path), ".svg"):
			decoder := xml.NewDecoder(io.NewSectionReader(file, 0, info.Size()))
			for {
				token, err := decoder.Token()
				if err != nil {
					return ""
				}
				if tag, ok := token.(xml.StartElement); ok {
					if tag.Name.Local != "svg" || tag.Name.Space != "http://www.w3.org/2000/svg" {
						return ""
					}
					break
				}
			}
			mime = "image/svg+xml"
		default:
			return ""
		}
	}
	data, err := io.ReadAll(io.NewSectionReader(file, 0, info.Size()))
	if err != nil || int64(len(data)) != info.Size() || !bytes.HasPrefix(data, head) {
		return ""
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}
