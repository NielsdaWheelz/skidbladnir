package checkout

import (
	"context"
	"errors"
	"io"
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

// HunkRange reads the two logical ranges from an ordinary unified patch header.
func HunkRange(line string) (old, oldCount, next, newCount int, valid bool) {
	m := hunkHeader.FindStringSubmatch(line)
	if m == nil {
		return
	}
	for i, dest := range []*int{&old, &oldCount, &next, &newCount} {
		if m[i+1] == "" {
			*dest = 1
			continue
		}
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return 0, 0, 0, 0, false
		}
		*dest = n
	}
	return old, oldCount, next, newCount, true
}

var patchFlags = []string{"--no-ext-diff", "--no-textconv", "--no-color", "--no-indent-heuristic", "--submodule=short", "--src-prefix=a/", "--dst-prefix=b/"}

// A bare dash means stdin to Git's no-index comparison, even after --.
func noIndexPath(path string) string {
	if path == "-" {
		return "./-"
	}
	return path
}

func (service *Service) runDiff(ctx context.Context, folder string, out io.Writer, command string, noIndex bool, args ...string) error {
	prefix := []string{"--literal-pathspecs", "-c", "diff.autoRefreshIndex=false", "-c", "color.ui=false", command}
	exit, err := service.git(ctx, folder, out, nil, slices.Concat(prefix, patchFlags, args)...)
	if err == nil && exit != 0 && !(noIndex && exit == 1) {
		err = ErrGit
	}
	return err
}

func (service *Service) diffBase(ctx context.Context, worktree, oid string) (string, error) {
	if oid != "" {
		return oid, nil
	}
	empty, status, err := service.output(ctx, worktree, nil, "hash-object", "-t", "tree", "--stdin")
	if err == nil && status != 0 {
		err = ErrGit
	}
	return strings.TrimSpace(empty), err
}

// Diff admits the displayed worktree and row together. The immutable full oid
// from status names the base even if HEAD moves during the second git command.
func (service *Service) Diff(ctx context.Context, folder, worktree string, file File) ([]api.ReviewBlock, bool, error) {
	report, _, err := service.status(ctx, folder, nil)
	if err != nil {
		return nil, false, err
	}
	if report.Folder != worktree || report.Repository == nil || !slices.ContainsFunc(report.Repository.Files, func(row SizedFile) bool { return row.File() == file }) {
		return nil, false, ErrRowChanged
	}
	base := report.Repository.baseOID
	source := api.ReviewSource{Kind: "diff", Worktree: worktree, BaseOID: base, OldPath: file.Path, NewPath: file.Path}
	var args []string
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
		args = append(args, "--no-index", "--", "/dev/null", noIndexPath(file.Path))
	} else {
		base, err = service.diffBase(ctx, worktree, base)
		if err != nil {
			return nil, false, err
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
	if err := service.runDiff(ctx, worktree, &out, "diff", noIndex, args...); err != nil {
		return nil, false, err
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
	fileSource := source
	start := 0
	for offset := 0; offset < len(content); {
		end := strings.IndexByte(content[offset:], '\n')
		if end < 0 {
			end = len(content)
		} else {
			end += offset
		}
		line := content[offset:end]
		if strings.HasPrefix(line, "diff --git ") && start != offset {
			blocks = append(blocks, api.ReviewBlock{Source: source, VisibleText: content[start : offset-1]})
			start, source = offset, fileSource
		}
		if source.Hunk == "" {
			if path, found := strings.CutPrefix(line, "--- "); found {
				source.OldPath = patchPath(path, "a/", source.OldPath)
			}
			if path, found := strings.CutPrefix(line, "+++ "); found {
				source.NewPath = patchPath(path, "b/", source.NewPath)
			}
		}
		if old, oldCount, next, newCount, ok := HunkRange(line); ok {
			if offset > start {
				blocks = append(blocks, api.ReviewBlock{Source: source, VisibleText: content[start : offset-1]})
			}
			start = offset
			source.Hunk = line
			source.OldStart, source.OldCount = old, oldCount
			source.NewStart, source.NewCount = next, newCount
		}
		offset = end + 1
	}
	blocks = append(blocks, api.ReviewBlock{Source: source, VisibleText: content[start:]})
	return blocks, out.clipped, nil
}

func patchPath(path, prefix, original string) string {
	path = strings.TrimSuffix(path, "\t")
	if path == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(path, "\"") {
		decoded, err := strconv.Unquote(path)
		if err != nil {
			return original // a clipped header cannot identify a different path
		}
		path = decoded
	}
	if relative, found := strings.CutPrefix(path, prefix); found {
		return strings.TrimPrefix(relative, "./")
	}
	return original
}
