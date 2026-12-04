package workdir

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textorder"
)

// ReviewWorkspace lists names or resolves a native reference without reading
// file contents. References retain the selected relative spelling, including links.
func ReviewWorkspace(ctx context.Context, cwd, provider, directory, selection string) (api.ReviewWorkspace, error) {
	token := directory
	if selection != "" {
		token = selection
	}
	relative := token
	if selection != "" && token != "./" {
		relative = strings.TrimSuffix(strings.TrimPrefix(token, "./"), "/")
	} else if token == "./" {
		relative = "."
	}
	if !validPathText(token) || !fs.ValidPath(relative) || !filepath.IsAbs(cwd) {
		return api.ReviewWorkspace{}, Invalid
	}
	physicalRoot, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return api.ReviewWorkspace{}, Unavailable
	}
	root, err := os.OpenRoot(physicalRoot)
	if err != nil {
		return api.ReviewWorkspace{}, Unavailable
	}
	defer root.Close()
	resolved, err := workspacePath(physicalRoot, relative)
	if err != nil {
		return api.ReviewWorkspace{}, err
	}
	if selection != "" {
		info, err := root.Stat(resolved)
		if err != nil || !(info.IsDir() || info.Mode().IsRegular()) ||
			strings.HasSuffix(selection, "/") && !info.IsDir() {
			return api.ReviewWorkspace{}, Unavailable
		}
		reference := workspaceReference(provider, selection)
		if reference == "" {
			return api.ReviewWorkspace{}, Unavailable
		}
		return api.ReviewWorkspace{Insert: reference}, nil
	}

	folder, err := root.Open(resolved + "/.")
	if err != nil {
		return api.ReviewWorkspace{}, Unavailable
	}
	defer folder.Close()
	listing := api.ReviewWorkspace{Directory: directory, Entries: []api.ReviewWorkspaceEntry{}}
	if directory != "." {
		listing.Parent = path.Dir(directory)
	}
	var scanned, textBytes int
	for {
		if err := ctx.Err(); err != nil {
			return api.ReviewWorkspace{}, err
		}
		batch, readErr := folder.ReadDir(readBatchSize)
		if scanned += len(batch); scanned > maximumScanned {
			return api.ReviewWorkspace{}, TooLarge
		}
		for _, entry := range batch {
			child := path.Join(directory, entry.Name())
			if !validPathText(child) {
				continue
			}
			actual, err := workspacePath(physicalRoot, path.Join(resolved, entry.Name()))
			if err != nil {
				continue
			}
			info, err := root.Stat(actual)
			if err != nil || !(info.IsDir() || info.Mode().IsRegular()) {
				continue
			}
			kind := "file"
			if info.IsDir() {
				kind = "directory"
			}
			textBytes += len(child)
			if len(listing.Entries) == maximumChildren || textBytes > maximumPathTextBytes {
				return api.ReviewWorkspace{}, TooLarge
			}
			listing.Entries = append(listing.Entries, api.ReviewWorkspaceEntry{Path: child, Kind: kind})
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return api.ReviewWorkspace{}, Unavailable
		}
	}
	slices.SortFunc(listing.Entries, func(a, b api.ReviewWorkspaceEntry) int {
		return textorder.Compare(a.Path, b.Path)
	})
	return listing, nil
}

// os.Root rejects absolute symlinks. Resolve them first, then admit only a
// physical name inside the same root. The caller keeps the original spelling.
func workspacePath(root, name string) (string, error) {
	physical, err := filepath.EvalSymlinks(filepath.Join(root, name))
	if err != nil {
		return "", Unavailable
	}
	relative, err := filepath.Rel(root, physical)
	if err != nil || !filepath.IsLocal(relative) {
		return "", Unavailable
	}
	return relative, nil
}

func workspaceReference(provider, selection string) string {
	switch provider {
	case "Codex":
		if strings.ContainsFunc(selection, unicode.IsSpace) && !strings.ContainsRune(selection, '"') {
			return `"` + selection + `"`
		}
		return selection
	case "Claude":
		if strings.HasPrefix(selection, "agent-") || strings.Contains(selection, ":") {
			selection = "./" + selection
		}
		if strings.ContainsRune(selection, '"') {
			return ""
		}
		if strings.ContainsFunc(selection, unicode.IsSpace) {
			return `@"` + selection + `"`
		}
		return "@" + selection
	default:
		return ""
	}
}
