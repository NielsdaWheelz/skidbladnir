package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
)

type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Checks string `json:"checks,omitempty"`
	State  string `json:"state"`
}

type forgePullRequest struct {
	PullRequest
	HeadRefOID        string
	IsCrossRepository bool
	StatusCheckRollup []struct {
		Status     string
		Conclusion string
		State      string
	}
}

func (service *Service) readPullRequest(ctx context.Context, report *Report, canWrite bool) (*PullRequest, bool) {
	repo := report.Repository
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	origin, branch := service.forgeTarget(ctx, *report)
	if origin == "" {
		return nil, false
	}
	rows, err := service.forgePullRequests(ctx, report.Folder, origin, repo.Default.Name, branch)
	if err != nil {
		return nil, false
	}
	var show *forgePullRequest
	for i := range rows {
		row := &rows[i]
		if row.IsCrossRepository || row.Number <= 0 || !gitOID(row.HeadRefOID) {
			continue
		}
		switch row.State {
		case "OPEN":
			if show == nil || show.State != "OPEN" {
				show = row
			}
		case "MERGED":
			if repo.mergedPRHead == "" && service.ancestor(ctx, report.Folder, row.HeadRefOID, repo.baseOID) {
				adjusted := *repo
				adjusted.mergedPRHead = row.HeadRefOID
				present, absent := adjusted.revisionRange("committed")
				committed, commitErr := service.logCommits(ctx, report.Folder, present, absent)
				present, absent = adjusted.revisionRange("pushed")
				pushed, pushErr := service.logCommits(ctx, report.Folder, present, absent)
				if commitErr == nil && pushErr == nil {
					adjusted.Committed, adjusted.Pushed = committed, pushed
					*repo = adjusted
					if show == nil || show.State == "CLOSED" {
						show = row
					}
				}
			}
		case "CLOSED":
			if show == nil && row.HeadRefOID == repo.upstreamOID {
				show = row
			}
		}
	}
	if show != nil && (show.State != "MERGED" || show.HeadRefOID == repo.upstreamOID || show.HeadRefOID == repo.baseOID) {
		show.Checks = checkSummary(*show)
		return &show.PullRequest, false
	}
	return nil, canWrite && repo.Upstream != nil && !repo.RemoteGone && !repo.Shallow &&
		repo.Pushed != nil && repo.Pushed.Count > 0 && repo.baseOID == repo.upstreamOID
}

func (service *Service) ancestor(ctx context.Context, folder, ancestor, descendant string) bool {
	if ancestor == descendant {
		return true
	}
	exit, err := service.git(ctx, folder, nil, nil, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil && exit == 0
}

func gitOID(value string) bool {
	return (len(value) == 40 || len(value) == 64) && strings.Trim(value, "0123456789abcdef") == ""
}

// The sidebar owns PRs for the checkout's origin repository and its default
// branch. Explicit gh selectors prevent a configured gh default from replacing
// the repository and prevent gh from implicitly pushing or forking.
func (service *Service) forgeTarget(ctx context.Context, report Report) (origin, branch string) {
	repo := report.Repository
	if repo == nil || repo.Default == nil || repo.Branch == "" || repo.Branch == repo.Default.Name || repo.baseOID == "" ||
		repo.Committed == nil && repo.Pushed == nil {
		return "", ""
	}
	branch = repo.Branch
	if repo.Upstream != nil {
		tracking, status, err := service.output(ctx, report.Folder, nil, "for-each-ref",
			"--format=%(upstream:remotename)%00%(upstream:remoteref)", "refs/heads/"+repo.Branch)
		var tracked bool
		branch, tracked = strings.CutPrefix(strings.TrimSuffix(tracking, "\n"), "origin\x00refs/heads/")
		if err != nil || status != 0 || !tracked || branch == "" {
			return "", ""
		}
	}
	if _, err := exec.LookPath("gh"); err != nil {
		return "", ""
	}
	raw, exit, err := service.output(ctx, report.Folder, nil, "remote", "get-url", "origin")
	if err != nil || exit != 0 {
		return "", ""
	}
	raw = strings.TrimSpace(raw)
	if path, ok := strings.CutPrefix(raw, "git@github.com:"); ok {
		raw = "ssh://git@github.com/" + path
	}
	remote, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(remote.Hostname(), "github.com") ||
		remote.Scheme != "ssh" && remote.Scheme != "https" || remote.RawQuery != "" || remote.Fragment != "" {
		return "", ""
	}
	path := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(remote.Path, "/"), "/"), ".git")
	owner, repoName, found := strings.Cut(path, "/")
	if !found || owner == "" || repoName == "" || strings.Contains(repoName, "/") {
		return "", ""
	}
	return "github.com/" + path, branch
}

func (service *Service) forgeCommand(ctx context.Context, folder string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "gh", args...)
	command.Dir = folder
	command.Env = slices.Concat(service.environment, []string{"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1"})
	return command
}

func (service *Service) forgePullRequests(ctx context.Context, folder, origin, base, branch string) ([]forgePullRequest, error) {
	var encoded capped
	command := service.forgeCommand(ctx, folder, "pr", "list", "--repo", origin, "--base", base, "--head", branch, "--state", "all",
		"--limit", "100", "--json", "number,url,state,headRefOid,isCrossRepository,statusCheckRollup")
	command.Stdout = &encoded
	if err := runCommand(ctx, command); err != nil {
		return nil, err
	}
	var rows []forgePullRequest
	if json.Unmarshal(encoded.buffer.Bytes(), &rows) != nil || rows == nil {
		return nil, errors.New("gh returned unreadable pull requests.")
	}
	return rows, nil
}

func checkSummary(pr forgePullRequest) string {
	summary := ""
	for _, check := range pr.StatusCheckRollup {
		switch {
		case check.State == "ERROR", check.State == "FAILURE":
			return "checks fail"
		case check.Status == "COMPLETED":
			switch check.Conclusion {
			case "SUCCESS", "NEUTRAL", "SKIPPED":
				if summary == "" {
					summary = "checks pass"
				}
			default:
				return "checks fail"
			}
		case check.State == "SUCCESS":
			if summary == "" {
				summary = "checks pass"
			}
		default:
			summary = "checks pending"
		}
	}
	return summary
}

func (service *Service) createPullRequest(report Report, profile agentruntime.Profile) error {
	repo := report.Repository
	scratch, err := os.MkdirTemp("", "skid-pull-request-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	origin, branch := service.forgeTarget(ctx, report)
	if origin == "" {
		cancel()
		return ErrChanged
	}
	text, err := service.writeMessage(ctx, report, profile, scratch, prPrompt, nil, []string{repo.defaultOID + "..." + repo.upstreamOID})
	cancel()
	if err != nil {
		return err
	}

	ctx, cancel = context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fresh, err := service.Read(ctx, report.Folder, nil)
	if err != nil {
		return err
	}
	current := fresh.Repository
	if current == nil || current.gitDir != repo.gitDir || current.Branch != repo.Branch ||
		current.baseOID != repo.baseOID || current.upstreamOID != repo.upstreamOID || current.defaultOID != repo.defaultOID {
		return ErrChanged
	}
	currentOrigin, currentBranch := service.forgeTarget(ctx, fresh)
	if currentOrigin != origin || currentBranch != branch {
		return ErrChanged
	}
	_, offer := service.readPullRequest(ctx, &fresh, true)
	if !offer || !slices.Equal(nextSteps(current, profile, offer), []string{"pr"}) {
		return ErrChanged
	}
	command := service.forgeCommand(ctx, fresh.Folder, "pr", "create", "--repo", origin, "--base", current.Default.Name, "--head", branch, "--title", text.Subject, "--body", text.Body)
	return runCommand(ctx, command)
}
