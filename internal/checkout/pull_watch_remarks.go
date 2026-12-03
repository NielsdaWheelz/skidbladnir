package checkout

import (
	"context"
	"strings"
	"time"
)

type watchComment struct {
	ID, Body, CreatedAt, LastEditedAt, URL, State, SubmittedAt, Path string
	IsMinimized                                                      bool
	Author                                                           struct{ Login string }
}

func (c watchComment) remark(kind string) (WatchRemark, bool) {
	at := c.CreatedAt
	if kind == "review" {
		at = c.SubmittedAt
	}
	if c.IsMinimized || at == "" || c.ID == "" || (kind == "review" && strings.TrimSpace(c.Body) == "" && c.State != "APPROVED" && c.State != "CHANGES_REQUESTED") {
		return WatchRemark{}, false
	}
	if _, e := time.Parse(time.RFC3339Nano, at); e != nil {
		return WatchRemark{}, false
	}
	if c.LastEditedAt != "" {
		if _, e := time.Parse(time.RFC3339Nano, c.LastEditedAt); e != nil {
			return WatchRemark{}, false
		}
	}
	return WatchRemark{ID: c.ID, Kind: kind, Author: c.Author.Login, Body: c.Body, CreatedAt: at, EditedAt: c.LastEditedAt, URL: c.URL, Path: c.Path, ReviewState: c.State}, true
}

const watchRemarkFields = "id body url lastEditedAt isMinimized author{login}"
const watchPageInfo = "pageInfo{hasNextPage endCursor}"

// All three sources share a watermark. If any page is missing, retain the old
// watermark and allow unrelated check and conflict transitions to be observed.
func (s *Service) watchRemarks(ctx context.Context, r watchRef, viewer string) []WatchRemark {
	rows := []WatchRemark{}
	for _, source := range []struct{ connection, fields, kind string }{
		{"comments", watchRemarkFields + " createdAt", "issue-comment"},
		{"reviews", watchRemarkFields + " submittedAt state", "review"},
	} {
		for after := ""; ; {
			var out struct{ Rows watchPage[watchComment] }
			fields := "rows:" + source.connection + "(first:100,after:$after){" + watchPageInfo + " nodes{" + source.fields + "}}"
			who, e := s.watchRead(ctx, r, fields, ",$after:String", cursorVars(after), &out)
			if e != nil || who != viewer || out.Rows.Nodes == nil {
				return nil
			}
			for _, node := range out.Rows.Nodes {
				if c, ok := node.remark(source.kind); ok {
					rows = append(rows, c)
				}
			}
			if !out.Rows.PageInfo.HasNextPage {
				break
			}
			next := out.Rows.PageInfo.EndCursor
			if next == "" || next == after {
				return nil
			}
			after = next
		}
	}
	const inlineFields = watchRemarkFields + " createdAt path"
	const threadFields = "rows:reviewThreads(first:100,after:$after){" + watchPageInfo + " nodes{id comments(first:10){" + watchPageInfo + " nodes{" + inlineFields + "}}}}"
	for after := ""; ; {
		var out struct {
			Rows watchPage[struct {
				ID       string
				Comments watchPage[watchComment]
			}]
		}
		who, e := s.watchRead(ctx, r, threadFields, ",$after:String", cursorVars(after), &out)
		if e != nil || who != viewer || out.Rows.Nodes == nil {
			return nil
		}
		for _, thread := range out.Rows.Nodes {
			page := thread.Comments
			for cursor := ""; ; {
				if page.Nodes == nil {
					return nil
				}
				for _, node := range page.Nodes {
					if c, ok := node.remark("review-comment"); ok {
						rows = append(rows, c)
					}
				}
				if !page.PageInfo.HasNextPage {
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
						Comments    watchPage[watchComment]
					}
				}
				const query = "query($thread:ID!,$after:String!){viewer{login} node(id:$thread){... on PullRequestReviewThread {id pullRequest{url} comments(first:100,after:$after){" + watchPageInfo + " nodes{" + inlineFields + "}}}}}"
				if s.forgeGraphQL(ctx, r.folder, query, []string{"-f", "thread=" + thread.ID, "-f", "after=" + next}, &tail) != nil || tail.Viewer.Login != viewer || tail.Node == nil || tail.Node.ID != thread.ID || !strings.EqualFold(tail.Node.PullRequest.URL, r.url) {
					return nil
				}
				page = tail.Node.Comments
			}
		}
		if !out.Rows.PageInfo.HasNextPage {
			break
		}
		next := out.Rows.PageInfo.EndCursor
		if next == "" || next == after {
			return nil
		}
		after = next
	}
	seen := make(map[string]bool, len(rows))
	unified := rows[:0]
	for _, row := range rows {
		key := row.ID + "\x00" + row.EditedAt
		if !seen[key] {
			unified = append(unified, row)
			seen[key] = true
		}
	}
	return unified
}
