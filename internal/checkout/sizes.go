package checkout

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type lineCount struct {
	added, removed int
	reason         string // empty for a measured pair, including zero
}

type paths struct {
	path, from string
}

// A blank path is followed by the original and current name in separate fields.
func numstatField(field string) (lineCount, string, bool) {
	added, rest, _ := strings.Cut(field, "\t")
	removed, name, ok := strings.Cut(rest, "\t")
	if !ok {
		return lineCount{}, "", false
	}
	if added == "-" && removed == "-" {
		return lineCount{reason: "binary"}, name, true
	}
	a, aErr := strconv.Atoi(added)
	r, rErr := strconv.Atoi(removed)
	return lineCount{added: a, removed: r}, name, aErr == nil && rErr == nil && a >= 0 && r >= 0
}

// numstat consumes the complete NUL-delimited result. A rename's counts are
// followed by separate source and destination fields, each of which may contain tabs.
func (service *Service) numstat(ctx context.Context, folder string, noIndex bool, args ...string) (map[paths]lineCount, bool) {
	records := make(map[paths]lineCount)
	var count lineCount
	var from string
	var remaining int
	fields := gitFields{take: func(field string) bool {
		switch remaining {
		case 2:
			from, remaining = field, 1
			return from != ""
		case 1:
			remaining = 0
		default:
			var path string
			var ok bool
			count, path, ok = numstatField(field)
			if !ok {
				return false
			}
			from, field = "", path
			if path == "" { // rename
				remaining = 2
				return true
			}
		}
		key := paths{field, from}
		if _, duplicate := records[key]; duplicate || field == "" {
			return false
		}
		records[key] = count
		return true
	}}
	err := service.runDiff(ctx, folder, &fields, "diff", noIndex, append([]string{"--numstat", "-z"}, args...)...)
	if err != nil || len(fields.pending) != 0 || remaining != 0 {
		return nil, false
	}
	return records, true
}

func (service *Service) readSizes(ctx context.Context, folder string, repository *Repository, files []statusFile) {
	base, err := service.diffBase(ctx, folder, repository.baseOID)
	var records map[paths]lineCount
	trackedOK := false
	if err == nil {
		records, trackedOK = service.numstat(ctx, folder, false, "--ignore-submodules=dirty", "-M", base, "--")
	}

	sizes := make([]lineCount, len(files))
	endpointUses := make(map[string]int)
	var unmatchedRenames []int
	// Consume exact identities first. A staged deletion and the untracked
	// replacement may share a name; only the first owns the tracked diff.
	for i, f := range files {
		sizes[i].reason = "unmeasured"
		if f.Code == "N" {
			if ctx.Err() == nil {
				sizes[i] = service.untrackedSize(ctx, folder, f.Path)
			}
			continue
		}
		endpointUses[f.Path]++
		if f.From != "" {
			endpointUses[f.From]++
		}
		key := paths{f.Path, f.From}
		count, found := records[key]
		if f.Code == "R" && !found {
			unmatchedRenames = append(unmatchedRenames, i)
		}
		switch {
		case f.lineCountReason != "":
			sizes[i].reason = f.lineCountReason
		case found:
			sizes[i] = count
		case trackedOK && f.Code != "R" && f.xy[0] != '.' && f.xy[1] != '.':
			// Opposing staged and unstaged edits may cancel against the base.
			sizes[i] = lineCount{}
		}
		delete(records, key)
	}

	for _, i := range unmatchedRenames {
		f := files[i]
		// A staged rename whose destination disappeared has just the old
		// deletion. A rewrite below Git's similarity threshold has both halves.
		if endpointUses[f.From] != 1 || endpointUses[f.Path] != 1 {
			continue
		}
		old, new := paths{path: f.From}, paths{path: f.Path}
		d, haveOld := records[old]
		a, haveNew := records[new]
		if f.xy == "RD" && haveOld && !haveNew && d.added == 0 {
			if f.lineCountReason == "" {
				sizes[i] = d
			}
			delete(records, old)
			continue
		}
		if f.lineCountReason == "" && haveOld && haveNew &&
			d.reason == "" && a.reason == "" && d.added == 0 && a.removed == 0 {
			sizes[i] = lineCount{added: a.added, removed: d.removed}
			delete(records, old)
			delete(records, new)
		}
	}

	// Any unclaimed diff marks a disagreement with status. Withhold a
	// total even when its path was never listed, and invalidate affected rows.
	unclaimed := make(map[string]bool)
	for key := range records {
		unclaimed[key.path] = true
		if key.from != "" {
			unclaimed[key.from] = true
		}
	}
	var total lineCount
	known, unknown := false, !trackedOK || len(unclaimed) != 0
	for i, f := range files {
		count := &sizes[i]
		if (unclaimed[f.Path] || unclaimed[f.From]) && f.Code != "U" {
			count.reason = "unmeasured"
		}
		switch count.reason {
		case "conflict", "unmeasured":
			unknown = true
		default:
			known = true
			total.added += count.added
			total.removed += count.removed
		}
		if f.listed >= 0 {
			row := &repository.Files[f.listed]
			row.LineCountReason = count.reason
			if count.reason == "" {
				row.Added, row.Removed = &count.added, &count.removed
			}
		}
	}
	switch {
	case !unknown:
		repository.LineCountCoverage = "complete"
		repository.Added, repository.Removed = &total.added, &total.removed
	case known:
		repository.LineCountCoverage = "partial"
	default:
		repository.LineCountCoverage = "unavailable"
	}
}

func (service *Service) untrackedSize(ctx context.Context, folder, path string) lineCount {
	const maximumSize = 1 << 20
	unknown := lineCount{reason: "unmeasured"}
	info, err := os.Lstat(filepath.Join(folder, path))
	if err != nil {
		return unknown
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return lineCount{reason: "special"}
	}
	if info.Mode().IsRegular() && info.Size() > maximumSize {
		return unknown
	}
	path = noIndexPath(path)
	records, ok := service.numstat(ctx, folder, true, "--no-index", "--", "/dev/null", path)
	if count, found := records[paths{path: path, from: "/dev/null"}]; ok && found && len(records) == 1 {
		return count
	}
	return unknown
}
