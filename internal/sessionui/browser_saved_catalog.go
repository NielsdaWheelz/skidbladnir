package sessionui

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Profiles authorize reads. Two profiles may read the same account and thread.
type savedIdentity struct{ machine, provider, account, thread string }

func (r retainedSelection) identity() savedIdentity {
	return savedIdentity{r.scope.machine, strings.ToLower(r.scope.provider), r.scope.account, r.row.Conversation.Thread}
}

type savedRecord struct {
	retainedSelection
	activity time.Time
}

type savedSource struct {
	cancel  context.CancelFunc
	scope   retainedScope
	problem string
	rows    []savedRecord
	partial []api.CatalogPartialReason
	// Unread rows are at most as recent as through. Before the first
	// nonempty page there is no bound.
	through         time.Time
	next            string
	loaded, loading bool
	cursors         map[string]bool
}

type savedCatalog struct {
	closedOnly   bool
	roster       []savedEnrollment
	started      time.Time
	shelf, query string
	sources      []*savedSource
	ctx          context.Context
	cancel       context.CancelFunc
}

func (c *savedCatalog) complete() bool {
	return c != nil && len(c.sources) > 0 && !slices.ContainsFunc(c.sources, func(s *savedSource) bool {
		return !s.loaded || s.next != "" || s.problem != "" || len(s.partial) > 0
	})
}

func catalogNotice(reason api.CatalogPartialReason) string {
	switch reason {
	case api.CatalogWriterStateUnknown:
		return "some chats omitted · writer status unknown"
	case api.CatalogThreadMetadataUnresolved:
		return "some chats omitted · thread metadata unresolved"
	default:
		return "catalog read incomplete"
	}
}

func (s *savedSource) accept(page api.AgentConversationPage, shelf string) {
	rows, next := page.Conversations, page.NextCursor
	s.loaded, s.loading = true, false
	if next != "" && s.cursors[next] {
		s.problem = "catalog continuation repeated"
		return
	}
	var admitted []savedRecord
	through := s.through
	for _, row := range rows {
		at, err := time.Parse(time.RFC3339Nano, row.CatalogTimestamp(shelf))
		cwd, _, _ := parseDirectoryDraft(row.CWD)
		if err != nil || !through.IsZero() && at.After(through) || !strings.HasPrefix(cwd, "/") ||
			!api.ValidAgentThread(row.Conversation.Thread) || !row.Conversation.MatchesAccount(s.scope.provider, s.scope.account) {
			s.rows, s.problem = nil, "catalog identity or activity order changed"
			return
		}
		through = at
		state := "active"
		if row.Lifecycle != nil {
			state = row.Lifecycle.State
		}
		if state == "deleted" {
			continue
		}
		if row.Archived || row.NativeArchived || state == "archived" {
			row.Archived = true
			state = "archived"
		}
		if shelf == "recent" && (state == "active" || state == "settled") || shelf == state {
			admitted = append(admitted, savedRecord{retainedSelection{s.scope, row}, at})
		}
	}
	for _, reason := range page.PartialReasons {
		if !slices.Contains(s.partial, reason) {
			s.partial = append(s.partial, reason)
		}
	}
	s.rows = append(s.rows, admitted...)
	s.through, s.next = through, next
	if next != "" {
		if s.cursors == nil {
			s.cursors = make(map[string]bool)
		}
		s.cursors[next] = true
	} else if page.Truncated && len(page.PartialReasons) == 0 {
		s.problem = "partial catalog · host supplied no continuation"
	}
}

// A page boundary may split a timestamp tie. Publish only rows strictly
// newer than every unread tail until the whole tie is available to sort.
func (c *savedCatalog) window(limit int, allow func(retainedSelection) bool) (visible []retainedSelection, need []*savedSource, more bool) {
	var bound time.Time
	var unknown bool
	var rows []savedRecord
	for _, s := range c.sources {
		rows = append(rows, s.rows...)
		if s.problem != "" || s.loaded && s.next == "" {
			continue
		}
		more = true
		if s.through.IsZero() {
			unknown = true
		} else if s.through.After(bound) {
			bound = s.through
		}
	}
	slices.SortFunc(rows, func(a, b savedRecord) int {
		return cmp.Or(b.activity.Compare(a.activity), cmp.Compare(a.scope.machine, b.scope.machine),
			cmp.Compare(a.scope.provider, b.scope.provider), cmp.Compare(a.scope.account, b.scope.account),
			cmp.Compare(a.row.Conversation.Thread, b.row.Conversation.Thread), cmp.Compare(a.scope.profile, b.scope.profile))
	})
	seen := make(map[savedIdentity]bool)
	for _, r := range rows {
		if unknown || !bound.IsZero() && !r.activity.After(bound) {
			break
		}
		id := r.identity()
		if seen[id] || allow != nil && !allow(r.retainedSelection) {
			continue
		}
		if len(visible) == limit {
			more = true
			break
		}
		visible = append(visible, r.retainedSelection)
		seen[id] = true
	}
	if len(visible) < limit && more {
		for _, s := range c.sources {
			if s.problem == "" && (!s.loaded || s.next != "") && (s.through.IsZero() || !unknown && s.through.Equal(bound)) {
				need = append(need, s)
			}
		}
	}
	return
}
