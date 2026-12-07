package sessionui

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

const savedPageSize = 30
const settledPreviewSize = 10
const settledMoreSize = 25

type savedBrowser struct {
	closedOnly                    bool
	backIndex                     int
	backTyping                    bool
	settledExpanded               bool
	landAfter                     *browserRowKey
	catalog, previous             *savedCatalog
	back                          selectedView
	backKey, actionFocus          browserRowKey
	haveBackKey, focusing, typing bool
	limit                         int
	shelf, query                  string
	groups                        map[savedIdentity]group.Label
	selected                      []retainedSelection
	pending                       []fleetclient.SavedConversationChange
	pendingRevision               uint64
	pendingRead                   bool
	pendingProblem                string
}

type savedEnrollment struct {
	scope              retainedScope
	problem, inventory string
}

func savedEnrollments(peers []fleetclient.Peer, closedOnly bool) []savedEnrollment {
	var result []savedEnrollment
	seen := make(map[string]bool)
	for _, peer := range peers {
		if seen[peer.Machine] {
			continue
		}
		seen[peer.Machine] = true
		host := retainedScope{machine: peer.Machine}
		if !peer.OK {
			problem := "inventory unavailable"
			if checking(peer) {
				problem = "checking inventory"
			}
			result = append(result, savedEnrollment{scope: host, problem: problem})
			continue
		}

		before := len(result)
		for _, p := range peer.Profiles {
			if !p.Supports(api.LaunchManaged) {
				continue
			}
			e := savedEnrollment{scope: retainedScope{peer.Machine, p.Key, p.Provider, p.RetainedAccountScope()}}
			if closedOnly {
				// A writer change can age a closed observation of this account.
				// Ordinary history depends only on the enrolled scope.
				var inventory strings.Builder
				for _, session := range peer.Sessions {
					a := session.Agent
					if a != nil && strings.EqualFold(a.Provider, p.Provider) && (a.Profile == "" || a.Profile == p.Key) {
						fmt.Fprintf(&inventory, "%q/%d/%q", session.Ref.IdentityToken, a.PID, a.StartIdentity)
					}
				}
				e.inventory = inventory.String()
			}
			if p.Key == "" || p.Provider == "" || !api.ValidSHA256(e.scope.account) {
				e.problem = "profile account unavailable"
			}
			result = append(result, e)
		}
		if len(result) == before {
			result = append(result, savedEnrollment{scope: host, problem: "no enrolled managed profiles"})
		}
	}
	slices.SortFunc(result, func(a, b savedEnrollment) int {
		return cmp.Or(cmp.Compare(a.scope.machine, b.scope.machine), cmp.Compare(a.scope.profile, b.scope.profile),
			cmp.Compare(a.scope.provider, b.scope.provider), cmp.Compare(a.scope.account, b.scope.account))
	})
	return slices.Compact(result)
}

func (m *model) savedScopeProblem(scope retainedScope) string {
	i := m.peerIndex(scope.machine)
	if i < 0 || !m.peers[i].OK {
		return "machine inventory unavailable"
	}
	for _, p := range m.peers[i].Profiles {
		if p.Supports(api.LaunchManaged) && p.Key == scope.profile && p.Provider == scope.provider && p.RetainedAccountScope() == scope.account && api.ValidSHA256(scope.account) {
			return ""
		}
	}
	return "enrolled profile or account changed"
}

// Older catalogs and pane-backed chats can lack a recorded group. Remember
// only groups seen on the exact conversation's live writer.
func (m *model) observeSavedGroups() {
	b := &m.savedBrowser
	if b.groups == nil {
		b.groups = make(map[savedIdentity]group.Label)
	}
	for _, peer := range m.peers {
		if !peer.OK {
			continue
		}
		for _, s := range peer.Sessions {
			if !managedSession(s) {
				continue
			}
			a := s.Agent
			decision := s.TerminalStatus.Decision
			if decision.Valid() {
				b.groups[savedIdentity{peer.Machine, strings.ToLower(a.Provider), decision.Account, decision.Thread}] = s.Group
			}
			var target *api.ReviewTarget
			if r := m.managedViews[s.Ref.Reference]; r != nil && boundSavedWriter(s, r.latest.Target) {
				target = r.latest.Target
			}
			row := peer.Row(s)
			if w := m.workCatalog[sessionBrowserRow(&row).key]; w != nil && w.err == nil && boundSavedWriter(s, &w.target) {
				target = &w.target
			}
			if target != nil {
				b.groups[savedIdentity{peer.Machine, strings.ToLower(a.Provider), target.Account, target.Thread}] = s.Group
			}
		}
	}
}

func (m *model) savedGroup() (group.Label, bool) {
	v := m.view
	if v.kind == viewResume {
		v = m.savedBrowser.back
	}
	if v.kind == viewSearch {
		v = m.sessionSearch.from
	}
	return v.label, v.kind == viewGroup
}

func (m *model) savedWindow(c *savedCatalog) ([]retainedSelection, []*savedSource, bool) {
	b := &m.savedBrowser
	if c == nil {
		return nil, nil, false
	}
	limit := settledPreviewSize + settledMoreSize
	if m.view.kind == viewResume {
		limit = max(savedPageSize, b.limit)
	} else if c.shelf != "settled" {
		return nil, nil, false
	} else if c.complete() {
		// All pages are here. Count every matching identity without another read.
		limit = math.MaxInt
	}
	label, grouped := m.savedGroup()
	return c.window(limit, func(r retainedSelection) bool {
		if m.savedScopeProblem(r.scope) != "" {
			return false
		}
		if !grouped {
			return true
		}
		if r.row.Group != nil {
			return *r.row.Group == label.String()
		}
		known, ok := b.groups[r.identity()]
		return ok && known == label
	})
}

type savedPageRead struct {
	catalog *savedCatalog
	source  *savedSource
	cursor  string
	result  fleetclient.Result
}

func (m *model) fetchSavedPages() tea.Cmd {
	if m.blurred || m.client == nil {
		return nil
	}
	c := m.savedBrowser.catalog
	_, need, _ := m.savedWindow(c)
	var commands []tea.Cmd
	for _, s := range need {
		if s.loading {
			continue
		}
		s.loading = true
		scope, cursor := s.scope, s.next
		client := m.client
		ctx, cancel := context.WithCancel(c.ctx)
		s.cancel = cancel
		commands = append(commands, func() tea.Msg {
			defer cancel()
			if cursor == "" && c.query != "" {
				timer := time.NewTimer(150 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return nil
				}
			}
			return savedPageRead{c, s, cursor, client.ConversationPage(ctx, scope.machine, api.AgentConversationsRequest{View: api.ConversationHistory, Profile: scope.profile, Query: c.query, Shelf: c.shelf, ClosedOnly: c.closedOnly, Cursor: cursor})}
		})
	}
	return tea.Batch(commands...)
}

func (m *model) refreshSavedBrowser() tea.Cmd {
	if m.ctx == nil || m.ctx.Err() != nil || m.client == nil {
		return nil
	}
	b := &m.savedBrowser
	m.observeSavedGroups()
	shelf, query := "settled", ""
	if m.view.kind == viewResume {
		shelf, query = cmp.Or(b.shelf, "recent"), b.query
	}
	closedOnly := m.view.kind != viewResume || b.closedOnly
	roster := savedEnrollments(m.peers, closedOnly)
	c := b.catalog
	fresh := c == nil || c.closedOnly != closedOnly || c.shelf != shelf || c.query != query || time.Since(c.started) > time.Minute && !slices.ContainsFunc(c.sources, func(s *savedSource) bool { return s.loading })
	if fresh {
		if c != nil && c != b.previous {
			c.cancel()
		}
		ctx, cancel := context.WithCancel(m.ctx)
		c = &savedCatalog{closedOnly: closedOnly, shelf: shelf, query: query, ctx: ctx, cancel: cancel, started: time.Now()}
		b.catalog = c
	}
	changed := !slices.Equal(c.roster, roster)
	if changed {
		prior := make(map[savedEnrollment]*savedSource, len(c.sources))
		for i, s := range c.sources {
			prior[c.roster[i]] = s
		}
		c.sources = nil
		for _, e := range roster {
			source := prior[e]
			if source == nil {
				source = &savedSource{scope: e.scope, problem: e.problem}
			}
			delete(prior, e)
			c.sources = append(c.sources, source)
		}
		for _, s := range prior {
			if s.cancel != nil {
				s.cancel()
			}
		}
		c.roster = roster
	}
	if fresh || changed {
		m.rebuild()
	}
	var reminders tea.Cmd
	if !b.pendingRead || changed {
		reminders = m.readSavedReminders()
	}
	return tea.Batch(reminders, m.fetchSavedPages())
}

func (m *model) invalidateSavedCatalog() tea.Cmd {
	b := &m.savedBrowser
	if b.catalog != nil {
		b.catalog.cancel()
		b.catalog = nil
	}
	if b.previous != nil {
		b.previous.cancel()
		b.previous = nil
	}
	return m.refreshSavedBrowser()
}

func (m *model) openAgentHistory(shelf string, closedOnly bool) tea.Cmd {
	if m.view.kind == viewResume {
		return m.refreshSavedBrowser()
	}
	b := &m.savedBrowser
	b.back, b.previous = m.view, b.catalog
	b.closedOnly = closedOnly
	b.backIndex, b.backTyping = m.cursor, m.sessionSearch.typing
	m.sessionSearch.typing = false
	if r := m.selectedEntry(); r != nil {
		b.backKey, b.haveBackKey = r.key, true
	} else {
		b.haveBackKey = false
	}
	b.shelf, b.query, b.limit, b.typing, b.focusing = shelf, "", savedPageSize, false, false
	b.landAfter = &browserRowKey{}
	if shelf == "settled" && closedOnly {
		b.limit = settledPreviewSize + settledMoreSize
		for _, row := range slices.Backward(m.rows) {
			if row.saved != nil {
				b.landAfter = &row.key
				break
			}
		}
	} else if m.view.kind == viewSearch {
		b.query = m.view.words
	}
	if b.catalog != nil && (b.catalog.shelf != shelf || b.catalog.query != b.query || b.catalog.closedOnly != b.closedOnly) {
		b.catalog = nil
	}
	m.fold = fold{}
	m.view = selectedView{kind: viewResume}
	m.cursor, m.guest = -1, false
	m.rebuild()
	if b.haveBackKey && b.backKey.kind == browserSaved {
		if i := m.browserKeyIndex(b.backKey); i >= 0 {
			m.navigateRow(i)
			b.landAfter = nil
		}
	}
	m.landSavedRows(false)
	return m.refreshSavedBrowser()
}

func (m *model) leaveSavedBrowser() tea.Cmd {
	b := &m.savedBrowser
	if c := b.catalog; c != nil && c != b.previous {
		c.cancel()
	}
	b.catalog, b.previous = b.previous, nil
	m.view, m.sessionSearch.typing = b.back, b.backTyping
	b.landAfter = nil
	m.cursor, m.guest = -1, false
	b.typing, b.focusing, b.selected = false, false, nil
	m.rebuild()
	if b.haveBackKey {
		if i := m.browserKeyIndex(b.backKey); i >= 0 {
			m.navigateRow(i)
		} else if old := m.rowForReference(b.backKey.ref); b.backKey.kind == browserSession && old != nil && sessionBrowserRow(old).key == b.backKey {
			m.selectGuest(b.backIndex, old)
		} else if len(m.rows) > 0 {
			m.navigateRow(min(max(0, b.backIndex), len(m.rows)-1))
			m.activationDisarmed = true
		}
	}
	return m.refreshSavedBrowser()
}

func (r retainedSelection) title() string {
	return cmp.Or(displaytext.SingleLine(r.row.Name), "untitled")
}

func (r retainedSelection) project() string {
	return displaytext.SingleLine(path.Base(cmp.Or(r.row.Project, r.row.CWD)))
}

// Add the source that separates the most equal labels. Only remaining ties
// need another field. Two chats in the same source use their thread ids.
func (m *model) distinguishSavedTitles(rows []browserRow) {
	type candidate struct {
		row    *browserRow
		fields [4]string
	}
	groups := make(map[[2]string][]candidate)
	for i := range rows {
		r := rows[i].saved
		if r == nil {
			continue
		}
		machine := r.scope.machine
		if j := m.peerIndex(machine); j >= 0 {
			machine = cmp.Or(m.peers[j].Label, machine)
			if slices.ContainsFunc(m.peers, func(p fleetclient.Peer) bool { return p.Label == machine && p.Machine != r.scope.machine }) {
				machine += " (" + r.scope.machine + ")"
			}
		}
		id := [2]string{r.title(), r.project()}
		groups[id] = append(groups[id], candidate{&rows[i], [4]string{machine, r.scope.provider, r.scope.profile, r.scope.account}})
	}
	var split func([]candidate)
	split = func(same []candidate) {
		if len(same) < 2 {
			return
		}
		var best map[string][]candidate
		var column int
		for i := range same[0].fields {
			parts := make(map[string][]candidate)
			for _, c := range same {
				value := c.fields[i]
				parts[value] = append(parts[value], c)
			}
			if len(parts) > len(best) {
				best, column = parts, i
			}
			if len(best) == len(same) {
				break
			}
		}
		if len(best) == 1 {
			for _, c := range same {
				id := []rune(c.row.key.id)
				n := min(6, len(id))
				for n < len(id) && slices.ContainsFunc(same, func(other candidate) bool {
					return other.row != c.row && strings.HasSuffix(other.row.key.id, string(id[len(id)-n:]))
				}) {
					n++
				}
				c.row.suffix = strings.TrimSpace(c.row.suffix + " #" + string(id[len(id)-n:]))
			}
			return
		}
		for value, part := range best {
			label := value
			if column == 3 {
				n := min(8, len(value))
				for other := range best {
					for n < len(value) && other != value && strings.HasPrefix(other, value[:n]) {
						n++
					}
				}
				label = value[:n]
			}
			for _, c := range part {
				c.row.suffix = strings.TrimSpace(c.row.suffix + " " + label)
			}
			split(part)
		}
	}
	for _, same := range groups {
		split(same)
	}
}

func (m *model) savedBrowserRows() []browserRow {
	b := &m.savedBrowser
	full := m.view.kind == viewResume
	var rows []browserRow
	source := func(id, title, detail string, scope retainedScope) {
		rows = append(rows, browserRow{key: browserRowKey{kind: browserSource, id: id, scope: scope}, title: title, detail: detail})
	}
	if full && (b.typing || b.query != "") {
		source("search", "search  "+b.query, "enter to finish", retainedScope{})
	}
	visible, need, more := m.savedWindow(b.catalog)
	// Do not hold responsive machines behind a blocked first request. These
	// rows form a safe prefix of the explicitly named available catalogs.
	partial := false
	if len(need) > 0 && b.catalog != nil {
		ready := *b.catalog
		ready.sources = nil
		for _, s := range b.catalog.sources {
			if !s.loaded && s.problem == "" {
				partial = true
				continue
			}
			ready.sources = append(ready.sources, s)
		}
		if partial {
			visible, _, _ = m.savedWindow(&ready)
		}
	}
	total := len(visible)
	depth := 0
	if !full {
		heading := "settled"
		if label, ok := m.savedGroup(); ok {
			heading += "-" + fleetview.GroupHeading(label)
		}
		switch {
		case b.catalog.complete():
			heading += fmt.Sprintf(" %d", total)
		case total > 0:
			heading += fmt.Sprintf(" %d+", total)
		}
		rows = append(rows, browserRow{key: browserRowKey{kind: browserSource, id: "settled"}, title: heading, hasChildren: true})
		visible = visible[:min(total, settledPreviewSize)]
		if !b.settledExpanded {
			visible = nil
		}
		depth = 1
	}
	for _, r := range visible {
		name := r.title()
		detail := r.project()
		if full && r.row.Lifecycle != nil && r.row.Lifecycle.State != "active" {
			detail += " · " + lifecycleLabel(r.row.Lifecycle)
		}
		if r.row.Pinned != nil && *r.row.Pinned {
			detail += " · pinned"
		}
		if slices.ContainsFunc(b.selected, func(other retainedSelection) bool { return r.identity() == other.identity() }) {
			name = "[x] " + name
		}
		k := browserRowKey{kind: browserSaved, scope: r.scope, id: r.row.Conversation.Thread}
		rows = append(rows, browserRow{key: k, saved: &r, title: name, detail: displaytext.SingleLine(detail), depth: depth})
	}
	m.distinguishSavedTitles(rows)
	if !full && b.settledExpanded && total > settledPreviewSize {
		source("history", fmt.Sprintf("show %d more", min(total-settledPreviewSize, settledMoreSize)), "", retainedScope{})
		rows[len(rows)-1].depth = 1
	}
	hasStatus := false
	if c := b.catalog; c != nil {
		// Enrollments are sorted by machine. The browser summarizes each machine;
		// full resume keeps the result of each profile's read.
		for sources := c.sources; len(sources) > 0; {
			machine := sources[0].scope.machine
			end := 1
			for end < len(sources) && sources[end].scope.machine == machine {
				end++
			}
			group := sources[:end]
			sources = sources[end:]
			host := machine
			if i := m.peerIndex(machine); i >= 0 {
				peer := m.peers[i]
				// The browser already reports this machine's inventory once below the list.
				if !peer.OK && (peer.Error != nil || len(peer.Sessions) == 0) {
					hasStatus = true
					continue
				}
				host = cmp.Or(peer.Label, machine)
			}
			start, failed := len(rows), 0
			for _, s := range group {
				reason := cmp.Or(s.problem, m.savedScopeProblem(s.scope))
				if reason == "" && !s.loading && !slices.Contains(need, s) {
					continue
				}
				hasStatus = true
				label := host
				if s.scope.profile != "" {
					label += " / " + s.scope.profile
				}
				if reason != "" {
					failed++
					source("unavailable", label+" · "+reason, "", s.scope)
				} else {
					source("waiting", "checking "+label, "", s.scope)
				}
			}
			count := len(rows) - start
			if !full && count > 1 {
				rows = rows[:start]
				scope := retainedScope{machine: machine}
				if failed == 0 {
					source("waiting", "checking "+host, "", scope)
				} else {
					title := fmt.Sprintf("%s · %d unavailable", host, failed)
					if failed < count {
						title += " · checking"
					}
					source("unavailable", title, "", scope)
				}
			}
			for _, s := range group {
				if s.problem != "" || m.savedScopeProblem(s.scope) != "" {
					continue
				}
				for _, reason := range s.partial {
					hasStatus = true
					detail := ""
					if reason == api.CatalogWriterStateUnknown {
						detail = "enter to show saved chats"
					}
					source(string(reason), host+" / "+s.scope.profile+" · "+catalogNotice(reason), detail, s.scope)
				}
			}
		}
	}
	if full && len(visible) == 0 && !hasStatus {
		switch {
		case b.catalog == nil:
			source("waiting", "checking saved chats…", "", retainedScope{})
		case len(b.catalog.sources) == 0:
			source("empty", "no enrolled machines", "", retainedScope{})
		case b.closedOnly:
			source("empty", "no matching closed chats", "", retainedScope{})
		default:
			source("empty", "no matching saved chats", "", retainedScope{})
		}
	} else if full && len(visible) > 0 && len(need) == 0 && more {
		detail := "next page by last activity"
		if b.shelf == "settled" {
			detail = "next page by settlement time"
		}
		source("more", "more chats", detail, retainedScope{})
	}
	if full {
		filter := "closed only off"
		if b.closedOnly {
			filter = "closed only on"
		}
		source("filters", "filters · "+savedShelfLabel(b.shelf)+" · "+filter, "", retainedScope{})
	}
	if b.pendingProblem != "" {
		source("reminders", "pending changes unavailable", b.pendingProblem, retainedScope{})
	}
	for _, change := range b.pending {
		q := change.Request
		scope := retainedScope{change.Machine, q.Profile, q.Conversation.Provider, q.Conversation.Account}
		rows = append(rows, browserRow{key: browserRowKey{kind: browserPending, scope: scope, id: change.ID}, section: "pending changes", title: savedChangeLabel(change), detail: "check again · " + scope.profile + " on " + scope.machine})
	}
	return rows
}

func savedShelfLabel(shelf string) string {
	if shelf == "" || shelf == "recent" {
		return "visible"
	}
	return shelf
}

// A deliberate search or page turn lands on the first newly visible chat.
// Manual movement cancels this request before a late response can steal focus.
func (m *model) landSavedRows(received bool) {
	b := &m.savedBrowser
	if b.landAfter == nil || b.typing || m.view.kind != viewResume || m.fold.kind != foldNone {
		return
	}
	after := *b.landAfter
	start := 0
	if after.kind == browserSaved {
		i := m.browserKeyIndex(after)
		if i < 0 {
			b.landAfter = nil
			return
		}
		start = i + 1
	}
	for i := start; i < len(m.rows); i++ {
		if m.rows[i].saved == nil {
			continue
		}
		b.landAfter = nil
		// A queued second enter still belongs to the search or page request.
		// Keep the cursor immediately before the new results for the next down.
		if received && (after.kind == browserSaved || b.query != "") {
			if after.kind == browserSaved {
				m.navigateRow(start - 1)
			} else if index := m.browserKeyIndex(browserRowKey{kind: browserSource, id: "search"}); index >= 0 {
				m.navigateRow(index)
			}
			m.activationDisarmed = true
			m.inform("results ready · ↓ to choose a chat")
			return
		}
		m.navigateRow(i)
		m.activationDisarmed = false
		return
	}
}
