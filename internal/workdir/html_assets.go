package workdir

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// These are the workspace assets a selected HTML page can load in the T3 file viewer.
// Adding a new kind of standalone preview must not widen an open page's folder access.
var htmlAssets = map[string]string{
	".htm": "text/html", ".html": "text/html", ".pdf": "application/pdf",
	".css": "text/css", ".js": "text/javascript", ".mjs": "text/javascript",
	".avif": "image/avif", ".gif": "image/gif", ".ico": "image/x-icon",
	".jpeg": "image/jpeg", ".jpg": "image/jpeg", ".png": "image/png", ".svg": "image/svg+xml", ".webp": "image/webp",
	".m4v": "video/mp4", ".mp4": "video/mp4", ".ogv": "video/ogg", ".webm": "video/webm",
	".aac": "audio/aac", ".flac": "audio/flac", ".m4a": "audio/mp4", ".mp3": "audio/mpeg",
	".oga": "audio/ogg", ".ogg": "audio/ogg", ".opus": "audio/ogg", ".wav": "audio/wav",
	".otf": "font/otf", ".ttf": "font/ttf", ".woff": "font/woff", ".woff2": "font/woff2",
}

func HTMLAssetType(relative string) string {
	if !validPathText(relative) || !fs.ValidPath(relative) || strings.Contains(relative, "\\") {
		return ""
	}
	for part := range strings.SplitSeq(relative, "/") {
		if strings.HasPrefix(part, ".") {
			return ""
		}
	}
	return htmlAssets[strings.ToLower(filepath.Ext(relative))]
}

// A link used for the main document keeps its own folder as the base. A requested
// dependency, including a symlink, must resolve to an eligible file below that folder.
func OpenHTMLDependency(workspace, folder, relative string) (*os.File, string, error) {
	if HTMLAssetType(relative) == "" {
		return nil, "", Unavailable
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, "", Unavailable
	}
	base, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, "", Unavailable
	}
	scoped, err := filepath.Rel(root, base)
	if err != nil || !filepath.IsLocal(scoped) {
		return nil, "", Unavailable
	}
	target, err := workspacePath(base, relative)
	if err != nil {
		return nil, "", Unavailable
	}
	mime := HTMLAssetType(filepath.ToSlash(target))
	if mime == "" {
		return nil, "", Unavailable
	}
	file, err := OpenWorkspaceFile(base, filepath.Join(base, target))
	return file, mime, err
}
