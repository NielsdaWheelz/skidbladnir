// Package checkout reads what git holds in the folder a session's pane stands in.
// Its git fetches nothing and takes no optional locks, so it writes no index;
// status still runs the repository's clean filters, which may write.
package checkout

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The four expected failures. Each one's text is the host's sentence for it.
var (
	ErrNoGit  = errors.New("git was not found.")
	ErrSlow   = errors.New("the read took too long.")
	ErrFolder = errors.New("the folder cannot be read.")
	ErrGit    = errors.New("git failed in this folder.")
)

// Report is the checkout document. Optional members are omitted, never null.
type Report struct {
	ObservedAt                time.Time    `json:"observedAt"`
	Home                      string       `json:"home"`                 // the host's home, so a client can draw ~
	Folder                    string       `json:"folder"`               // absolute
	Repository                *Repository  `json:"repository,omitempty"` // absent: not in git
	Next                      []string     `json:"next,omitempty"`
	Push                      *PushOffer   `json:"push,omitempty"`
	Running                   *Running     `json:"running,omitempty"`
	Last                      *Last        `json:"last,omitempty"`
	PullRequest               *PullRequest `json:"pullRequest,omitempty"`
	PullRequestTarget         string       `json:"pullRequestTarget,omitempty"` // opaque identity for same-target reconciliation
	CanCreatePullRequest      bool         `json:"canCreatePullRequest,omitempty"`
	PullRequestOutcomeUnknown bool         `json:"pullRequestOutcomeUnknown,omitempty"`

	reviewTarget reviewTarget
	reviewHead   string
}

type Repository struct {
	gitDir       string
	baseOID      string // full object named by the same status read as Files
	upstreamOID  string
	defaultOID   string
	pushedBases  []string
	mergedPRHead string

	WorktreeOf string           `json:"worktreeOf,omitempty"` // linked worktrees only
	SharedWith []api.SessionRef `json:"sharedWith,omitempty"`
	Branch     string           `json:"branch,omitempty"` // absent: detached
	Head       string           `json:"head,omitempty"`   // seven hex; absent: no commit
	Changed    int              `json:"changed"`
	Files      []SizedFile      `json:"files,omitempty"`
	Upstream   *Upstream        `json:"upstream,omitempty"` // absent: no configured upstream
	RemoteGone bool             `json:"remoteGone,omitempty"`
	Conflicts  int              `json:"conflicts,omitempty"`
	Operation  string           `json:"operation,omitempty"`
	Shallow    bool             `json:"shallow,omitempty"`
	Committed  *Commits         `json:"committed,omitempty"`
	Pushed     *Commits         `json:"pushed,omitempty"`
	OldCopies  int              `json:"oldCopies,omitempty"`
	Default    *Default         `json:"default,omitempty"` // absent: origin names none
	FetchedAt  *time.Time       `json:"fetchedAt,omitempty"`

	Added             *int   `json:"added,omitempty"`
	Removed           *int   `json:"removed,omitempty"`
	LineCountCoverage string `json:"lineCountCoverage,omitempty"`
}

type File = api.ReviewFile

type SizedFile struct {
	File
	Added           *int   `json:"added,omitempty"`
	Removed         *int   `json:"removed,omitempty"`
	LineCountReason string `json:"lineCountReason,omitempty"`
}

type Upstream struct {
	Name   string `json:"name"`
	Ahead  int    `json:"ahead"`
	Behind int    `json:"behind"`
}

type Commits struct {
	Count    int      `json:"count"`
	Subjects []string `json:"subjects"`
	OIDs     []string `json:"oids"`
}

type Default struct {
	Name  string `json:"name"`
	Ahead int    `json:"ahead"`
}

// Standing is another session and the folder its pane stands in.
type Standing struct {
	Ref    api.SessionRef
	Folder string
}

const maximumSharers = 8

type Service struct {
	home        string
	gitPath     string // "": no git on this host
	environment []string
}

func New(home, gitPath string) *Service {
	return &Service{home: home, gitPath: gitPath, environment: []string{
		"HOME=" + home, "PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_CEILING_DIRECTORIES=" + home,
	}}
}

// Read reports folder's checkout. others lists every other session on this host;
// Read calls it at most once, and only inside a repository. Pass nil to omit
// the inventory read. A deadline yields ErrSlow until the optional size read begins.
func (service *Service) Read(ctx context.Context, folder string, others func(context.Context) ([]Standing, error)) (Report, error) {
	var files []statusFile
	report, common, err := service.status(ctx, folder, &files)
	if err != nil || report.Repository == nil {
		return report, err
	}
	top, repository := report.Folder, report.Repository

	if err := service.readHistory(ctx, top, repository); err != nil {
		return Report{}, err
	}
	report.Push = service.readPush(ctx, top, repository)

	fetchHeads := []string{filepath.Join(common, "FETCH_HEAD")}
	worktrees, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Report{}, err
	}
	for _, worktree := range worktrees {
		if worktree.IsDir() { // a file there is no worktree; git's prune removes it
			fetchHeads = append(fetchHeads, filepath.Join(common, "worktrees", worktree.Name(), "FETCH_HEAD"))
		}
	}
	for _, path := range fetchHeads {
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Report{}, err
		}
		if modified := info.ModTime(); repository.FetchedAt == nil || modified.After(*repository.FetchedAt) {
			repository.FetchedAt = &modified
		}
	}

	if others != nil {
		standings, err := others(ctx)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return Report{}, ErrSlow
			}
			return Report{}, err
		}
		shared := make(map[string]bool)
		candidates := 0
		for _, standing := range standings {
			// Git reports a physical top. The inventory can still name its
			// panes through a symlink, such as /var on macOS.
			folder, err := filepath.EvalSymlinks(standing.Folder)
			if err != nil || !filepath.IsAbs(folder) {
				continue
			}
			relative, err := filepath.Rel(top, folder)
			if err != nil || !filepath.IsLocal(relative) {
				continue
			}
			// A folder below the top may hold a nested checkout. Observe
			// each directory once for all its occupants.
			if _, seen := shared[folder]; !seen && relative != "." {
				theirs, exit, err := service.output(ctx, folder, nil, "rev-parse", "--path-format=absolute", "--show-toplevel")
				if err != nil {
					return Report{}, err
				}
				shared[folder] = exit == 0 && theirs == top+"\n"
			}
			if relative == "." || shared[folder] {
				repository.SharedWith = append(repository.SharedWith, standing.Ref)
			}
			candidates++
			if candidates == maximumSharers {
				break
			}
		}
	}
	if len(files) > 0 {
		service.readSizes(ctx, top, repository, files)
	}
	return report, nil
}

// status freezes the status rows and their full base oid in one git observation.
func (service *Service) status(ctx context.Context, folder string, files *[]statusFile, pathspec ...string) (Report, string, error) {
	report := Report{ObservedAt: time.Now().UTC(), Home: service.home, Folder: folder}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return Report{}, "", ErrFolder
	}
	if service.gitPath == "" {
		return Report{}, "", ErrNoGit
	}
	var stderr capped
	located, exit, err := service.output(ctx, folder, &stderr, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--git-dir", "--is-shallow-repository")
	if err != nil {
		return Report{}, "", err
	}
	// skid reads one line of git's error text: git has no other sign for "not a repository".
	if exit != 0 && strings.HasPrefix(stderr.buffer.String(), "fatal: not a git repository") {
		return report, "", nil
	}
	lines := strings.Split(located, "\n")
	if exit != 0 || len(lines) != 5 || (lines[3] != "true" && lines[3] != "false") || lines[4] != "" {
		return Report{}, "", ErrGit
	}
	top, common := lines[0], lines[1]
	report.Folder = top
	repository := &Repository{gitDir: lines[2], Shallow: lines[3] == "true"}
	if common != lines[2] {
		repository.WorktreeOf = strings.TrimSuffix(filepath.Base(common), ".git")
		if filepath.Base(common) == ".git" {
			repository.WorktreeOf = filepath.Base(filepath.Dir(common))
		}
	}

	for _, marker := range [...]struct{ file, operation string }{
		{"rebase-merge", "rebase"}, {"rebase-apply", "rebase"}, {"MERGE_HEAD", "merge"},
		{"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"},
	} {
		if _, err := os.Stat(filepath.Join(repository.gitDir, marker.file)); err == nil {
			repository.Operation = marker.operation
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return Report{}, "", err
		}
	}

	stream := statusStream{repository: repository, files: files}
	fields := gitFields{take: stream.take}
	args := []string{"--literal-pathspecs", "status", "--porcelain=v2", "--branch", "--ahead-behind", "-z", "--untracked-files=all", "--renames", "--ignore-submodules=dirty", "--"}
	exit, err = service.git(ctx, top, &fields, nil, append(args, pathspec...)...)
	if err != nil {
		return Report{}, "", err
	}
	if exit != 0 || len(fields.pending) != 0 || stream.renamed.Path != "" {
		return Report{}, "", ErrGit
	}

	report.Repository = repository
	return report, common, nil
}

// RepositoryRoot identifies the repository containing a selected working file, if any.
func (service *Service) RepositoryRoot(ctx context.Context, folder string) string {
	if service == nil {
		return ""
	}
	root, exit, err := service.output(ctx, folder, nil, "rev-parse", "--path-format=absolute", "--show-toplevel")
	root = strings.TrimSuffix(root, "\n")
	if err != nil || exit != 0 || !filepath.IsAbs(root) {
		return ""
	}
	return root
}
