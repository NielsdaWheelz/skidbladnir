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
	"strconv"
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
	ObservedAt time.Time   `json:"observedAt"`
	Home       string      `json:"home"`                 // the host's home, so a client can draw ~
	Folder     string      `json:"folder"`               // absolute
	Repository *Repository `json:"repository,omitempty"` // absent: not in git
}

type Repository struct {
	baseOID    string           // full object named by the same status read as Files
	WorktreeOf string           `json:"worktreeOf,omitempty"` // linked worktrees only
	SharedWith []api.SessionRef `json:"sharedWith,omitempty"`
	Branch     string           `json:"branch,omitempty"` // absent: detached
	Head       string           `json:"head,omitempty"`   // seven hex; absent: no commit
	Changed    int              `json:"changed"`
	Files      []File           `json:"files,omitempty"`
	Upstream   *Upstream        `json:"upstream,omitempty"` // absent: no remote branch
	Default    *Default         `json:"default,omitempty"`  // absent: origin names none
	FetchedAt  *time.Time       `json:"fetchedAt,omitempty"`
}

type File = api.ReviewFile

type Upstream struct {
	Ahead  int `json:"ahead"`
	Behind int `json:"behind"`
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
		"HOME=" + home, "PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_CEILING_DIRECTORIES=" + home,
	}}
}

// Read reports folder's checkout. others lists every other session on this host;
// Read calls it at most once, and only inside a repository. ctx bounds the whole
// read: its deadline anywhere is ErrSlow.
func (service *Service) Read(ctx context.Context, folder string, others func(context.Context) ([]Standing, error)) (Report, error) {
	report, common, err := service.status(ctx, folder)
	if err != nil || report.Repository == nil {
		return report, err
	}
	top, repository := report.Folder, report.Repository

	// Only rev-list proves origin/HEAD resolves, and it needs a commit: with none there is no default.
	if repository.Head != "" {
		name, exit, err := service.output(ctx, top, nil, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
		if err != nil {
			return Report{}, err
		}
		if exit == 0 {
			// The full name, since --short adds "remotes/" when a local branch is named like the remote one.
			branch, found := strings.CutPrefix(strings.TrimSuffix(name, "\n"), "refs/remotes/origin/")
			if !found || branch == "" {
				return Report{}, ErrGit
			}
			ahead, exit, err := service.output(ctx, top, nil, "rev-list", "--count", "refs/remotes/origin/HEAD..HEAD")
			if err != nil {
				return Report{}, err
			}
			count, parseErr := strconv.Atoi(strings.TrimSuffix(ahead, "\n"))
			switch {
			case exit != 0: // a dangling origin/HEAD names no default
			case parseErr != nil:
				return Report{}, ErrGit
			default:
				repository.Default = &Default{Name: branch, Ahead: count}
			}
		}
	}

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
		relative, err := filepath.Rel(top, standing.Folder)
		if err != nil || !filepath.IsLocal(relative) {
			continue
		}
		// A folder below the top may hold a nested checkout. Observe each
		// spelling once, after the session inventory, for all its occupants.
		if _, seen := shared[standing.Folder]; !seen && relative != "." {
			theirs, exit, err := service.output(ctx, standing.Folder, nil, "rev-parse", "--path-format=absolute", "--show-toplevel")
			if err != nil {
				return Report{}, err
			}
			shared[standing.Folder] = exit == 0 && theirs == top+"\n"
		}
		if relative == "." || shared[standing.Folder] {
			repository.SharedWith = append(repository.SharedWith, standing.Ref)
		}
		candidates++
		if candidates == maximumSharers {
			break
		}
	}
	return report, nil
}

// status freezes the status rows and their full base oid in one git observation.
func (service *Service) status(ctx context.Context, folder string) (Report, string, error) {
	report := Report{ObservedAt: time.Now().UTC(), Home: service.home, Folder: folder}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return Report{}, "", ErrFolder
	}
	if service.gitPath == "" {
		return Report{}, "", ErrNoGit
	}
	var stderr capped
	located, exit, err := service.output(ctx, folder, &stderr, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--git-dir")
	if err != nil {
		return Report{}, "", err
	}
	// skid reads one line of git's error text: git has no other sign for "not a repository".
	if exit != 0 && strings.HasPrefix(stderr.buffer.String(), "fatal: not a git repository") {
		return report, "", nil
	}
	lines := strings.Split(located, "\n")
	if exit != 0 || len(lines) != 4 || lines[3] != "" {
		return Report{}, "", ErrGit
	}
	top, common := lines[0], lines[1]
	report.Folder = top
	repository := &Repository{}
	if common != lines[2] {
		repository.WorktreeOf = strings.TrimSuffix(filepath.Base(common), ".git")
		if filepath.Base(common) == ".git" {
			repository.WorktreeOf = filepath.Base(filepath.Dir(common))
		}
	}

	stream := statusStream{repository: repository}
	exit, err = service.git(ctx, top, &stream, nil, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--ignore-submodules=all")
	if err != nil {
		return Report{}, "", err
	}
	if exit != 0 || stream.malformed || len(stream.field) != 0 || stream.renamed != "" {
		return Report{}, "", ErrGit
	}

	report.Repository = repository
	return report, common, nil
}
