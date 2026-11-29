package checkout

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrRowChanged = errors.New("this checkout row changed. reopen the checkout.")

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// Diff admits the displayed worktree and row together. The immutable full oid
// from status names the base even if HEAD moves during the second git command.
func (service *Service) Diff(ctx context.Context, folder, worktree string, file File) ([]api.ReviewBlock, bool, error) {
	report, _, err := service.status(ctx, folder)
	if err != nil {
		return nil, false, err
	}
	if report.Folder != worktree || report.Repository == nil || !slices.Contains(report.Repository.Files, file) {
		return nil, false, ErrRowChanged
	}
	base := report.Repository.baseOID
	source := api.ReviewSource{Kind: "diff", Worktree: worktree, BaseOID: base, OldPath: file.Path, NewPath: file.Path}
	args := []string{"--literal-pathspecs", "-c", "diff.autoRefreshIndex=false", "-c", "color.ui=false", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-indent-heuristic", "--submodule=short", "--src-prefix=a/", "--dst-prefix=b/"}
	noIndex := file.Code == "N"
	if noIndex {
		source.OldPath = ""
		info, err := os.Lstat(filepath.Join(worktree, file.Path))
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, ErrRowChanged
		}
		if err != nil {
			return nil, false, err
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return []api.ReviewBlock{{Source: source, VisibleText: info.Mode().Type().String() + " " + file.Path}}, false, nil
		}
		args = append(args, "--no-index", "--", "/dev/null", file.Path)
	} else {
		if base == "" {
			empty, status, err := service.output(ctx, worktree, nil, "hash-object", "-t", "tree", "--stdin")
			if err != nil {
				return nil, false, err
			}
			if status != 0 {
				return nil, false, ErrGit
			}
			base = strings.TrimSpace(empty)
		}
		args = append(args, "-M", base, "--")
		switch file.Code {
		case "R":
			source.OldPath = file.From
			args = append(args, file.From)
		case "A":
			source.OldPath = ""
		case "D":
			source.NewPath = ""
		}
		args = append(args, file.Path)
	}
	var out diffOutput
	exit, err := service.git(ctx, worktree, &out, nil, args...)
	if err != nil {
		return nil, false, err
	}
	if exit != 0 && !(noIndex && exit == 1) {
		return nil, false, ErrGit
	}
	bytes := out.text
	if out.clipped && len(bytes) > 0 {
		start := len(bytes) - 1
		for start > 0 && !utf8.RuneStart(bytes[start]) {
			start--
		}
		if !utf8.FullRune(bytes[start:]) {
			bytes = bytes[:start]
		}
	}
	if !utf8.Valid(bytes) {
		return []api.ReviewBlock{{Source: source, VisibleText: "binary or non-utf-8 diff"}}, false, nil
	}
	content := strings.TrimSuffix(string(bytes), "\n")
	if content == "" {
		return []api.ReviewBlock{{Source: source, VisibleText: "no changes against the base"}}, false, nil
	}
	var blocks []api.ReviewBlock
	start := 0
	for offset := 0; offset < len(content); {
		end := strings.IndexByte(content[offset:], '\n')
		if end < 0 {
			end = len(content)
		} else {
			end += offset
		}
		line := content[offset:end]
		if source.Hunk == "" {
			switch line {
			case "--- /dev/null":
				source.OldPath = ""
			case "+++ /dev/null":
				source.NewPath = ""
			}
		}
		if m := hunkHeader.FindStringSubmatch(line); m != nil {
			if offset > start {
				blocks = append(blocks, api.ReviewBlock{Source: source, VisibleText: content[start : offset-1]})
			}
			start = offset
			source.Hunk = line
			source.OldStart, _ = strconv.Atoi(m[1])
			source.NewStart, _ = strconv.Atoi(m[3])
			source.OldCount, source.NewCount = 1, 1
			if m[2] != "" {
				source.OldCount, _ = strconv.Atoi(m[2])
			}
			if m[4] != "" {
				source.NewCount, _ = strconv.Atoi(m[4])
			}
		}
		offset = end + 1
	}
	blocks = append(blocks, api.ReviewBlock{Source: source, VisibleText: content[start:]})
	return blocks, out.clipped, nil
}
