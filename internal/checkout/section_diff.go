package checkout

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrNotRepository = errors.New("the workspace is outside a git checkout")

// CurrentDiff reads the checkout containing the already verified workspace.
func (service *Service) CurrentDiff(ctx context.Context, workspace string) ([]api.ReviewBlock, bool, error) {
	return service.sectionDiff(ctx, workspace, "", api.ReviewCheckout{Section: "uncommitted"})
}

// SectionDiff freezes an admitted checkout section or a commit still listed in it.
// Each history walk uses the full object names resolved by the new observation.
func (service *Service) SectionDiff(ctx context.Context, folder, worktree string, target api.ReviewCheckout) ([]api.ReviewBlock, bool, error) {
	if worktree == "" {
		return nil, false, ErrRowChanged
	}
	return service.sectionDiff(ctx, folder, worktree, target)
}

func (service *Service) sectionDiff(ctx context.Context, folder, worktree string, target api.ReviewCheckout) ([]api.ReviewBlock, bool, error) {
	if !target.Valid() {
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
	current := worktree == ""
	if !current && (report.Folder != worktree || repo == nil) {
		return nil, false, ErrRowChanged
	}
	if repo == nil {
		return nil, false, ErrNotRepository
	}
	worktree = report.Folder
	source := api.ReviewSource{Kind: "checkout", Scope: target.Section, Worktree: worktree, BaseOID: repo.baseOID}
	var out diffOutput
	var changed []api.ReviewFile
	if target.Section == "uncommitted" {
		if repo.Changed == 0 {
			if current {
				return []api.ReviewBlock{}, false, nil
			}
			return nil, false, ErrRowChanged
		}
		changed, err = service.workingChanges(ctx, worktree, repo.baseOID, files, "", current, &out)
		if err != nil {
			return nil, false, err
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
	content := strings.TrimSuffix(strings.ToValidUTF8(string(out.text), "�"), "\n")
	if content == "" {
		content = "no patch available"
	}
	if current && len(changed) > 0 {
		return workingPatchBlocks(source, content, changed, out.clipped), out.clipped, nil
	}
	return []api.ReviewBlock{{Source: source, VisibleText: content}}, out.clipped, nil
}
