package checkout

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrNotRepository = errors.New("the workspace is outside a git checkout")

// SectionDiff freezes an admitted checkout section or a commit still listed in it.
// Each history walk uses the full object names resolved by the new observation.
func (service *Service) SectionDiff(ctx context.Context, folder, worktree string, target api.ReviewCheckout) ([]api.ReviewBlock, bool, error) {
	if worktree == "" || !target.Valid() {
		return nil, false, ErrRowChanged
	}
	var files []statusFile
	var statusFiles *[]statusFile
	if target.Section == "uncommitted" {
		statusFiles = &files
	}
	report, _, err := service.status(ctx, folder, statusFiles)
	if err != nil {
		return nil, false, err
	}
	repo := report.Repository
	if report.Folder != worktree || repo == nil {
		return nil, false, ErrRowChanged
	}
	source := api.ReviewSource{Kind: "checkout", Scope: target.Section, Worktree: worktree, BaseOID: repo.baseOID}
	var out diffOutput
	if target.Section == "uncommitted" {
		if repo.Changed == 0 {
			return nil, false, ErrRowChanged
		}
		changed, err := service.workingChanges(ctx, worktree, repo.baseOID, files, "", true, &out)
		if err != nil {
			return nil, false, err
		}
		text := strings.TrimSuffix(string(out.text), "\n")
		if text != "" {
			return printablePatchBlocks(workingPatchBlocks(source, text, changed, out.clipped)), out.clipped, nil
		}
	} else {
		if err := service.readHistory(ctx, worktree, repo); err != nil {
			return nil, false, err
		}
		var commits *Commits
		if target.Section != "behind" {
			service.readPullRequest(ctx, &report, false)
		} else if repo.Upstream == nil || repo.Upstream.Behind == 0 || repo.OldCopies != 0 || repo.upstreamOID == "" {
			return nil, false, ErrRowChanged
		}
		switch target.Section {
		case "committed":
			commits = repo.Committed
		case "pushed":
			commits = repo.Pushed
		}
		present, absent := repo.revisionRange(target.Section)
		if target.Section != "behind" && (commits == nil || commits.Count == 0) {
			return nil, false, ErrRowChanged
		}
		if target.OID != "" {
			if !slices.Contains(commits.OIDs, target.OID) {
				return nil, false, ErrRowChanged
			}
			source.BaseOID = target.OID
			present, absent = []string{target.OID}, nil
		}
		args := []string{"--format=fuller", "--encoding=UTF-8", "--no-show-signature", "--no-notes", "--patch", "--diff-merges=first-parent"}
		if target.OID != "" {
			args = append(args, "-1")
		}
		args = append(args, present...)
		for _, oid := range absent {
			if oid != "" {
				args = append(args, "^"+oid)
			}
		}
		if err := service.runDiff(ctx, worktree, &out, "log", false, append(args, "--")...); err != nil {
			return nil, false, err
		}
	}
	content := strings.TrimSuffix(string(out.text), "\n")
	if content == "" {
		content = "no patch available"
	}
	return printablePatchBlocks(historyPatchBlocks(source, content)), out.clipped, nil
}

// Keep log prose intact. Only Git's ---/+++ pair before a hunk identifies the two sides.
func historyPatchBlocks(source api.ReviewSource, content string) []api.ReviewBlock {
	var blocks []api.ReviewBlock
	start, offset := 0, 0
	current := source
	inPatch, inHunk := false, false
	flush := func(end int) {
		if end > start {
			blocks = append(blocks, api.ReviewBlock{Source: current, VisibleText: strings.TrimSuffix(content[start:end], "\n")})
		}
		start = end
	}
	for row := range strings.SplitAfterSeq(content, "\n") {
		line := strings.TrimSuffix(row, "\n")
		if oid, isCommit := strings.CutPrefix(line, "commit "); isCommit && (len(oid) == 40 || len(oid) == 64) && strings.Trim(oid, "0123456789abcdef") == "" {
			flush(offset)
			current, inPatch, inHunk = source, false, false
			current.BaseOID = oid
		} else if strings.HasPrefix(line, "diff --") {
			flush(offset)
			current.OldPath, current.NewPath = "", ""
			inPatch, inHunk = strings.HasPrefix(line, "diff --git "), false
		} else if inPatch && !inHunk {
			if path, ok := strings.CutPrefix(line, "--- "); ok {
				current.OldPath = patchPath(path, "a/", "")
			}
			if path, ok := strings.CutPrefix(line, "+++ "); ok {
				current.NewPath = patchPath(path, "b/", "")
			}
			inHunk = strings.HasPrefix(line, "@@ ")
		}
		offset += len(row)
	}
	flush(len(content))
	return blocks
}
