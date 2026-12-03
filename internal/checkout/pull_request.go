package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"regexp"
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

func (r *retainedReview) matches(report *Report) bool {
	if r.target != report.reviewTarget {
		return false
	}
	repo := report.Repository
	switch r.pr.State {
	case "MERGED":
		return r.headOID == repo.upstreamOID || r.headOID == repo.baseOID
	case "CLOSED":
		return r.headOID == repo.upstreamOID
	default:
		return true
	}
}

// During a write the checkout can still link to the review observed at
// admission. Its checks, unlike its identity, require another forge read.
func (actions *Actions) readReview(ctx context.Context, service *Service, report *Report, profile agentruntime.Profile, current run, stale bool) {
	repo := report.Repository
	if current.running != nil || stale {
		report.reviewTarget, _ = service.forgeTarget(ctx, *report)
		link := current.observed
		if link == nil && current.created != nil && current.created.headOID == repo.upstreamOID {
			link = current.created
		}
		if link != nil && link.pr != nil && link.matches(report) {
			pr := *link.pr
			pr.Checks = ""
			report.PullRequest, report.reviewHead = &pr, link.headOID
		}
		return
	}
	targetKnown, listed := service.readPullRequest(ctx, report, supportsMessage(profile))
	if !targetKnown {
		return
	}
	created := current.created
	if created != nil {
		switch {
		case created.target != report.reviewTarget || created.headOID != repo.upstreamOID || report.PullRequest != nil:
			created = nil
		case created.pr != nil:
			report.PullRequest, report.reviewHead, report.CanCreatePullRequest = created.pr, created.headOID, false
		case listed:
			created = nil
		default:
			report.PullRequestOutcomeUnknown = true
		}
	}
	// Reads can finish out of order or overlap a new run. Only the newest
	// observation from the same idle period can update links and receipts.
	actions.mu.Lock()
	defer actions.mu.Unlock()
	latest := actions.runs[repo.gitDir]
	if latest.running != nil || latest.last != current.last || !report.ObservedAt.After(latest.observedAt) {
		return
	}
	if latest.created == current.created {
		latest.created = created
	}
	latest.observedAt = report.ObservedAt
	switch {
	case report.PullRequest != nil:
		latest.observed = &retainedReview{report.reviewTarget, report.reviewHead, report.PullRequest}
	case listed || latest.observed != nil && !latest.observed.matches(report):
		latest.observed = nil
	}
	if actions.runs == nil {
		actions.runs = make(map[string]run)
	}
	actions.runs[repo.gitDir] = latest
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
	report.CanCreatePullRequest = canWrite && repo.Conflicts == 0 && repo.Operation == "" && !repo.RemoteGone && !repo.Shallow &&
		repo.Pushed != nil && repo.Pushed.Count > 0 && repo.baseOID == repo.upstreamOID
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

var githubPullRequestURL = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_-]+/([A-Za-z0-9._-]+)/pull/([1-9][0-9]*)$`)

// PullRequestNumber recognizes canonical GitHub pull request links. GitHub
// can return a renamed repository's canonical slug for the configured origin.
func PullRequestNumber(address string) int {
	match := githubPullRequestURL.FindStringSubmatch(address)
	if match == nil || match[1] == "." || match[1] == ".." {
		return 0
	}
	number, err := strconv.Atoi(match[2])
	if err != nil {
		return 0
	}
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
	text, err := service.writeMessage(ctx, report, profile, scratch, prPrompt, nil, []string{repo.defaultOID + "..." + repo.upstreamOID})
	cancel()
	if err != nil {
		return nil, err
	}

	ctx, cancel = context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fresh, err := service.Read(ctx, report.Folder, nil)
	if err != nil {
		return nil, err
	}
	current := fresh.Repository
	if current == nil || current.gitDir != repo.gitDir || current.Branch != repo.Branch ||
		current.baseOID != repo.baseOID || current.upstreamOID != repo.upstreamOID || current.defaultOID != repo.defaultOID {
		return nil, ErrChanged
	}
	service.readPullRequest(ctx, &fresh, supportsMessage(profile))
	target := report.reviewTarget
	if !fresh.CanCreatePullRequest || fresh.reviewTarget != target {
		return nil, ErrChanged
	}
	command := service.forgeCommand(ctx, fresh.Folder, "pr", "create", "--repo", target.origin, "--base", target.base, "--head", target.head, "--title", text.Subject, "--body", text.Body)
	var out capped
	command.Stdout = &out
	err = runCommand(ctx, command)
	// Before the process starts there was no submission. A mutation rejection
	// from GraphQL is also definite. Other failures may follow remote acceptance.
	if err != nil && (command.Process == nil || strings.Contains(err.Error(), "GraphQL:") && strings.HasSuffix(err.Error(), "(createPullRequest)")) {
		return nil, err
	}
	receipt := &retainedReview{target: target, headOID: repo.upstreamOID}
	address := strings.TrimSpace(out.buffer.String())
	if n := PullRequestNumber(address); n > 0 {
		receipt.pr = &PullRequest{Number: n, URL: address, State: "OPEN"}
		return receipt, nil
	}
	return receipt, err
}
