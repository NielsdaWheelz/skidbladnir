package api

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const ReviewPullRequestsCapability = "review-pull-requests/2"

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
	Version     string `json:"version,omitempty"`
	Body        string `json:"body,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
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

// A verified empty review still carries an explicit body. Previews omit it.
func (r PullWatchRemark) MarshalJSON() ([]byte, error) {
	type fields PullWatchRemark
	var body *string
	if r.SHA256 != "" {
		body = &r.Body
	}
	return EncodeJSON(struct {
		fields
		Body *string `json:"body,omitempty"`
	}{fields(r), body})
}

// Bind the exact UTF-8 body and its attribution to the observed version.
func (r *PullWatchRemark) Freeze(body string) {
	r.Body = body
	r.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	fields := []string{r.Kind, r.ID, r.Author, r.At, r.URL, r.Path, r.ReviewState, r.SHA256}
	r.Version = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(fields, "\x00"))))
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
	if utf8.RuneCountInString(r.Excerpt) > 200 || !ValidPromptString(r.Body) {
		return false
	}
	savedVersion, savedSHA := r.Version, r.SHA256
	r.Freeze(r.Body)
	return savedVersion == r.Version && savedSHA == r.SHA256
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
	Revision      string              `json:"revision,omitempty"` // saved link and watch, not forge content
	Snapshot      *PullRequestContext `json:"snapshot,omitempty"`
	WatchUntil    string              `json:"watchUntil,omitempty"`
}

type PullWatchSelection struct {
	Event   string `json:"event"`
	URL     string `json:"url"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Version string `json:"version"`
}

type ThreadPullRequests struct {
	Selected    *PullRequestContext     `json:"selected,omitempty"`
	NextCursor  string                  `json:"nextCursor,omitempty"`
	Sources     []PullWatchSource       `json:"sources,omitempty"`
	Repository  string                  `json:"repository"`
	Matches     []PullRequestContext    `json:"matches"`
	Linked      []ThreadPullRequestLink `json:"linked"`
	Saved       []string                `json:"saved,omitempty"`
	Unavailable bool                    `json:"unavailable,omitempty"`
}

type ReviewPullRequestQuery struct {
	History   bool                `json:"history,omitempty"`
	Cursor    string              `json:"cursor,omitempty"`
	Selection *PullWatchSelection `json:"selection,omitempty"`
	Event     string              `json:"event,omitempty"`
	Target    ReviewTarget        `json:"target"`
	Epoch     string              `json:"epoch"`
	Query     string              `json:"query,omitempty"`
	Operation string              `json:"operation,omitempty"`
	Until     string              `json:"until,omitempty"`
	Reference string              `json:"reference,omitempty"`
	ID        string              `json:"id,omitempty"`

	// An empty revision expects no link for the exact reference.
	ExpectedRevision *string `json:"expectedRevision,omitempty"`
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
		text += fmt.Sprintf("\nselected %s by %s at %s (%s, sha256 %s)\n%s\n[end selected comment %s]", r.Kind, r.Author, r.At, r.URL, r.SHA256, r.Body, r.SHA256)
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
