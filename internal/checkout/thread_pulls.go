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

// PullRequestAddress is a local read. Only a bare number needs this checkout's
// GitHub origin. An explicit URL identifies a link before gh can reach the forge.
func (s *Service) PullRequestAddress(ctx context.Context, folder, reference string) (string, error) {
	if repo, n := api.GitHubPullRequest(reference); n != 0 {
		return fmt.Sprintf("https://github.com/%s/pull/%d", repo, n), nil
	}
	n := numberReference(reference)
	if n <= 0 {
		return "", errors.New("use a pull request number or its canonical GitHub URL")
	}
	repo, err := s.workflowRepository(ctx, folder)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("https://github.com/%s/pull/%d", repo, n), nil
}

// ResolvePullRequest reads through the selected environment's configured gh.
// The returned host, repository and number must all name the requested URL.
func (s *Service) ResolvePullRequest(ctx context.Context, folder, reference string) (api.PullRequestContext, error) {
	var result api.PullRequestContext
	url, err := s.PullRequestAddress(ctx, folder, reference)
	if err != nil {
		return result, err
	}
	repo, n := api.GitHubPullRequest(url)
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
func (s *Service) ComposerPullRequests(ctx context.Context, folder, query string, linked []api.ThreadPullRequestLink) (api.ThreadPullRequests, []api.PullRequestContext) {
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
	if err == nil && addressRepo == "" {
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
	if exact > 0 && (addressRepo != "" || err == nil) {
		key := strings.ToLower(fmt.Sprintf("https://github.com/%s/pull/%d", repo, exact))
		if addressRepo != "" {
			key = query
		}
		if _, ok := fresh[key]; !ok {
			if pr, e := s.ResolvePullRequest(ctx, folder, key); e == nil {
				fresh[key] = pr
				choices = append(choices, pr)
			}
		}
	}
	var changed []api.PullRequestContext
	linkedKeys := make(map[string]bool, len(linked))
	for i, link := range linked {
		key := strings.ToLower(link.URL)
		linkedKeys[key] = true
		pr, onPage := fresh[key]
		linkRepo, _ := api.GitHubPullRequest(link.URL)
		if !onPage && query == "" && (originErr != nil || err == nil || !strings.EqualFold(repo, linkRepo)) {
			var e error
			pr, e = s.ResolvePullRequest(ctx, folder, link.URL)
			if e == nil {
				fresh[key] = pr
			} else {
				out.Unavailable = true
			}
		}
		if pr.URL == "" {
			if link.Snapshot == nil {
				continue
			}
			pr = *link.Snapshot
			out.Saved = append(out.Saved, link.URL)
		} else if link.Snapshot == nil || *link.Snapshot != pr {
			changed = append(changed, pr)
			out.Linked[i].Snapshot = &pr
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
