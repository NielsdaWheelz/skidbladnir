package checkout

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// HasCurrentFile checks the net change at just this literal working path.
func (service *Service) HasCurrentFile(ctx context.Context, workspace, worktree, path string) (bool, error) {
	var status []statusFile
	report, _, err := service.status(ctx, workspace, &status, path)
	if err != nil || report.Repository == nil || report.Folder != worktree {
		return false, err
	}
	files, err := service.workingChanges(ctx, worktree, report.Repository.baseOID, status, path, true, nil)
	return slices.ContainsFunc(files, func(file api.ReviewFile) bool {
		return file.Path == path && file.Code != "D"
	}), err
}

// Bound the file list independently of the rendered Git patch.
const maximumWorkingMetadata = 16 << 20

var errWorkingMetadata = fmt.Errorf("%w checkout change metadata exceeds 16 MiB.", ErrGit)

// A raw and numstat prefix can end halfway through a pipe write. Keep it separate
// from the bounded patch while preserving Git's own order within one observation.
type workingDiffOutput struct {
	names              bytes.Buffer
	patch              *diffOutput
	inPatch, oversized bool
}

func (out *workingDiffOutput) Write(p []byte) (int, error) {
	if out.inPatch {
		return out.patch.Write(p)
	}
	names := p
	var patch []byte
	if out.patch != nil {
		if bytes.HasSuffix(out.names.Bytes(), []byte{0}) && bytes.HasPrefix(p, []byte{0}) {
			names, patch, out.inPatch = nil, p[1:], true
		} else if i := bytes.Index(p, []byte{0, 0}); i >= 0 {
			names, patch, out.inPatch = p[:i+1], p[i+2:], true
		}
	}
	if len(names) > maximumWorkingMetadata-out.names.Len() {
		out.oversized = true
		return 0, errWorkingMetadata
	}
	out.names.Write(names)
	if len(patch) > 0 {
		out.patch.Write(patch)
	}
	return len(p), nil
}

// The section reader requests a patch, the picker also requests names, and opening a file requests only its name.
func (service *Service) workingChanges(ctx context.Context, worktree, oid string, status []statusFile, selected string, catalog bool, patch *diffOutput) ([]api.ReviewFile, error) {
	base, err := service.diffBase(ctx, worktree, oid)
	if err != nil {
		return nil, err
	}
	var writer io.Writer = patch
	var args []string
	metadata := workingDiffOutput{patch: patch}
	if catalog {
		writer = &metadata
		args = []string{"--raw", "--numstat", "-z"}
		if patch != nil {
			args = append(args, "--patch")
		}
	}
	args = append(args, "--ignore-submodules=dirty", "-M", base, "--")
	if selected != "" {
		args = append(args, selected)
	}
	err = service.runDiff(ctx, worktree, writer, "diff", false, args...)
	if metadata.oversized {
		return nil, errWorkingMetadata
	}
	if err != nil {
		return nil, err
	}
	metadataBytes := metadata.names.Len()
	var changes []api.ReviewFile
	if metadataBytes > 0 {
		raw, ok := bytes.CutSuffix(metadata.names.Bytes(), []byte{0})
		if !ok {
			return nil, ErrGit
		}
		changes, err = rawDiffFiles(raw)
		if err != nil {
			return nil, err
		}
	}
	for _, file := range status {
		if !catalog && patch.clipped {
			break
		}
		if file.Code != "N" || selected != "" && file.Path != selected {
			continue
		}
		info, err := os.Lstat(filepath.Join(worktree, file.Path))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if catalog {
			metadataBytes += len(file.Path) + 1
			if metadataBytes > maximumWorkingMetadata {
				return nil, errWorkingMetadata
			}
			changes = append(changes, api.ReviewFile{Code: "A", Path: file.Path})
		}
		if patch != nil && !patch.clipped {
			if err := service.runDiff(ctx, worktree, patch, "diff", true, "--no-index", "--", "/dev/null", noIndexPath(file.Path)); err != nil {
				return nil, err
			}
		}
	}
	return changes, nil
}

// Raw records carry the change types. Only numstat records have a net change
// against the base: an index edit and an opposing worktree edit can cancel.
func rawDiffFiles(raw []byte) ([]api.ReviewFile, error) {
	fields := bytes.Split(raw, []byte{0})
	codes := make(map[paths]string)
	for len(fields) >= 2 && bytes.HasPrefix(fields[0], []byte(":")) {
		header := strings.Fields(string(fields[0]))
		if len(header) != 5 || header[4] == "" {
			return nil, ErrGit
		}
		code := header[4][:1]
		file := paths{path: string(fields[1])}
		fields = fields[2:]
		if code == "R" || code == "C" {
			if len(fields) == 0 {
				return nil, ErrGit
			}
			file.from, file.path = file.path, string(fields[0])
			fields = fields[1:]
		}
		codes[file] = code
	}
	var changes []api.ReviewFile
	for len(fields) > 0 {
		_, name, ok := numstatField(string(fields[0]))
		if !ok {
			return nil, ErrGit
		}
		file := paths{path: name}
		fields = fields[1:]
		if name == "" {
			if len(fields) < 2 {
				return nil, ErrGit
			}
			file.from, file.path = string(fields[0]), string(fields[1])
			fields = fields[2:]
		}
		code, found := codes[file]
		if !found {
			return nil, ErrGit
		}
		changes = append(changes, api.ReviewFile{Code: code, From: file.from, Path: file.path})
	}
	return changes, nil
}
