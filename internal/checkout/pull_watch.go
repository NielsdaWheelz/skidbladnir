package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The selected checkout supplies the gh account. The address supplies the
// repository; neither an origin change nor an identical number can redirect a read.
type watchRef struct {
	folder, owner, name, url string
	number                   int
}

type WatchRemark struct {
	Version     string `json:"version"`
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Author      string `json:"author"`
	Body        string `json:"body"`
	CreatedAt   string `json:"createdAt"`
	EditedAt    string `json:"editedAt,omitempty"`
	URL         string `json:"url"`
	Path        string `json:"path,omitempty"`
	ReviewState string `json:"reviewState,omitempty"`
}

type PullWatchRead struct {
	Snapshot       api.PullRequestContext `json:"-"`
	State          string                 `json:"state"`
	Head           string                 `json:"head"`
	Viewer         string                 `json:"viewer"`
	Author         string                 `json:"author"`
	Mergeability   string                 `json:"mergeability"`
	Removal        json.RawMessage        `json:"removal,omitempty"`
	Checks         []json.RawMessage      `json:"checks"`
	Approvals      []watchApproval        `json:"approvals"`
	ChecksComplete bool                   `json:"checksComplete"`
	Remarks        []WatchRemark          `json:"remarks"`
}

type watchHead struct {
	HeadRefOid          string
	IsCrossRepository   bool
	HeadRepositoryOwner struct{ Login string }
}

type watchApproval struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}
type watchPage[T any] struct {
	Nodes    []T
	PageInfo struct {
		HasNextPage bool
		EndCursor   string
	}
}

var ErrPullWatchInaccessible = errors.New("this GitHub account cannot read this pull request")
var errWatchChanged = errors.New("the pull request changed while reading it")

func (s *Service) watchRead(ctx context.Context, r watchRef, fields, declarations string, variables []string, dest any) (string, error) {
	return s.watchReadPage(ctx, r, fields, declarations, variables, dest, s.forgeGraphQL)
}

func (s *Service) watchReadPage(ctx context.Context, r watchRef, fields, declarations string, variables []string, dest any, read func(context.Context, string, string, []string, any) error) (string, error) {
	var data struct {
		Viewer     struct{ Login string }
		Repository *struct {
			NameWithOwner string
			PullRequest   json.RawMessage
		}
	}
	query := "query($owner:String!,$name:String!,$number:Int!" + declarations + "){viewer{login} repository(owner:$owner,name:$name){nameWithOwner pullRequest(number:$number){number url " + fields + "}}}"
	vars := []string{"-f", "owner=" + r.owner, "-f", "name=" + r.name, "-F", "number=" + strconv.Itoa(r.number)}
	if err := read(ctx, r.folder, query, append(vars, variables...), &data); err != nil {
		return "", err
	}
	if data.Repository == nil || len(data.Repository.PullRequest) == 0 || string(data.Repository.PullRequest) == "null" {
		return "", ErrPullWatchInaccessible
	}
	var identity struct {
		Number int
		URL    string
	}
	if !strings.EqualFold(data.Repository.NameWithOwner, r.owner+"/"+r.name) {
		return "", ErrPullWatchInaccessible
	}
	if data.Viewer.Login == "" || json.Unmarshal(data.Repository.PullRequest, &identity) != nil || identity.Number != r.number || !strings.EqualFold(identity.URL, r.url) {
		return "", errWatchChanged
	}
	return data.Viewer.Login, json.Unmarshal(data.Repository.PullRequest, dest)
}

const watchChecks = `headRefOid commits(last:1){nodes{commit{oid statusCheckRollup{contexts(first:100,after:$after){nodes{
  __typename ... on CheckRun {name status conclusion detailsUrl startedAt completedAt isRequired(pullRequestNumber:$number) checkSuite{workflowRun{event runNumber workflow{id name}}}}
  ... on StatusContext {context state targetUrl description isRequired(pullRequestNumber:$number)}
} pageInfo{hasNextPage endCursor}}}}}}`

type watchCheckResult struct {
	HeadRefOid string
	Commits    struct {
		Nodes []struct {
			Commit struct {
				Oid               string
				StatusCheckRollup *struct{ Contexts watchPage[json.RawMessage] }
			}
		}
	}
}

func (s *Service) WatchPullRequest(ctx context.Context, folder, address string) (PullWatchRead, error) {
	result := PullWatchRead{Checks: []json.RawMessage{}, Approvals: []watchApproval{}, ChecksComplete: true, Mergeability: "unknown"}
	repo, number := api.GitHubPullRequest(address)
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || number == 0 {
		return result, errors.New("invalid pull request address")
	}
	ref := watchRef{folder, owner, name, address, number}
	var first struct {
		forgePullSnapshot
		watchHead
		Mergeable string
		Author    struct{ Login string }
		Removals  struct {
			Nodes []struct {
				ID, RemovedAt string
				Reason        *string
			}
		}
	}
	base := composerPullFields + ` author{login} headRefOid isCrossRepository headRepositoryOwner{login} mergeable removals:timelineItems(last:1,itemTypes:[REMOVED_FROM_MERGE_QUEUE_EVENT]){nodes{... on RemovedFromMergeQueueEvent {id removedAt:createdAt reason}}}`
	viewer, err := s.watchRead(ctx, ref, base, "", nil, &first)
	if err != nil {
		return result, err
	}
	if result.Snapshot, err = first.snapshot(repo); err != nil {
		return result, err
	}
	result.State, result.Head, result.Viewer, result.Author = result.Snapshot.State, first.HeadRefOid, viewer, first.Author.Login
	if result.State != "open" {
		result.Remarks = s.watchRemarks(ctx, ref, viewer)
		return result, nil
	}
	if first.HeadRefOid == "" {
		return result, errWatchChanged
	}
	switch first.Mergeable {
	case "MERGEABLE", "CONFLICTING":
		result.Mergeability = strings.ToLower(first.Mergeable)
	}
	if items := first.Removals.Nodes; len(items) > 0 && items[0].ID != "" {
		r := items[0]
		result.Removal, _ = json.Marshal(map[string]any{"id": r.ID, "removedAt": r.RemovedAt, "reason": r.Reason})
	}
	for cursor := ""; ; {
		var resultPage watchCheckResult
		vars := cursorVars(cursor)
		who, e := s.watchRead(ctx, ref, watchChecks, ",$after:String", vars, &resultPage)
		if e != nil {
			result.ChecksComplete = false
			break
		}
		if who != viewer || resultPage.HeadRefOid != result.Head || len(resultPage.Commits.Nodes) != 1 || resultPage.Commits.Nodes[0].Commit.Oid != result.Head {
			return result, errWatchChanged
		}
		rollup := resultPage.Commits.Nodes[0].Commit.StatusCheckRollup
		if rollup == nil {
			break
		}
		page := rollup.Contexts
		result.Checks = append(result.Checks, page.Nodes...)
		if !page.PageInfo.HasNextPage {
			break
		}
		if page.PageInfo.EndCursor == "" || page.PageInfo.EndCursor == cursor {
			result.ChecksComplete = false
			break
		}
		cursor = page.PageInfo.EndCursor
	}
	approvals, e := s.watchApprovals(ctx, ref, first.watchHead, first.HeadRefName, viewer)
	if e == nil {
		result.Approvals = approvals
	} else {
		result.ChecksComplete = false
	}
	result.Remarks = s.watchRemarks(ctx, ref, viewer)
	return result, nil
}

func cursorVars(after string) []string {
	if after != "" {
		return []string{"-f", "after=" + after}
	}
	return nil
}

// GitHub can omit the pull request association on fork runs. The selected
// number owns such a run only if the complete branch lookup identifies it uniquely.
func (s *Service) uniqueWatchHead(ctx context.Context, r watchRef, head watchHead, branch, viewer string, unassociated, ownerUnknown bool) error {
	states := "states:[OPEN],"
	if unassociated {
		// A still-pending run can belong to an older PR on the same commit.
		states = ""
	}
	query := `query($owner:String!,$name:String!,$head:String!,$after:String){
	  viewer{login} repository(owner:$owner,name:$name){nameWithOwner
	  pullRequests(first:100,after:$after,` + states + `headRefName:$head){
	    pageInfo{hasNextPage endCursor} nodes{number headRefOid isCrossRepository headRepositoryOwner{login}}}}}`
	matches, seen := 0, 0
	for cursor := ""; ; {
		var data struct {
			Viewer     struct{ Login string }
			Repository struct {
				NameWithOwner string
				PullRequests  watchPage[struct {
					Number int
					watchHead
				}]
			}
		}
		vars := []string{"-f", "owner=" + r.owner, "-f", "name=" + r.name, "-f", "head=" + branch}
		if err := s.forgeGraphQL(ctx, r.folder, query, append(vars, cursorVars(cursor)...), &data); err != nil {
			return err
		}
		rows := data.Repository.PullRequests
		seen += len(rows.Nodes)
		if data.Viewer.Login != viewer || !strings.EqualFold(data.Repository.NameWithOwner, r.owner+"/"+r.name) || rows.Nodes == nil || seen > 1000 || head.HeadRepositoryOwner.Login == "" {
			return errWatchChanged
		}
		for _, pr := range rows.Nodes {
			if pr.HeadRefOid != head.HeadRefOid {
				continue
			}
			sameOwner := pr.IsCrossRepository == head.IsCrossRepository && strings.EqualFold(pr.HeadRepositoryOwner.Login, head.HeadRepositoryOwner.Login)
			if !sameOwner && !ownerUnknown {
				continue
			}
			if !sameOwner || pr.Number != r.number {
				return errWatchChanged
			}
			matches++
		}
		if !rows.PageInfo.HasNextPage {
			if matches != 1 {
				return errWatchChanged
			}
			return nil
		}
		if rows.PageInfo.EndCursor == "" || rows.PageInfo.EndCursor == cursor {
			return errWatchChanged
		}
		cursor = rows.PageInfo.EndCursor
	}
}

// gh follows Link headers. Decode its consecutive HTTP result bodies directly,
// which also works with gh versions predating --slurp.
func (s *Service) watchApprovals(ctx context.Context, r watchRef, head watchHead, branch, viewer string) ([]watchApproval, error) {
	path := "repos/" + r.owner + "/" + r.name + "/actions/runs?" + url.Values{"head_sha": {head.HeadRefOid}, "branch": {branch}, "event": {"pull_request"}, "status": {"action_required"}, "per_page": {"100"}}.Encode()
	var out capped
	cmd := s.forgeCommand(ctx, r.folder, "api", "--hostname", "github.com", "--method", "GET", "--paginate", path)
	cmd.Stdout = &out
	if err := runCommand(ctx, cmd); err != nil {
		return nil, err
	}
	if out.over || out.buffer.Len() == 0 {
		return nil, errors.New("incomplete GitHub Actions read")
	}
	decoder := json.NewDecoder(&out.buffer)
	runs := []watchApproval{}
	unassociated, ownerUnknown := false, false
	seen := 0
	for {
		var page struct {
			WorkflowRuns []struct {
				ID                        int64
				Name                      string
				URL                       string `json:"html_url"`
				Head                      string `json:"head_sha"`
				Branch                    string `json:"head_branch"`
				Status, Conclusion, Event string
				Pulls                     []struct{ Number int }                 `json:"pull_requests"`
				Repository                struct{ Owner struct{ Login string } } `json:"head_repository"`
			} `json:"workflow_runs"`
		}
		err := decoder.Decode(&page)
		if err == io.EOF {
			break
		}
		seen += len(page.WorkflowRuns)
		if err != nil || page.WorkflowRuns == nil || seen > 1000 {
			return nil, errors.New("incomplete GitHub Actions read")
		}
		for _, run := range page.WorkflowRuns {
			if run.Head != head.HeadRefOid || run.Branch != branch || run.Event != "pull_request" || (run.Status != "action_required" && run.Conclusion != "action_required") {
				continue
			}
			matches := false
			for _, pr := range run.Pulls {
				matches = matches || pr.Number == r.number
			}
			if len(run.Pulls) == 0 {
				if !head.IsCrossRepository {
					return nil, errors.New("GitHub omitted the workflow run pull request association")
				}
				runOwner := run.Repository.Owner.Login
				if runOwner != "" && !strings.EqualFold(runOwner, head.HeadRepositoryOwner.Login) {
					continue
				}
				unassociated = true
				ownerUnknown = ownerUnknown || runOwner == ""
				matches = true
			}
			if matches {
				name := strings.TrimSpace(run.Name)
				if name == "" {
					name = "Workflow run " + strconv.FormatInt(run.ID, 10)
				}
				runs = append(runs, watchApproval{name, run.URL})
			}
		}
	}
	if len(runs) > 0 {
		if err := s.uniqueWatchHead(ctx, r, head, branch, viewer, unassociated, ownerUnknown); err != nil {
			return nil, err
		}
	}
	return runs, nil
}
