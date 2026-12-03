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

func (row forgePullSnapshot) snapshot(scope string) (api.PullRequestContext, error) {
	pr := api.PullRequestContext{Number: row.Number, Title: row.Title, URL: row.URL, HeadBranch: row.HeadRefName, BaseBranch: row.BaseRefName, State: strings.ToLower(row.State), IsDraft: row.IsDraft, UpdatedAt: row.UpdatedAt}
	repo, _ := api.GitHubPullRequest(pr.URL)
	if !pr.Valid() || pr.UpdatedAt == "" {
		return api.PullRequestContext{}, errors.New("GitHub returned incomplete pull request metadata")
	}
	if !strings.EqualFold(scope, repo) {
		return api.PullRequestContext{}, errors.New("GitHub returned a different repository")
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
func (s *Service) ResolvePullRequest(ctx context.Context, folder, reference string) (api.PullRequestContext, error) {
	var result api.PullRequestContext
	repo, err := s.workflowRepository(ctx, folder)
	if err != nil {
		return result, err
	}
	n := numberReference(reference)
	if n == 0 {
		var addressRepo string
		addressRepo, n = api.GitHubPullRequest(reference)
		if n == 0 {
			return result, errors.New("use a pull request number or its canonical GitHub URL")
		}
		if !strings.EqualFold(repo, addressRepo) {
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

// ComposerPullRequests keeps project search distinct from the thread's saved
// links. The latter remain usable while offline or after the origin changes.
func (s *Service) ComposerPullRequests(ctx context.Context, folder, query string, linked []api.PullRequestContext) (api.ThreadPullRequests, []api.PullRequestContext) {
	out := api.ThreadPullRequests{Matches: []api.PullRequestContext{}, Linked: slices.Clone(linked)}
	repo, originErr := s.workflowRepository(ctx, folder)
	out.Repository = repo
	query = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(query, "#")))
	addressRepo, addressNumber := api.GitHubPullRequest(query)
	numeric := query != "" && strings.Trim(query, "0123456789") == ""
	exact := numberReference(query)
	if addressNumber > 0 {
		exact = addressNumber
	}
	queryOnHost := query
	if numeric || addressNumber > 0 {
		queryOnHost = ""
	}

	var page WorkflowListing
	err := originErr
	if err == nil && (addressRepo == "" || strings.EqualFold(addressRepo, repo)) {
		page, err = s.WorkflowList(ctx, folder, "pr", WorkflowQuery{State: "all", Query: queryOnHost})
	}
	out.Unavailable = err != nil
	fresh := make(map[string]api.PullRequestContext, len(page.Rows))
	// Keep the forge's original order on ties.
	choices := make([]api.PullRequestContext, 0, len(page.Rows)+len(linked))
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
		key := strings.ToLower(pr.URL)
		if _, ok := fresh[key]; !ok {
			fresh[key] = pr
			choices = append(choices, pr)
		}
	}
	if exact > 0 && err == nil && (addressRepo == "" || strings.EqualFold(addressRepo, repo)) {
		key := strings.ToLower(fmt.Sprintf("https://github.com/%s/pull/%d", repo, exact))
		if _, ok := fresh[key]; !ok {
			if pr, e := s.ResolvePullRequest(ctx, folder, strconv.Itoa(exact)); e == nil {
				fresh[key] = pr
				choices = append(choices, pr)
			}
		}
	}
	var changed []api.PullRequestContext
	linkedKeys := make(map[string]bool, len(linked))
	for i, saved := range linked {
		key := strings.ToLower(saved.URL)
		linkedKeys[key] = true
		pr, onPage := fresh[key]
		if !onPage && query == "" && err == nil {
			scope, _ := api.GitHubPullRequest(saved.URL)
			if strings.EqualFold(scope, repo) {
				var e error
				pr, e = s.ResolvePullRequest(ctx, folder, saved.URL)
				if e == nil {
					fresh[key] = pr
				} else {
					out.Unavailable = true
				}
			}
		}
		if pr.URL == "" {
			pr = saved
			out.Saved = append(out.Saved, saved.URL)
		} else if saved != pr {
			// The catalog updates only still-linked rows and rejects older observations.
			changed = append(changed, pr)
			out.Linked[i] = pr
		}
		if !onPage {
			choices = append(choices, pr)
		}
	}
	for _, pr := range choices {
		switch {
		case addressNumber > 0:
			if !strings.EqualFold(pr.URL, query) {
				continue
			}
		case numeric:
			if pr.Number != exact && !strings.Contains(strconv.Itoa(pr.Number), query) {
				continue
			}
		case query != "" && linkedKeys[strings.ToLower(pr.URL)]:
			if _, ok := fresh[strings.ToLower(pr.URL)]; !ok {
				scope, _ := api.GitHubPullRequest(pr.URL)
				haystack := strings.ToLower(fmt.Sprintf("#%d %s %s %s", pr.Number, pr.Title, scope, pr.HeadBranch))
				if slices.ContainsFunc(strings.Fields(query), func(word string) bool { return !strings.Contains(haystack, word) }) {
					continue
				}
			}
		}
		out.Matches = append(out.Matches, pr)
	}
	slices.SortStableFunc(out.Matches, func(a, b api.PullRequestContext) int {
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
	return out, changed
}
