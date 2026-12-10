package sessionui

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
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
	savedEnrollment
	coverage savedCoverage
	verified *savedSource // prior observation during a first-page refresh
	cancel   context.CancelFunc
	read     uint64
	rows     []savedRecord
	// Unread rows are at most as recent as through. Before the first
	// nonempty page there is no bound.
	through time.Time
	next    string
	cursors map[string]bool
}

type savedCoverage interface{ savedCoverage() }
type savedComplete struct{}
type savedPartial []api.CatalogPartialReason
type savedFailed string

func (savedComplete) savedCoverage() {}
func (savedPartial) savedCoverage()  {}
func (savedFailed) savedCoverage()   {}

type savedCatalog struct {
	closedOnly   bool
	scope        retainedScope
	started      time.Time
	shelf, query string
	sources      []*savedSource
	ctx          context.Context
	cancel       context.CancelFunc
}

func (c *savedCatalog) complete() bool {
	return c != nil && len(c.sources) > 0 && !slices.ContainsFunc(c.sources, func(s *savedSource) bool {
		_, complete := s.coverage.(savedComplete)
		return !complete || s.next != ""
	})
}

func (s *savedSource) observed() *savedSource {
	if s.verified != nil {
		return s.verified
	}
	return s
}

func (s *savedSource) accept(page api.AgentConversationPage, shelf string) {
	rows, next := page.Conversations, page.NextCursor
	s.verified, s.cancel = nil, nil
	if next != "" && s.cursors[next] {
		s.fail("catalog continuation repeated", false)
		return
	}
	var admitted []savedRecord
	through := s.through
	for _, row := range rows {
		at, err := time.Parse(time.RFC3339Nano, row.CatalogTimestamp(shelf))
		cwd, _, _ := parseDirectoryDraft(row.CWD)
		if err != nil || !through.IsZero() && at.After(through) || !strings.HasPrefix(cwd, "/") ||
			!api.ValidAgentThread(row.Conversation.Thread) || !row.Conversation.MatchesAccount(s.scope.provider, s.scope.account) {
			s.fail("catalog identity or activity order changed", false)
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
	reasons, _ := s.coverage.(savedPartial)
	for _, reason := range page.PartialReasons {
		if !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	if len(reasons) == 0 {
		s.coverage = savedComplete{}
	} else {
		s.coverage = reasons
	}
	s.rows = append(s.rows, admitted...)
	s.through, s.next = through, next
	if next != "" {
		if s.cursors == nil {
			s.cursors = make(map[string]bool)
		}
		s.cursors[next] = true
	} else if page.Truncated && len(page.PartialReasons) == 0 {
		s.fail("host supplied no catalog continuation", true)
	}
}

func (s *savedSource) fail(reason string, retainRows bool) {
	s.coverage, s.verified, s.cancel, s.next = savedFailed(reason), nil, nil, ""
	if !retainRows {
		s.rows = nil
	}
}

func (s *savedSource) unread() bool {
	return s.coverage == nil || s.next != ""
}

func (s *savedSource) stopRead() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

type statusCatalog struct {
	issue  statusIssue
	detail string
	action *savedStatusAction
}

func (statusCatalog) conditionStatus() {}

type savedStatusAction struct {
	catalog *savedCatalog
	source  *savedSource
	read    uint64
	view    selectedView
	group   group.Label
	grouped bool
}

func (m *model) savedSourceLabel(scope retainedScope) string {
	host := scope.machine
	if i := m.peerIndex(host); i >= 0 {
		host = cmp.Or(m.peers[i].Label, host)
	}
	return host + " / " + m.profileIdentity(scope.machine, scope.provider, scope.profile).Mark()
}

func (m *model) catalogStatus() []statusCondition {
	c := m.savedBrowser.catalog
	loading := c == nil && len(savedEnrollments(m.peers, false)) != 0
	var conditions []statusCondition
	if c != nil {
		for _, source := range c.sources {
			scope := source.scope
			i := m.peerIndex(scope.machine)
			if i < 0 || !m.peers[i].OK {
				loading = loading || i >= 0 && checking(m.peers[i])
				continue // the inventory reporter owns host outages
			}
			if source.problem == "" && m.savedScopeProblem(scope) != "" {
				continue
			}
			issue := statusIssue{kind: "catalog", machine: scope.machine, source: "saved chats",
				subject: fmt.Sprintf("%q/%q/%q", scope.profile, scope.provider, scope.account)}
			label := m.savedSourceLabel(scope)
			switch coverage := source.observed().coverage.(type) {
			case nil:
				loading = true
			case savedFailed:
				issue.text = label + " · " + string(coverage)
				conditions = append(conditions, issue)
			case savedPartial:
				var reasons []string
				for _, reason := range coverage {
					switch reason {
					case api.CatalogReadIncomplete:
						reasons = append(reasons, "catalog read incomplete")
					case api.CatalogThreadMetadataUnresolved:
						reasons = append(reasons, "thread metadata unresolved")
					case api.CatalogWriterStateUnknown:
						reasons = append(reasons, "writer status unknown")
					}
				}
				issue.text = label + " · saved-chat list incomplete"
				entry := statusCatalog{issue: issue, detail: strings.Join(reasons, " · ")}
				entry.action = m.catalogAction(c, source)
				conditions = append(conditions, entry)
			}
		}
		if len(c.sources) == 0 && c.scope != (retainedScope{}) {
			// A scoped history survives the loss of its enrollment as a view.
			if i := m.peerIndex(c.scope.machine); i >= 0 && m.peers[i].OK {
				issue := statusIssue{"catalog", c.scope.machine, "saved chats", c.scope.profile, m.savedSourceLabel(c.scope) + " · enrolled profile or account changed"}
				conditions = append(conditions, statusCatalog{issue: issue})
			}
		}
	}
	if loading && !slices.ContainsFunc(m.rows, func(r browserRow) bool { return r.saved != nil || r.owner != nil }) {
		conditions = append(conditions, statusFirstLoad{"loading saved chats…"})
	}
	return conditions
}

func (m *model) catalogHasProblem() bool {
	c := m.savedBrowser.catalog
	return c != nil && slices.ContainsFunc(c.sources, func(source *savedSource) bool {
		i := m.peerIndex(source.scope.machine)
		if i < 0 || !m.peers[i].OK {
			return false
		}
		switch source.observed().coverage.(type) {
		case savedPartial, savedFailed:
			return true
		default:
			return false
		}
	})
}

func (m *model) catalogAction(c *savedCatalog, source *savedSource) *savedStatusAction {
	reasons, _ := source.coverage.(savedPartial)
	if !c.closedOnly || source.cancel != nil || m.fold.kind != foldNone || m.busy || m.blurred ||
		!slices.Contains(reasons, api.CatalogWriterStateUnknown) || m.savedScopeProblem(source.scope) != "" {
		return nil
	}
	group, grouped := m.savedGroup()
	return &savedStatusAction{c, source, source.read, m.view, group, grouped}
}

func (m *model) applySavedStatusAction(action savedStatusAction) tea.Cmd {
	b := &m.savedBrowser
	c := b.catalog
	if !m.ownsStatusKeys() || c == nil || c != action.catalog || !slices.Contains(c.sources, action.source) {
		return nil
	}
	if allowed := m.catalogAction(c, action.source); allowed == nil || *allowed != action {
		return nil
	}
	var command tea.Cmd
	if m.view.kind == viewResume {
		b.typing = false
		command = m.setHistoryFilter(b.shelf, false)
	} else {
		command = m.openScopedHistory("settled", false, action.source.scope)
	}
	// A repeated Enter still belongs to the inspector, even after rows arrive.
	b.landAfter, m.activationDisarmed = nil, true
	return command
}

// A page boundary may split a timestamp tie. Publish only rows strictly
// newer than every unread tail until the whole tie is available to sort.
func (c *savedCatalog) window(limit int, allow func(retainedSelection) bool) (visible []retainedSelection, need []*savedSource, more bool) {
	var bound time.Time
	var unknown bool
	var rows []savedRecord
	for _, s := range c.sources {
		rows = append(rows, s.rows...)
		if !s.unread() {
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
			if s.unread() && (s.through.IsZero() || !unknown && s.through.Equal(bound)) {
				need = append(need, s)
			}
		}
	}
	return
}
