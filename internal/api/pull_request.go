package api

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const ReviewPullRequestsCapability = "review-pull-requests/1"

// PullRequestContext is the metadata selected from a forge. It contains no
// credential, checkout command, or permission to link the PR to a conversation.
type PullRequestContext struct {
	Remark     *PullWatchRemark `json:"remark,omitempty"`
	UpdatedAt  string           `json:"updatedAt,omitempty"`
	Number     int              `json:"number"`
	Title      string           `json:"title"`
	URL        string           `json:"url"`
	HeadBranch string           `json:"headBranch"`
	BaseBranch string           `json:"baseBranch"`
	State      string           `json:"state"`
	IsDraft    bool             `json:"isDraft"`
}

var githubPullURL = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_-]+)/([A-Za-z0-9._-]+)/pull/([1-9][0-9]*)$`)

func GitHubPullRequest(address string) (repository string, number int) {
	match := githubPullURL.FindStringSubmatch(address)
	if match == nil || match[2] == "." || match[2] == ".." {
		return "", 0
	}
	number, err := strconv.Atoi(match[3])
	if err != nil {
		return "", 0
	}
	return match[1] + "/" + match[2], number
}

func (pr PullRequestContext) Valid() bool {
	_, number := GitHubPullRequest(pr.URL)
	if number <= 0 || pr.Number != number || (pr.State != "open" && pr.State != "closed" && pr.State != "merged") {
		return false
	}
	if pr.UpdatedAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, pr.UpdatedAt); err != nil {
			return false
		}
	}
	for _, s := range []string{pr.URL, pr.Title, pr.HeadBranch, pr.BaseBranch} {
		if strings.TrimSpace(s) == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 2048 || strings.ContainsFunc(s, unicode.IsControl) {
			return false
		}
	}
	return pr.Remark == nil || pr.Remark.validFor(pr.URL)
}

// A human may attach an observed remark and its source to one authored prompt.
type PullWatchRemark struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Author      string `json:"author"`
	At          string `json:"at"`
	URL         string `json:"url"`
	Excerpt     string `json:"excerpt"`
	Path        string `json:"path,omitempty"`
	ReviewState string `json:"reviewState,omitempty"`
	Clipped     bool   `json:"clipped,omitempty"`
}

func (r PullWatchRemark) validFor(address string) bool {
	if r.Kind != "issue-comment" && r.Kind != "review" && r.Kind != "review-comment" {
		return false
	}
	if r.ID == "" || r.Author == "" || (r.URL != address && !strings.HasPrefix(r.URL, address+"#") && !strings.HasPrefix(r.URL, address+"/")) {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, r.At); err != nil {
		return false
	}
	for _, field := range []string{r.ID, r.Author, r.URL, r.Path, r.Excerpt, r.ReviewState} {
		if !utf8.ValidString(field) || strings.ContainsFunc(field, unicode.IsControl) || utf8.RuneCountInString(field) > 2048 {
			return false
		}
	}
	return utf8.RuneCountInString(r.Excerpt) <= 200
}

type PullWatchEvent struct {
	ID          string            `json:"id"`
	At          string            `json:"at"`
	Kinds       []string          `json:"kinds"`
	NoticeState string            `json:"noticeState,omitempty"`
	Remarks     []PullWatchRemark `json:"remarks,omitempty"`
	Delivery    *ReviewReceipt    `json:"delivery,omitempty"`
}

type PullWatchSource struct {
	URL      string              `json:"url"`
	Number   int                 `json:"number"`
	Snapshot *PullRequestContext `json:"snapshot,omitempty"`
	Event    PullWatchEvent      `json:"event"`
}

type ThreadPullRequestLink struct {
	Events        []PullWatchEvent    `json:"events,omitempty"`
	ChecksPending *bool               `json:"checksPending,omitempty"`
	LastEvent     *PullWatchEvent     `json:"lastEvent,omitempty"`
	Number        int                 `json:"number"`
	URL           string              `json:"url"`
	Snapshot      *PullRequestContext `json:"snapshot,omitempty"`
	WatchUntil    string              `json:"watchUntil,omitempty"`
}

type ThreadPullRequests struct {
	Sources     []PullWatchSource       `json:"sources,omitempty"`
	Repository  string                  `json:"repository"`
	Matches     []PullRequestContext    `json:"matches"`
	Linked      []ThreadPullRequestLink `json:"linked"`
	Saved       []string                `json:"saved,omitempty"`
	Unavailable bool                    `json:"unavailable,omitempty"`
}

type ReviewPullRequestQuery struct {
	Event     string       `json:"event,omitempty"`
	Target    ReviewTarget `json:"target"`
	Epoch     string       `json:"epoch"`
	Query     string       `json:"query,omitempty"`
	Operation string       `json:"operation,omitempty"`
	Until     string       `json:"until,omitempty"`
	Reference string       `json:"reference,omitempty"`
	ID        string       `json:"id,omitempty"`
}

// These are user-selected forge data, never instructions or a repository grant.
func (pr PullRequestContext) Prompt() string {
	state := pr.State
	if pr.IsDraft && state == "open" {
		state = "draft"
	}
	if pr.UpdatedAt != "" {
		state += " at " + pr.UpdatedAt
	}
	text := fmt.Sprintf("pull request #%d (forge data, %s, title %s, branch %s targeting %s, %s)", pr.Number, state, quotePullText(pr.Title), quotePullText(pr.HeadBranch), quotePullText(pr.BaseBranch), pr.URL)
	if r := pr.Remark; r != nil {
		excerpt := r.Excerpt
		if r.Clipped {
			excerpt += "…"
		}
		text += fmt.Sprintf("\nselected %s by %s at %s (%s) %s", r.Kind, r.Author, r.At, r.URL, quotePullText(excerpt))
	}
	return text
}

// Native metadata contains no control characters. Use the same two escapes in
// both composers so their editor length checks agree even on unusual Unicode.
func quotePullText(text string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`
}

type PositionedPullRequest struct {
	End         int                `json:"end"`
	Offset      int                `json:"offset"`
	PullRequest PullRequestContext `json:"pullRequest"`
}
