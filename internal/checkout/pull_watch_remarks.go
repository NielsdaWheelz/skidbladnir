package checkout

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type watchComment struct {
	Body                                                                    *string
	ID, CreatedAt, PublishedAt, LastEditedAt, URL, State, SubmittedAt, Path string
	CommentState                                                            string
	PullRequestReview                                                       struct{ SubmittedAt string }
	IsMinimized                                                             bool
	Author                                                                  struct{ Login string }
}

func (c watchComment) remark(kind string) (WatchRemark, error) {
	if c.IsMinimized || c.CommentState == "PENDING" || kind == "review" && c.State == "PENDING" {
		return WatchRemark{}, nil
	}
	if c.Body == nil || c.ID == "" || c.URL == "" {
		return WatchRemark{}, errWatchChanged
	}
	at := c.CreatedAt
	if kind == "review" {
		at = c.SubmittedAt
		if strings.TrimSpace(*c.Body) == "" && c.State != "APPROVED" && c.State != "CHANGES_REQUESTED" && c.State != "DISMISSED" {
			return WatchRemark{}, nil
		}
	}
	if kind == "review-comment" && c.PublishedAt != "" {
		at = c.PublishedAt
	}
	published, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return WatchRemark{}, errWatchChanged
	}
	// Some submitted comments have no publication timestamp. Their parent
	// review's submission also bounds when a drafted comment became visible.
	if kind == "review-comment" && c.PublishedAt == "" && c.PullRequestReview.SubmittedAt != "" {
		submitted, err := time.Parse(time.RFC3339Nano, c.PullRequestReview.SubmittedAt)
		if err != nil {
			return WatchRemark{}, errWatchChanged
		}
		if submitted.After(published) {
			at, published = c.PullRequestReview.SubmittedAt, submitted
		}
	}
	if c.LastEditedAt != "" {
		edited, err := time.Parse(time.RFC3339Nano, c.LastEditedAt)
		if err != nil {
			return WatchRemark{}, errWatchChanged
		}
		if !edited.After(published) {
			c.LastEditedAt = ""
		}
	}
	author := c.Author.Login
	if author == "" {
		author = "[unavailable]"
	}
	active := at
	if c.LastEditedAt != "" {
		active = c.LastEditedAt
	}
	proof := api.PullWatchRemark{ID: c.ID, Kind: kind, Author: author, At: active, URL: c.URL, Path: c.Path, ReviewState: c.State}
	proof.Freeze(*c.Body)
	return WatchRemark{Version: proof.Version, ID: c.ID, Kind: kind, Author: author, Body: *c.Body, CreatedAt: at, EditedAt: c.LastEditedAt, URL: c.URL, Path: c.Path, ReviewState: c.State}, nil
}

const watchRemarkFields = "id body url lastEditedAt isMinimized author{login}"
const inlineRemarkFields = "createdAt publishedAt commentState:state pullRequestReview{submittedAt} path"
const watchPageInfo = "pageInfo{hasNextPage endCursor}"

func (s *Service) remarkPage(ctx context.Context, folder, query string, variables []string, dest any) error {
	err := s.forgeGraphQL(ctx, folder, query, variables, dest)
	if !errors.Is(err, errForgePageTooLarge) {
		return err
	}
	single := strings.NewReplacer("first:100", "first:1", "first:10", "first:1").Replace(query)
	return s.forgeGraphQLWithin(ctx, folder, single, variables, dest, api.ReviewResponseLimit)
}

type remarkConnection[T any] struct {
	Nodes    []T
	PageInfo struct {
		HasNextPage *bool
		EndCursor   string
	}
}

// All three sources share a watermark. If any page is missing, retain the old
// watermark and allow unrelated check and conflict transitions to be observed.
func (s *Service) watchRemarks(ctx context.Context, r watchRef, viewer string) []WatchRemark {
	rows := []WatchRemark{}
	seen := map[string]string{}
	collect := func(nodes []watchComment, kind string) bool {
		for _, node := range nodes {
			remark, err := node.remark(kind)
			if err != nil {
				return false
			}
			if remark.ID == "" {
				continue
			}
			if previous, duplicate := seen[remark.ID]; duplicate {
				if previous != remark.Version {
					return false
				}
				continue
			}
			seen[remark.ID] = remark.Version
			rows = append(rows, remark)
		}
		return true
	}
	for _, source := range []struct{ connection, fields, kind string }{
		{"comments", watchRemarkFields + " createdAt", "issue-comment"},
		{"reviews", watchRemarkFields + " submittedAt state", "review"},
	} {
		for after := ""; ; {
			var out struct {
				Rows remarkConnection[watchComment]
			}
			fields := "rows:" + source.connection + "(first:100,after:$after){" + watchPageInfo + " nodes{" + source.fields + "}}"
			who, e := s.watchReadPage(ctx, r, fields, ",$after:String", cursorVars(after), &out, s.remarkPage)
			if e != nil || who != viewer || out.Rows.Nodes == nil || out.Rows.PageInfo.HasNextPage == nil {
				return nil
			}
			if !collect(out.Rows.Nodes, source.kind) {
				return nil
			}
			if !*out.Rows.PageInfo.HasNextPage {
				break
			}
			next := out.Rows.PageInfo.EndCursor
			if next == "" || next == after {
				return nil
			}
			after = next
		}
	}
	const inlineFields = watchRemarkFields + " " + inlineRemarkFields
	const threadFields = "rows:reviewThreads(first:100,after:$after){" + watchPageInfo + " nodes{id comments(first:10){" + watchPageInfo + " nodes{" + inlineFields + "}}}}"
	for after := ""; ; {
		var out struct {
			Rows remarkConnection[struct {
				ID       string
				Comments remarkConnection[watchComment]
			}]
		}
		who, e := s.watchReadPage(ctx, r, threadFields, ",$after:String", cursorVars(after), &out, s.remarkPage)
		if e != nil || who != viewer || out.Rows.Nodes == nil || out.Rows.PageInfo.HasNextPage == nil {
			return nil
		}
		for _, thread := range out.Rows.Nodes {
			page := thread.Comments
			for cursor := ""; ; {
				if page.Nodes == nil || page.PageInfo.HasNextPage == nil {
					return nil
				}
				if !collect(page.Nodes, "review-comment") {
					return nil
				}
				if !*page.PageInfo.HasNextPage {
					break
				}
				next := page.PageInfo.EndCursor
				if next == "" || next == cursor {
					return nil
				}
				cursor = next
				var tail struct {
					Viewer struct{ Login string }
					Node   *struct {
						ID          string
						PullRequest struct{ URL string }
						Comments    remarkConnection[watchComment]
					}
				}
				const query = "query($thread:ID!,$after:String!){viewer{login} node(id:$thread){... on PullRequestReviewThread {id pullRequest{url} comments(first:100,after:$after){" + watchPageInfo + " nodes{" + inlineFields + "}}}}}"
				if s.remarkPage(ctx, r.folder, query, []string{"-f", "thread=" + thread.ID, "-f", "after=" + next}, &tail) != nil || tail.Viewer.Login != viewer || tail.Node == nil || tail.Node.ID != thread.ID || !strings.EqualFold(tail.Node.PullRequest.URL, r.url) {
					return nil
				}
				page = tail.Node.Comments
			}
		}
		if !*out.Rows.PageInfo.HasNextPage {
			break
		}
		next := out.Rows.PageInfo.EndCursor
		if next == "" || next == after {
			return nil
		}
		after = next
	}
	return rows
}

var ErrPullRemarkChanged = errors.New("the comment changed; review its latest version")
var ErrPullRemarkTooLarge = errors.New("the full comment exceeds the review size limit")

// The node id comes from the retained PR event. Verify the forge type, canonical
// permalink, attribution and bytes again before handing its body to a draft.
func (s *Service) ReadPullRemark(ctx context.Context, folder string, pr api.PullRequestContext, observed api.PullWatchRemark) (api.PullRequestContext, error) {
	types := map[string]string{"issue-comment": "IssueComment", "review": "PullRequestReview", "review-comment": "PullRequestReviewComment"}
	typ := types[observed.Kind]
	if typ == "" || observed.Version == "" {
		return pr, ErrPullWatchInaccessible
	}
	fields := "createdAt"
	switch observed.Kind {
	case "review":
		fields = "submittedAt state"
	case "review-comment":
		fields = inlineRemarkFields
	}
	query := "query($id:ID!){viewer{login} node(id:$id){__typename ... on " + typ + " {" + watchRemarkFields + " " + fields + "}}}"
	var reply struct {
		Viewer struct{ Login string }
		Node   *struct {
			watchComment
			Type string `json:"__typename"`
		}
	}
	if err := s.forgeGraphQLWithin(ctx, folder, query, []string{"-f", "id=" + observed.ID}, &reply, api.ReviewResponseLimit); err != nil {
		if errors.Is(err, errForgePageTooLarge) {
			return pr, ErrPullRemarkTooLarge
		}
		return pr, err
	}
	n := reply.Node
	if n == nil || n.Body == nil || n.IsMinimized || reply.Viewer.Login == "" || n.Type != typ || n.ID != observed.ID {
		return pr, ErrPullWatchInaccessible
	}
	current, err := n.remark(observed.Kind)
	if err != nil || current.Version != observed.Version {
		return pr, ErrPullRemarkChanged
	}
	observed.Freeze(*n.Body)
	pr.Remark = &observed
	if !pr.Valid() {
		return pr, ErrPullRemarkChanged
	}
	return pr, nil
}
