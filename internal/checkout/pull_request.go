package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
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

// A review belongs to the published head and base in this repository.
type reviewTarget struct {
	origin, base, head string
}

// retainedReview is a read observed before a write or the result of a create.
// A create which may have reached GitHub has a target but may have no PR yet.
type retainedReview struct {
	target  reviewTarget
	headOID string
	pr      *PullRequest
}

// Resolve the Git target separately from whether GitHub answered. A timeout
// resolving the target cannot invalidate a receipt for an earlier observation.
func (service *Service) readPullRequest(ctx context.Context, report *Report, canWrite bool) (targetKnown, listed bool) {
	repo := report.Repository
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	target, known := service.forgeTarget(ctx, *report)
	report.reviewTarget = target
	if target.origin == "" {
		return known, false
	}
	rows, err := service.forgePullRequests(ctx, report.Folder, target.origin, target.base, target.head)
	if err != nil {
		return true, false
	}
	complete := len(rows) < maxForgePullRequests
	mergedHead := ""
	var show *forgePullRequest
	for i := range rows {
		row := &rows[i]
		if row.IsCrossRepository {
			continue
		}
		if row.Number <= 0 || !gitOID(row.HeadRefOID) || PullRequestNumber(row.URL) != row.Number {
			complete = false
			continue
		}

		switch row.State {
		case "OPEN":
			if show == nil || show.State != "OPEN" {
				show = row
			}
		case "MERGED":
			sameTip := row.HeadRefOID == repo.upstreamOID || row.HeadRefOID == repo.baseOID
			if (mergedHead == "" || sameTip) && service.ancestor(ctx, report.Folder, row.HeadRefOID, repo.baseOID) {
				mergedHead = row.HeadRefOID
				if sameTip && (show == nil || show.State == "CLOSED") {
					show = row
				}
			}
		case "CLOSED":
			if show == nil && row.HeadRefOID == repo.upstreamOID {
				show = row
			}
		default:
			complete = false
		}
	}

	// An older merge can account for previously landed commits without being
	// the review for today's head.
	if mergedHead != "" {
		adjusted := *repo
		adjusted.mergedPRHead = mergedHead
		present, absent := adjusted.revisionRange("committed")
		committed, commitErr := service.logCommits(ctx, report.Folder, present, absent)
		present, absent = adjusted.revisionRange("pushed")
		pushed, pushErr := service.logCommits(ctx, report.Folder, present, absent)
		if commitErr == nil && pushErr == nil {
			adjusted.Committed, adjusted.Pushed = committed, pushed
			*repo = adjusted
		} else {
			complete = false
		}
	}
	if show != nil {
		show.Checks = checkSummary(*show)
		report.PullRequest, report.reviewHead = &show.PullRequest, show.HeadRefOID
		return true, true
	}
	if !complete || ctx.Err() != nil {
		return true, false
	}
	if canWrite && repo.Conflicts == 0 && repo.Operation == "" && !repo.RemoteGone && !repo.Shallow &&
		repo.Pushed != nil && repo.Pushed.Count > 0 && repo.baseOID == repo.upstreamOID {
		report.ReviewCommand = &api.CheckoutPullRequest{
			Repository: target.origin,
			Base:       "refs/heads/" + target.base, Head: "refs/heads/" + target.head,
			BaseOID: repo.defaultOID, HeadOID: repo.upstreamOID,
		}
	}
	return true, true
}

// Settlement inspects the captured branch even after the folder changes branch.
// An open replacement PR takes precedence over every earlier terminal PR.
func (service *Service) SettlementPullRequest(ctx context.Context, cwd, branch string) (*SettlementPR, bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	origin, known := service.githubOrigin(ctx, cwd)
	if origin == "" {
		return nil, known
	}
	var encoded capped
	cmd := service.forgeCommand(ctx, cwd, "pr", "list", "--repo", origin, "--head", branch, "--state", "all",
		"--limit", strconv.Itoa(maxForgePullRequests), "--json", "number,url,state,closedAt,mergedAt,isCrossRepository")
	cmd.Stdout = &encoded
	if err := runCommand(ctx, cmd); err != nil {
		return nil, false
	}
	var rows []SettlementPR
	if json.Unmarshal(encoded.buffer.Bytes(), &rows) != nil || rows == nil {
		return nil, false
	}
	var latest *SettlementPR
	for i := range rows {
		row := &rows[i]
		if row.IsCrossRepository {
			continue
		}
		if row.Number <= 0 || PullRequestNumber(row.URL) != row.Number {
			return nil, false
		}
		switch row.State {
		case "OPEN":
			return row, true
		case "MERGED", "CLOSED":
			if latest == nil || row.Number > latest.Number {
				latest = row
			}
		default:
			return nil, false
		}
	}
	if len(rows) >= maxForgePullRequests {
		return nil, false
	}
	return latest, true
}

type SettlementPR struct {
	Number             int
	URL, State         string
	ClosedAt, MergedAt *time.Time
	IsCrossRepository  bool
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
func (service *Service) forgeTarget(ctx context.Context, report Report) (reviewTarget, bool) {
	repo := report.Repository
	if repo == nil || repo.Default == nil || repo.Upstream == nil || repo.Branch == "" || repo.baseOID == "" {
		return reviewTarget{}, true
	}
	tracking, status, err := service.output(ctx, report.Folder, nil, "for-each-ref",
		"--format=%(upstream:remotename)%00%(upstream:remoteref)", "--", "refs/heads/"+repo.Branch)
	branch, tracked := strings.CutPrefix(strings.TrimSuffix(tracking, "\n"), "origin\x00refs/heads/")
	if err != nil || status != 0 {
		return reviewTarget{}, false
	}
	if !tracked || branch == "" || branch == repo.Default.Name {
		return reviewTarget{}, true
	}
	origin, known := service.githubOrigin(ctx, report.Folder)
	if origin == "" {
		return reviewTarget{}, known
	}
	return reviewTarget{origin: origin, base: repo.Default.Name, head: branch}, true
}

func (service *Service) githubOrigin(ctx context.Context, folder string) (string, bool) {
	raw, exit, err := service.output(ctx, folder, nil, "remote", "get-url", "origin")
	if err != nil || exit != 0 {
		return "", err == nil && exit == 2
	}
	raw = strings.TrimSpace(raw)
	if path, ok := strings.CutPrefix(raw, "git@github.com:"); ok {
		raw = "ssh://git@github.com/" + path
	}
	remote, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(remote.Hostname(), "github.com") ||
		remote.Scheme != "ssh" && remote.Scheme != "https" || remote.RawQuery != "" || remote.Fragment != "" {
		return "", true
	}
	path := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(remote.Path, "/"), "/"), ".git")
	owner, repoName, found := strings.Cut(path, "/")
	if !found || owner == "" || repoName == "" || strings.Contains(repoName, "/") {
		return "", true
	}
	return "github.com/" + path, true
}

func (service *Service) forgeCommand(ctx context.Context, folder string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "gh", args...)
	command.Dir = folder
	command.Env = slices.Concat(service.environment, []string{"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1"})
	return command
}

const maxForgePullRequests = 100

func (service *Service) forgePullRequests(ctx context.Context, folder, origin, base, branch string) ([]forgePullRequest, error) {
	var encoded capped
	command := service.forgeCommand(ctx, folder, "pr", "list", "--repo", origin, "--base", base, "--head", branch, "--state", "all",
		"--limit", strconv.Itoa(maxForgePullRequests), "--json", "number,url,state,headRefOid,isCrossRepository,statusCheckRollup")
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

// PullRequestNumber recognizes canonical GitHub pull request links.
func PullRequestNumber(address string) int {
	_, number := api.GitHubPullRequest(address)
	return number
}

func (service *Service) createPullRequest(report Report, profile agentruntime.Profile) (*retainedReview, error) {
	repo := report.Repository
	scratch, err := os.MkdirTemp("", "skid-pull-request-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	text, err := service.writeMessage(ctx, report, profile, scratch, prPrompt, []string{repo.defaultOID + "..." + repo.upstreamOID})
	cancel()
	if err != nil {
		return nil, err
	}

	ctx, cancel = context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fresh, err := service.Detail(ctx, report.Folder)
	if err != nil {
		return nil, err
	}
	current := fresh.Repository
	if current == nil || current.gitDir != repo.gitDir || current.Branch != repo.Branch ||
		current.baseOID != repo.baseOID || current.upstreamOID != repo.upstreamOID || current.defaultOID != repo.defaultOID {
		return nil, ErrChanged
	}
	target, known := service.forgeTarget(ctx, fresh)
	if !known || target != report.reviewTarget || report.ReviewCommand == nil {
		return nil, ErrChanged
	}
	repository, err := service.reviewedForgeRepository(ctx, report.Folder, *report.ReviewCommand)
	if err != nil {
		return nil, err
	}
	if repository != report.ReviewCommand.RepositoryID {
		return nil, ErrChanged
	}
	const create = `mutation($repo: ID!, $base: String!, $head: String!, $title: String!, $body: String!) {
		createPullRequest(input: {repositoryId: $repo, headRepositoryId: $repo, baseRefName: $base, headRefName: $head, title: $title, body: $body}) {
			pullRequest { url baseRefName headRefName }
		}
	}`
	var out capped
	command := service.forgeCommand(ctx, fresh.Folder, "api", "graphql", "--hostname", "github.com",
		"-f", "query="+create, "-f", "repo="+repository, "-f", "base="+target.base, "-f", "head="+target.head,
		"-f", "title="+text.Subject, "-f", "body="+text.Body)
	command.Stdout = &out
	err = runCommand(ctx, command)
	if command.Process == nil {
		return nil, err
	}
	receipt := &retainedReview{target: target, headOID: repo.upstreamOID}
	var wire struct {
		Data struct {
			CreatePullRequest struct {
				PullRequest struct{ URL, BaseRefName, HeadRefName string }
			}
		}
	}
	if err == nil && json.Unmarshal(out.buffer.Bytes(), &wire) == nil {
		pr := wire.Data.CreatePullRequest.PullRequest
		origin, number := api.GitHubPullRequest(pr.URL)
		if number > 0 && strings.EqualFold("github.com/"+origin, target.origin) && pr.BaseRefName == target.base && pr.HeadRefName == target.head {
			receipt.pr = &PullRequest{Number: number, URL: pr.URL, State: "OPEN"}
		}
	}
	return receipt, nil
}

func (service *Service) reviewedForgeRepository(ctx context.Context, folder string, review api.CheckoutPullRequest) (string, error) {
	owner, name, _ := strings.Cut(strings.TrimPrefix(review.Repository, "github.com/"), "/")
	const query = `query($owner: String!, $name: String!, $base: String!, $head: String!) {
		repository(owner: $owner, name: $name) {
			id nameWithOwner
			base: ref(qualifiedName: $base) { target { oid } }
			head: ref(qualifiedName: $head) { target { oid } }
		}
	}`
	command := service.forgeCommand(ctx, folder, "api", "graphql", "--hostname", "github.com",
		"-f", "query="+query, "-f", "owner="+owner, "-f", "name="+name, "-f", "base="+review.Base, "-f", "head="+review.Head)
	var out capped
	command.Stdout = &out
	if err := runCommand(ctx, command); err != nil {
		return "", err
	}
	var wire struct {
		Data struct {
			Repository struct {
				ID, NameWithOwner string
				Base, Head        struct{ Target struct{ OID string } }
			}
		}
	}
	if json.Unmarshal(out.buffer.Bytes(), &wire) != nil {
		return "", ErrChanged
	}
	repo := wire.Data.Repository
	if repo.ID == "" || !strings.EqualFold(repo.NameWithOwner, owner+"/"+name) ||
		repo.Base.Target.OID != review.BaseOID || repo.Head.Target.OID != review.HeadOID {
		return "", ErrChanged
	}
	return repo.ID, nil
}

// A later positive observation can settle an uncertain result. An empty listing
// cannot prove that an earlier request will never finish.
func (service *Service) checkCreatedPull(ctx context.Context, folder string, review api.CheckoutPullRequest) *retainedReview {
	const query = `query($id: ID!, $base: String!, $head: String!) {
		node(id: $id) {
			... on Repository {
				pullRequests(baseRefName: $base, headRefName: $head, states: [OPEN], first: 10) {
					nodes { url baseRefName headRefName headRepository { id } }
				}
			}
		}
	}`
	base, head := strings.TrimPrefix(review.Base, "refs/heads/"), strings.TrimPrefix(review.Head, "refs/heads/")
	command := service.forgeCommand(ctx, folder, "api", "graphql", "--hostname", "github.com",
		"-f", "query="+query, "-f", "id="+review.RepositoryID, "-f", "base="+base, "-f", "head="+head)
	var out capped
	command.Stdout = &out
	var wire struct {
		Data struct {
			Node struct {
				PullRequests struct {
					Nodes []struct {
						URL, BaseRefName, HeadRefName string
						HeadRepository                struct{ ID string }
					}
				}
			}
		}
	}
	if runCommand(ctx, command) != nil || json.Unmarshal(out.buffer.Bytes(), &wire) != nil {
		return nil
	}
	for _, pr := range wire.Data.Node.PullRequests.Nodes {
		origin, number := api.GitHubPullRequest(pr.URL)
		if number > 0 && strings.EqualFold("github.com/"+origin, review.Repository) &&
			pr.BaseRefName == base && pr.HeadRefName == head && pr.HeadRepository.ID == review.RepositoryID {
			return &retainedReview{pr: &PullRequest{Number: number, URL: pr.URL, State: "OPEN"}}
		}
	}
	return nil
}
