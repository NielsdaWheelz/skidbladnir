package workdir

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"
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

// PreviewFile reads the first MiB of the selected physical file inside the workspace.
func PreviewFile(workspace, path string) (string, bool, error) {
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", false, Unavailable
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(relative) {
		return "", false, Unavailable
	}
	f, err := os.OpenInRoot(root, relative)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	const limit = 1 << 20 // the reference file preview displays the first MiB
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", false, err
	}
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
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "Binary file · text preview unavailable", false, nil
	}
	return string(data), clipped, nil
}
