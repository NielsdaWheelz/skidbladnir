package checkout

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

func workingFileSource(source api.ReviewSource, file api.ReviewFile) api.ReviewSource {
	source.OldPath, source.NewPath = file.Path, file.Path
	switch file.Code {
	case "D":
		source.NewPath = ""
	case "A":
		source.OldPath = ""
	case "C", "R":
		source.OldPath = file.From
	}
	if !utf8.ValidString(source.NewPath) {
		source.NewPath = ""
	}
	if !utf8.ValidString(source.OldPath) {
		source.OldPath = ""
	}
	return source
}

func workingPathLabel(path string) string {
	if !utf8.ValidString(path) || strings.ContainsFunc(path, displaytext.ReplacedOnDisplay) {
		return strconv.Quote(path)
	}
	return path
}

// A display replacement can be copied as displayed, but it cannot become a
// literal source quotation. Keep valid patches from the same checkout available.
func printablePatchBlocks(blocks []api.ReviewBlock) []api.ReviewBlock {
	for i := range blocks {
		if !utf8.ValidString(blocks[i].VisibleText) {
			blocks[i].CodeUnavailable = true
			blocks[i].VisibleText = strings.ToValidUTF8(blocks[i].VisibleText, "�")
		}
	}
	return blocks
}

func workingPatchBlocks(source api.ReviewSource, content string, files []api.ReviewFile, clipped bool) []api.ReviewBlock {
	// A type change produces a deletion header and an addition header for the same name.
	patchFiles := files
	if slices.ContainsFunc(files, func(f api.ReviewFile) bool { return f.Code == "T" }) {
		patchFiles = make([]api.ReviewFile, 0, len(files)+1)
		for _, f := range files {
			if f.Code == "T" {
				patchFiles = append(patchFiles, api.ReviewFile{Code: "D", Path: f.Path}, api.ReviewFile{Code: "A", Path: f.Path})
			} else {
				patchFiles = append(patchFiles, f)
			}
		}
	}
	// If Git stopped inside a header prefix, its bytes don't belong to the preceding file.
	var partialHeader string
	if clipped {
		end := strings.LastIndexByte(content, '\n')
		if end >= 0 && strings.HasPrefix("diff --git ", content[end+1:]) {
			content, partialHeader = content[:end], content[end+1:]
		}
	}
	parts := strings.Split(content, "\ndiff --git ")
	paired := strings.HasPrefix(content, "diff --git ") && len(parts) <= len(patchFiles) && (clipped || len(parts) == len(patchFiles)) &&
		!strings.Contains(content, "\ndiff --cc ") && !strings.Contains(content, "\ndiff --combined ")
	blocks := make([]api.ReviewBlock, 0, len(parts))
	if clipped || !paired {
		// Name rows fit ahead of the patch and paginate through the same reader.
		for _, file := range files {
			label := workingPathLabel(file.Path)
			if file.From != "" {
				label = workingPathLabel(file.From) + " → " + label
			}
			blocks = append(blocks, api.ReviewBlock{Source: workingFileSource(source, file), VisibleText: file.Code + " " + label})
		}
	}
	if !paired {
		blocks = append(blocks, api.ReviewBlock{Source: source, VisibleText: content})
	} else {
		for i, part := range parts {
			if i > 0 {
				part = "diff --git " + part
			}
			blocks = append(blocks, api.ReviewBlock{Source: workingFileSource(source, patchFiles[i]), VisibleText: part})
		}
	}
	if partialHeader != "" {
		blocks = append(blocks, api.ReviewBlock{Source: source, VisibleText: partialHeader})
	}
	return blocks
}
