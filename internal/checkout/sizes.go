package checkout

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type lineCounts struct {
	added, removed int
}

type paths struct {
	path, from string
}

// readSizes publishes sizes only after the complete pass. A deadline, or
// failure to read numstat, does not discard the rest of the checkout report.
func (service *Service) readSizes(ctx context.Context, folder string, repository *Repository, files []statusFile) {
	tracked := make(map[paths]int)
	sizes := make([]*lineCounts, len(files))
	for i, file := range files {
		if file.Code != "N" && file.Code != "U" && !file.submodule {
			tracked[paths{path: file.Path, from: file.From}] = i
		}
	}

	// Status detects renames against the index. A later rewrite can make
	// diff against HEAD report the same rename as a delete and an add.
	fragments := make(map[string]*lineCounts)
	var pending *lineCounts
	var renameFields int
	var from string
	fields := gitFields{take: func(field string) bool {
		switch renameFields {
		case 2:
			from = field
			renameFields--
		case 1:
			if i, ok := tracked[paths{path: field, from: from}]; ok {
				sizes[i] = pending
			}
			renameFields--
		default:
			added, rest, _ := strings.Cut(field, "\t")
			removed, path, found := strings.Cut(rest, "\t")
			if !found {
				return false
			}
			var counts *lineCounts
			if added != "-" || removed != "-" {
				a, aErr := strconv.Atoi(added)
				r, rErr := strconv.Atoi(removed)
				if aErr != nil || rErr != nil || a < 0 || r < 0 {
					return false
				}
				counts = &lineCounts{added: a, removed: r}
			}
			if path == "" {
				pending, renameFields = counts, 2
			} else if i, ok := tracked[paths{path: path}]; ok {
				sizes[i] = counts
			} else if counts != nil {
				fragments[path] = counts
			}
		}
		return true
	}}
	exit, err := service.git(ctx, folder, &fields, nil, "-c", "diff.autoRefreshIndex=false", "diff", "--numstat", "-z",
		"--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty", "-M", repository.baseOID, "--")
	if err != nil || exit != 0 || len(fields.pending) != 0 || renameFields != 0 {
		return
	}

	var total lineCounts
	complete, any := true, false
	for i, file := range files {
		if ctx.Err() != nil {
			return
		}
		if file.Code == "N" {
			sizes[i] = untrackedSize(filepath.Join(folder, file.Path))
		}
		if file.Code == "R" && !file.submodule && sizes[i] == nil {
			deleted, added := fragments[file.From], fragments[file.Path]
			if deleted != nil && deleted.added == 0 && added != nil && added.removed == 0 {
				sizes[i] = &lineCounts{added: added.added, removed: deleted.removed}
				delete(fragments, file.From)
				delete(fragments, file.Path)
			}
		}
		if size := sizes[i]; size != nil {
			any = true
			total.added += size.added
			total.removed += size.removed
		} else if file.listed < 0 {
			complete = false
		}
	}
	if ctx.Err() != nil {
		return
	}
	for i, file := range files {
		if size := sizes[i]; file.listed >= 0 && size != nil {
			row := &repository.Files[file.listed]
			row.Added, row.Removed = &size.added, &size.removed
		}
	}
	if complete && any {
		repository.Added, repository.Removed = &total.added, &total.removed
	}
}

func untrackedSize(path string) *lineCounts {
	const maximumSize = 1 << 20
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maximumSize {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maximumSize+1))
	if err != nil || len(content) > maximumSize || bytes.IndexByte(content, 0) >= 0 {
		return nil
	}
	count := bytes.Count(content, []byte{'\n'})
	if len(content) > 0 && content[len(content)-1] != '\n' {
		count++
	}
	return &lineCounts{added: count}
}
