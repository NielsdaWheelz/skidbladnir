package checkout

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// These are fixed, read-only GitHub GraphQL operations. Authentication stays
// with the same gh invocation the checkout uses to discover a pull request.
const workflowActor = "login avatarUrl ... on User { name }"
const workflowItem = "number title url createdAt updatedAt state repository { nameWithOwner } author { " + workflowActor + " } labels(first:20) { nodes { name color } }"
const workflowIssueFields = workflowItem + " stateReason closedAt assignees(first:20) { nodes { login name avatarUrl } } comments { totalCount }"
const workflowPullFields = workflowItem + " headRefName baseRefName isDraft mergeable reviewDecision reviewRequests(first:20) { nodes { requestedReviewer { ... on User { login } } } } commits(last:1) { nodes { commit { statusCheckRollup { state } } } }"
const workflowIssueStatus = " status { name category { state stateReason } }"
const workflowPullList = "query($owner:String!,$name:String!,$rows:Int!,$states:[PullRequestState!]){viewer{login} repository(owner:$owner,name:$name){nameWithOwner pullRequests(first:$rows,states:$states,orderBy:{field:CREATED_AT,direction:DESC}){ nodes { __typename " + workflowPullFields + " } } } }"
const workflowSearch = "query($q:String!,$rows:Int!){viewer{login} search(type:ISSUE,query:$q,first:$rows){ nodes{__typename ... on "

var errWorkflowServer = errors.New("GitHub returned a server error while reading the selected project")
var errWorkflowStatus = errors.New("GitHub does not supply the selected project's issue status field")
var unsupportedStatus = regexp.MustCompile(`(?i)planningStatus|viewerCanSetStatus|\bstatus\b`)
var issuePath = regexp.MustCompile(`^/([^/]+/[^/]+)/issues/([0-9]+)(?:/|$)`)
var workflowRepository = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]*/[a-zA-Z0-9_.-]+$`)

type WorkflowQuery struct {
	Project, State, Query, Sort, Assignee string
	Labels                                []string
	Limit                                 *int
}

type WorkflowListing struct {
	ProjectID    string            `json:"projectId"`
	ProjectTitle string            `json:"projectTitle"`
	Repository   string            `json:"repository"`
	Viewer       string            `json:"viewer"`
	Rows         []json.RawMessage `json:"rows"`
}

func (service *Service) workflowRepository(ctx context.Context, folder string) (string, error) {
	origin, known := service.githubOrigin(ctx, folder)
	repo, ok := strings.CutPrefix(origin, "github.com/")
	if !known || !ok || !workflowRepository.MatchString(repo) {
		return "", errors.New("the registered project has no supported GitHub origin")
	}
	return repo, nil
}

var errForgePageTooLarge = errors.New("the forge response exceeded its page limit")

func (service *Service) forgeGraphQL(ctx context.Context, folder, query string, variables []string, target any) error {
	return service.forgeGraphQLWithin(ctx, folder, query, variables, target, maximumOutputBytes)
}

func (service *Service) forgeGraphQLWithin(ctx context.Context, folder, query string, variables []string, target any, limit int) error {
	args := append([]string{"api", "graphql", "--hostname", "github.com", "--include", "-f", "query=" + query}, variables...)
	output := capped{limit: limit}
	cmd := service.forgeCommand(ctx, folder, args...)
	cmd.Stdout = &output
	runErr := runCommand(ctx, cmd)
	if output.over {
		return errForgePageTooLarge
	}
	response, err := http.ReadResponse(bufio.NewReader(&output.buffer), nil)
	if err != nil {
		return errors.New("GitHub could not read this project's items using its configured gh account")
	}
	defer response.Body.Close()
	if response.StatusCode >= 500 && response.StatusCode < 600 {
		return errWorkflowServer
	}
	var reply struct {
		Data   json.RawMessage
		Errors []struct{ Message, Type string }
	}
	err = json.NewDecoder(response.Body).Decode(&reply)
	if err == nil && response.StatusCode == http.StatusOK {
		for _, problem := range reply.Errors {
			if problem.Type == "NOT_FOUND" {
				return ErrPullWatchInaccessible
			}
			if unsupportedStatus.MatchString(problem.Message) {
				return errWorkflowStatus
			}
		}
	}
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusUnauthorized {
		return ErrPullWatchInaccessible
	}
	if runErr != nil || response.StatusCode != http.StatusOK {
		return errors.New("GitHub could not read this project's items using its configured gh account")
	}
	if err != nil || len(reply.Errors) > 0 || len(reply.Data) == 0 || string(reply.Data) == "null" || json.Unmarshal(reply.Data, target) != nil {
		return errors.New("GitHub returned an unreadable response for this project")
	}
	return nil
}

func (service *Service) WorkflowList(ctx context.Context, folder, kind string, q WorkflowQuery) (WorkflowListing, error) {
	var result WorkflowListing
	repo, err := service.workflowRepository(ctx, folder)
	if err != nil {
		return result, err
	}
	term := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	kindName, fields := "Issue", workflowIssueFields
	terms := []string{"is:" + kind, "repo:" + repo}
	switch q.State {
	case "", "open":
		terms = append(terms, "is:open")
	case "closed":
		terms = append(terms, "is:closed")
		if kind == "pr" {
			terms = append(terms, "is:unmerged")
		}
	case "merged":
		if kind != "pr" {
			return result, errors.New("invalid issue state")
		}
		terms = append(terms, "is:merged")
	case "all":
	default:
		return result, errors.New("invalid workflow tracker state")
	}
	switch kind {
	case "issue":
		for _, label := range q.Labels {
			terms = append(terms, "label:"+term(label))
		}
		if q.Assignee != "" {
			terms = append(terms, "assignee:"+term(q.Assignee))
		}
		for _, word := range strings.Fields(q.Query) {
			terms = append(terms, term(word))
		}
		sort := q.Sort
		if sort == "" {
			sort = "updated"
		}
		if sort != "created" && sort != "updated" {
			return result, errors.New("invalid issue sort")
		}
		terms = append(terms, "sort:"+sort+"-desc")
	case "pr":
		kindName, fields = "PullRequest", workflowPullFields
		if f := strings.TrimSpace(q.Query); f != "" {
			terms = append(terms, term(f))
		}
		terms = append(terms, "sort:updated-desc")
	default:
		return result, errors.New("unknown workflow tracker")
	}
	limit := 50
	if kind == "pr" {
		limit = 99
	}
	if q.Limit != nil {
		limit = *q.Limit
	}
	var data struct {
		Viewer struct{ Login string }
		Search *struct{ Nodes []json.RawMessage }
	}
	rows := "rows=" + strconv.Itoa(max(1, min(limit, 100)))
	search := func(fields string) error {
		return service.forgeGraphQL(ctx, folder, workflowSearch+kindName+" { "+fields+" } } } }", []string{"-f", "q=" + strings.Join(terms, " "), "-F", rows}, &data)
	}
	if kind == "issue" {
		err = search(fields + workflowIssueStatus)
		if errors.Is(err, errWorkflowStatus) {
			err = search(fields)
		}
	} else {
		err = search(fields)
		// A repository listing can answer an unfiltered search that is unavailable
		// or has no indexed rows. It cannot honor a free-text query.
		if strings.TrimSpace(q.Query) == "" && (errors.Is(err, errWorkflowServer) || err == nil && data.Search != nil && len(data.Search.Nodes) == 0) {
			owner, name, _ := strings.Cut(repo, "/")
			variables := []string{"-f", "owner=" + owner, "-f", "name=" + name, "-F", rows}
			if q.State != "all" {
				state := strings.ToUpper(q.State)
				if state == "" {
					state = "OPEN"
				}
				variables = append(variables, "-f", "states[]="+state)
			}
			var page struct {
				Viewer     struct{ Login string }
				Repository *struct {
					NameWithOwner string
					PullRequests  *struct{ Nodes []json.RawMessage }
				}
			}
			err = service.forgeGraphQL(ctx, folder, workflowPullList, variables, &page)
			if err == nil {
				if page.Repository == nil || !strings.EqualFold(page.Repository.NameWithOwner, repo) {
					return result, errors.New("GitHub did not confirm the requested repository")
				}
				data.Viewer, data.Search = page.Viewer, page.Repository.PullRequests
			}
		}
	}
	if err != nil {
		return result, err
	}
	if data.Search == nil || data.Search.Nodes == nil || data.Viewer.Login == "" {
		return result, errors.New("GitHub did not return the requested listing")
	}
	return WorkflowListing{ProjectID: folder, ProjectTitle: filepath.Base(folder), Repository: repo, Viewer: data.Viewer.Login, Rows: data.Search.Nodes}, nil
}

// The selected project lends its configured GitHub account. The address can name
// a different repository on that host. Opening a link is a read-only operation.
type WorkflowIssueAddress struct{ Project, URL, ProjectID, Tracker, Host, Scope, Key string }

func (service *Service) WorkflowIssue(ctx context.Context, folder string, address WorkflowIssueAddress) (api.WorkflowIssueLink, error) {
	var link api.WorkflowIssueLink
	if _, err := service.workflowRepository(ctx, folder); err != nil {
		return link, err
	}
	repo, key := address.Scope, address.Key
	if address.Project != "" {
		u, err := url.Parse(address.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.EqualFold(u.Host, "github.com") {
			return link, errors.New("the issue URL is outside the project's GitHub host")
		}
		match := issuePath.FindStringSubmatch(u.Path)
		if match == nil {
			return link, errors.New("the link is not a GitHub issue URL")
		}
		repo, key = match[1], match[2]
	} else if address.Tracker != "github" || address.Host != "" && !strings.EqualFold(address.Host, "github.com") {
		return link, errors.New("the issue is on a different tracker or host")
	}
	if !workflowRepository.MatchString(repo) {
		return link, errors.New("invalid issue repository")
	}
	number, err := strconv.Atoi(key)
	if err != nil || number < 1 || number > 1<<31-1 {
		return link, errors.New("invalid issue number")
	}
	key = strconv.Itoa(number)
	prefix := "https://github.com/" + repo + "/issues/"
	owner, name, _ := strings.Cut(repo, "/")
	var data struct {
		Repository *struct {
			NameWithOwner string
			Issue         *struct {
				Number     int
				Title, URL string
			}
		}
	}
	err = service.forgeGraphQL(ctx, folder, "query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){nameWithOwner issue(number:$number){number title url}}}", []string{"-f", "owner=" + owner, "-f", "name=" + name, "-F", "number=" + key}, &data)
	if err != nil {
		return link, err
	}
	r := data.Repository
	if r == nil || !strings.EqualFold(r.NameWithOwner, repo) || r.Issue == nil || r.Issue.Number != number || r.Issue.Title == "" || !strings.EqualFold(r.Issue.URL, prefix+key) {
		return link, errors.New("GitHub did not confirm the selected issue")
	}
	return api.WorkflowIssueLink{ProjectID: folder, Tracker: "github", Host: "github.com", Scope: r.NameWithOwner, Key: key, DisplayKey: "#" + key, Title: r.Issue.Title, URL: r.Issue.URL, Source: "agent"}, nil
}
