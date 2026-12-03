package checkout

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

const composerPullFields = "number title url headRefName baseRefName state isDraft updatedAt"

type forgePullSnapshot struct {
	Number                                                 int
	Title, URL, HeadRefName, BaseRefName, State, UpdatedAt string
	IsDraft                                                bool
}

func (row forgePullSnapshot) snapshot(scope string) (api.ThreadPullRequest, error) {
	pr := api.ThreadPullRequest{PullRequestContext: api.PullRequestContext{Number: row.Number, Title: row.Title, URL: row.URL, HeadBranch: row.HeadRefName, BaseBranch: row.BaseRefName, State: strings.ToLower(row.State), IsDraft: row.IsDraft}, UpdatedAt: row.UpdatedAt}
	repo, _ := api.GitHubPullRequest(pr.URL)
	if _, err := time.Parse(time.RFC3339Nano, pr.UpdatedAt); err != nil || !strings.EqualFold(scope, repo) || !pr.Valid() {
		return api.ThreadPullRequest{}, errors.New("GitHub returned a different or invalid pull request")
	}
	return pr, nil
}

func numberReference(reference string) int {
	value := strings.TrimPrefix(reference, "#")
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0
	}
	n, _ := strconv.Atoi(value)
	return n
}

// ResolvePullRequest accepts a project-relative number or a canonical URL in
// that repository. The checkout's registered gh account performs the read.
func (s *Service) ResolvePullRequest(ctx context.Context, folder, reference string) (api.ThreadPullRequest, error) {
	var result api.ThreadPullRequest
	repo, err := s.workflowRepository(ctx, folder)
	if err != nil {
		return result, err
	}
	n := numberReference(reference)
	if n == 0 {
		var addressRepo string
		addressRepo, n = api.GitHubPullRequest(reference)
		if n == 0 || !strings.EqualFold(repo, addressRepo) {
			return result, errors.New("pull request is outside the selected repository")
		}
	}
	owner, name, _ := strings.Cut(repo, "/")
	var data struct {
		Repository *struct {
			NameWithOwner string
			PullRequest   *forgePullSnapshot
		}
	}
	err = s.forgeGraphQL(ctx, folder, "query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){nameWithOwner pullRequest(number:$number){"+composerPullFields+"}}}", []string{"-f", "owner=" + owner, "-f", "name=" + name, "-F", "number=" + strconv.Itoa(n)}, &data)
	if err != nil {
		return result, err
	}
	if data.Repository == nil || data.Repository.PullRequest == nil || !strings.EqualFold(repo, data.Repository.NameWithOwner) || data.Repository.PullRequest.Number != n {
		return result, errors.New("pull request not found in the selected repository")
	}
	return data.Repository.PullRequest.snapshot(repo)
}

func (s *Service) ComposerPullRequests(ctx context.Context, folder, query string, linked []api.ThreadPullRequest) (api.ThreadPullRequests, error) {
	out := api.ThreadPullRequests{Linked: linked, Matches: []api.ThreadPullRequest{}}
	repo, err := s.workflowRepository(ctx, folder)
	if err != nil {
		return out, err
	}
	out.Repository = repo
	query = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(query, "#")))
	numeric := query != "" && strings.Trim(query, "0123456789") == ""
	exact := numberReference(query)
	queryOnHost := query
	if numeric {
		queryOnHost = ""
	}
	page, err := s.WorkflowList(ctx, folder, "pr", WorkflowQuery{State: "all", Query: queryOnHost})
	out.Unavailable = err != nil
	seen := map[string]bool{}
	linkedKeys := map[string]bool{}
	add := func(row api.ThreadPullRequest) {
		key := strings.ToLower(row.URL)
		if !seen[key] {
			seen[key] = true
			out.Matches = append(out.Matches, row)
		}
	}
	for _, raw := range page.Rows {
		var native forgePullSnapshot
		if json.Unmarshal(raw, &native) != nil {
			out.Unavailable = true
			continue
		}
		pr, err := native.snapshot(repo)
		if err != nil {
			out.Unavailable = true
			continue
		}
		if !numeric || pr.Number == exact || strings.Contains(strconv.Itoa(pr.Number), query) {
			add(pr)
		}
	}
	if exact > 0 && !seen[strings.ToLower(fmt.Sprintf("https://github.com/%s/pull/%d", repo, exact))] {
		if pr, err := s.ResolvePullRequest(ctx, folder, strconv.Itoa(exact)); err == nil {
			add(pr)
		}
	}
	for _, pr := range linked {
		key := strings.ToLower(pr.URL)
		linkedKeys[key] = true
		matches := true
		if numeric {
			matches = pr.Number == exact || strings.Contains(strconv.Itoa(pr.Number), query)
		} else {
			scope, _ := api.GitHubPullRequest(pr.URL)
			body := fmt.Sprintf("#%d %s %s %s", pr.Number, pr.Title, scope, pr.HeadBranch)
			for _, word := range strings.Fields(query) {
				if !strings.Contains(strings.ToLower(body), word) {
					matches = false
					break
				}
			}
		}
		if matches {
			add(pr)
		}
	}
	slices.SortStableFunc(out.Matches, func(a, b api.ThreadPullRequest) int {
		if x, y := a.Number == exact, b.Number == exact; x != y {
			if x {
				return -1
			}
			return 1
		}
		if x, y := linkedKeys[strings.ToLower(a.URL)], linkedKeys[strings.ToLower(b.URL)]; x != y {
			if x {
				return -1
			}
			return 1
		}
		at, _ := time.Parse(time.RFC3339Nano, a.UpdatedAt)
		bt, _ := time.Parse(time.RFC3339Nano, b.UpdatedAt)
		return cmp.Compare(bt.UnixMilli(), at.UnixMilli())
	})
	if len(out.Matches) > 12 {
		out.Matches = out.Matches[:12]
	}
	return out, nil
}
