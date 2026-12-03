package checkout

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// git emits its NUL-delimited old/new names in patch order in the same process.
// The visible patch can quote names, include spaces, or omit headers for binary files.
func rawDiffFiles(raw []byte) ([]api.ReviewFile, error) {
	fields := bytes.Split(raw, []byte{0})
	var files []api.ReviewFile
	for len(fields) >= 2 {
		header := strings.Fields(string(fields[0]))
		if len(header) != 5 || !strings.HasPrefix(header[0], ":") || header[4] == "" {
			return nil, ErrGit
		}
		code := header[4][:1]
		file := api.ReviewFile{Code: code, Path: string(fields[1])}
		fields = fields[2:]
		if code == "R" || code == "C" {
			if len(fields) == 0 {
				return nil, ErrGit
			}
			file.From, file.Path = file.Path, string(fields[0])
			fields = fields[1:]
		}
		files = append(files, file)
	}
	if len(fields) != 0 {
		return nil, ErrGit
	}
	return files, nil
}

func workingPatchBlocks(source api.ReviewSource, content string, files []api.ReviewFile, clipped bool) []api.ReviewBlock {
	parts := strings.Split(content, "\ndiff --git ")
	if !strings.HasPrefix(content, "diff --git ") || len(parts) > len(files) || (!clipped && len(parts) != len(files)) ||
		strings.Contains(content, "\ndiff --cc ") || strings.Contains(content, "\ndiff --combined ") {
		// Combined/unrecognized patches remain readable. Only identified files can be opened.
		return []api.ReviewBlock{{Source: source, VisibleText: content}}
	}
	blocks := make([]api.ReviewBlock, 0, len(parts))
	for i, part := range parts {
		if i > 0 {
			part = "diff --git " + part
		}
		f, scoped := files[i], source
		if utf8.ValidString(f.Path) && utf8.ValidString(f.From) {
			scoped.OldPath, scoped.NewPath = f.Path, f.Path
			switch f.Code {
			case "D":
				scoped.NewPath = ""
			case "A":
				scoped.OldPath = ""
			case "C", "R":
				scoped.OldPath = f.From
			}
		}
		blocks = append(blocks, api.ReviewBlock{Source: scoped, VisibleText: part})
	}
	return blocks
}
