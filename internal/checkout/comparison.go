package checkout

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// DiffRefs lists only branches already present on the workspace host.
func (s *Service) DiffRefs(ctx context.Context, workspace string) ([]string, error) {
	refs, code, err := s.output(ctx, workspace, nil, "for-each-ref", "--format=%(refname)%09%(symref)", "refs/heads/", "refs/remotes/")
	if err != nil || code != 0 {
		if err == nil {
			err = ErrGit
		}
		return nil, err
	}
	var names []string
	for line := range strings.SplitSeq(refs, "\n") {
		ref, sym, ok := strings.Cut(line, "\t")
		if ok && sym == "" && utf8.ValidString(ref) && api.ValidDiffBase(ref) {
			names = append(names, ref)
		}
	}
	return names, nil
}

func (s *Service) automaticDiffBase(ctx context.Context, folder string, repo *Repository) (string, error) {
	if repo.Branch == "" || repo.baseOID == "" {
		return "", nil
	}
	// Prefer the configured comparison, then the primary remote's default,
	// then main/master. A local branch cannot be its own automatic base.
	refs, err := s.DiffRefs(ctx, folder)
	if err != nil {
		return "", err
	}
	read := func(args ...string) string {
		if err != nil {
			return ""
		}
		var value string
		var status int
		value, status, err = s.output(ctx, folder, nil, args...)
		if status != 0 {
			return ""
		}
		return strings.TrimSuffix(value, "\n")
	}
	config := "branch." + repo.Branch + "."
	if exact := read("config", "--get", config+"t3-merge-base-ref"); slices.Contains(refs, exact) {
		return exact, err
	}
	configured := read("config", "--get", config+"t3-merge-base")
	if configured == "" {
		configured = read("config", "--get", config+"gh-merge-base")
	}
	if strings.Contains(configured, "/") {
		for _, ref := range []string{configured, "refs/heads/" + configured, "refs/remotes/" + configured} {
			if slices.Contains(refs, ref) {
				return ref, err
			}
		}
	}
	if configured != repo.Branch && slices.Contains(refs, "refs/heads/"+configured) {
		tracked := read("rev-parse", "--symbolic-full-name", "--verify", "--end-of-options", configured+"@{upstream}")
		if strings.HasPrefix(tracked, "refs/remotes/") && slices.Contains(refs, tracked) {
			return tracked, err
		}
	}
	remotes := strings.Split(read("remote"), "\n")
	primary := remotes[0]
	if slices.Contains(remotes, "origin") {
		primary = "origin"
	}
	remotePrefix := "refs/remotes/" + primary + "/"
	def := ""
	if primary != "" {
		def = strings.TrimPrefix(read("symbolic-ref", "--quiet", remotePrefix+"HEAD"), remotePrefix)
	}
	for _, branch := range []string{configured, def, "main", "master"} {
		if branch == "" {
			continue
		}
		if branch == repo.Branch && repo.Upstream != nil && slices.Contains(refs, "refs/remotes/"+repo.Upstream.Name) {
			return "refs/remotes/" + repo.Upstream.Name, err
		}
		if primary != "" && slices.Contains(refs, remotePrefix+branch) {
			return remotePrefix + branch, err
		}
		if branch != repo.Branch && slices.Contains(refs, "refs/heads/"+branch) {
			return "refs/heads/" + branch, err
		}
	}
	return "", err
}

// CurrentDiff compares the entire working tree to HEAD or to the selected
// branch's shared ancestor. Capture each ref as an object before reading Git's patch.
func (s *Service) CurrentDiff(ctx context.Context, workspace, selection string) ([]api.ReviewBlock, bool, string, error) {
	var files []statusFile
	report, _, err := s.status(ctx, workspace, &files)
	if err != nil {
		return nil, false, "", err
	}
	repo := report.Repository
	if repo == nil {
		return nil, false, "", ErrNotRepository
	}
	source := api.ReviewSource{Kind: "checkout", Scope: "uncommitted", Worktree: report.Folder, BaseOID: repo.baseOID}
	base := selection
	if base != "" {
		source.Scope = "branch"
	}
	if base == "automatic" {
		base, err = s.automaticDiffBase(ctx, report.Folder, repo)
		if err != nil {
			return nil, false, "", err
		}
	}
	if base != "" {
		oid, status, err := s.output(ctx, report.Folder, nil, "show-ref", "--verify", "--hash", "--", base)
		if err != nil {
			return nil, false, "", err
		}
		if status != 0 {
			return nil, false, "", fmt.Errorf("comparison branch no longer exists: %w", ErrChanged)
		}
		common, status, err := s.output(ctx, report.Folder, nil, "merge-base", "--end-of-options", strings.TrimSpace(oid), repo.baseOID)
		if err != nil {
			return nil, false, "", err
		}
		if status != 0 {
			return nil, false, "", fmt.Errorf("comparison branch and HEAD have no common commit: %w", ErrChanged)
		}
		source.BaseOID = strings.TrimSpace(common)
	}
	if source.BaseOID != repo.baseOID && slices.ContainsFunc(files, func(f statusFile) bool { return f.Code == "N" }) {
		scratch, err := os.MkdirTemp("", "skid-diff-")
		if err != nil {
			return nil, false, "", err
		}
		defer os.RemoveAll(scratch)
		projected := *s
		index := filepath.Join(scratch, "index")
		projected.environment = slices.Concat(s.environment, []string{"GIT_INDEX_FILE=" + index})
		if err := projected.includeUntracked(ctx, report, index, files); err != nil {
			return nil, false, "", err
		}
		s, files = &projected, nil
	}
	var out diffOutput
	changed, err := s.workingChanges(ctx, report.Folder, source.BaseOID, files, "", true, &out)
	if err != nil || len(changed) == 0 {
		return []api.ReviewBlock{}, false, base, err
	}
	text := strings.TrimSuffix(strings.ToValidUTF8(string(out.text), "�"), "\n")
	return workingPatchBlocks(source, text, changed, out.clipped), out.clipped, base, nil
}

// A path absent from HEAD can still exist in the merge base. Give Git one
// disposable index so it can pair names, compare modes and cancel equal bytes.
// --info-only registers paths without writing any blobs to the repository.
func (s *Service) includeUntracked(ctx context.Context, report Report, index string, files []statusFile) error {
	current, err := os.ReadFile(filepath.Join(report.Repository.gitDir, "index"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if err = os.WriteFile(index, current, 0600); err != nil {
			return err
		}
		// Force a content check for racy entries copied from the live index.
		if err = os.Chtimes(index, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
			return err
		}
	}
	empty, code, err := s.output(ctx, report.Folder, nil, "hash-object", "--stdin")
	if err != nil {
		return err
	}
	if code != 0 {
		return ErrGit
	}
	removed := make(map[string]bool)
	for _, f := range files {
		if strings.HasPrefix(f.xy, "D") {
			removed[f.Path] = true
		}
		if strings.HasPrefix(f.xy, "R") {
			removed[f.From] = true
		}
	}
	var entries strings.Builder
	for _, f := range files {
		if f.Code != "N" || removed[f.Path] {
			continue
		}
		info, err := os.Lstat(filepath.Join(report.Folder, f.Path))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		mode := "100644"
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			mode = "120000"
		case !info.Mode().IsRegular():
			continue
		case info.Mode()&0111 != 0:
			mode = "100755"
		}
		fmt.Fprintf(&entries, "%s %s\t%s\x00", mode, strings.TrimSpace(empty), f.Path)
		if entries.Len() > maximumWorkingMetadata {
			return errWorkingMetadata
		}
	}
	cmd := s.gitCommand(ctx, report.Folder, "-c", "core.hooksPath=/dev/null", "-c", "core.splitIndex=false", "-c", "splitIndex.sharedIndexExpire=never", "update-index", "--add", "--info-only", "-z", "--index-info")
	cmd.Stdin = strings.NewReader(entries.String())
	return runCommand(ctx, cmd)
}
