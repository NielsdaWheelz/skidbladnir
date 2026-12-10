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
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

const savedPageSize = 30
const settledPreviewSize = 10
const settledMoreSize = 25

func settledBrowserKey() browserRowKey {
	return browserRowKey{kind: browserSource, id: "settled"}
}

func shelfRoom(body int) int {
	if body < 4 {
		return 0
	}
	return body / 2
}

// The heading always takes one line. If not all chats fit, reserve one more
// line for the continuation.
func shelfChats(total, room int) int {
	if total <= min(settledPreviewSize, room-1) {
		return total
	}
	return min(settledPreviewSize, room-2)
}

func (m *model) shelfStart() int {
	start := max(0, len(m.rows)-settledPreviewSize-2)
	for i, row := range slices.Backward(m.rows[start:]) {
		if row.key == settledBrowserKey() {
			return start + i
		}
	}
	return len(m.rows)
}

func (m *model) reconcileShelfRoom() {
	if !m.standalone && shelfRoom(m.listBody().body) != m.savedBrowser.room {
		m.rebuild()
	}
}

type recoveryChoice struct {
	query              string
	useProfileSettings bool
	slot               api.RecoverySlotRef
	scope              retainedScope
	authority          api.HostIdentity
}
type savedBrowser struct {
	recovery                      *recoveryChoice
	closedOnly                    bool
	backIndex                     int
	backTyping                    bool
	settledExpanded               bool
	landAfter                     *browserRowKey
	catalog, previous             *savedCatalog
	scope                         retainedScope
	back                          selectedView
	backKey, actionFocus          browserRowKey
	haveBackKey, focusing, typing bool
	limit, room                   int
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
			result = append(result, savedEnrollment{scope: host, problem: "inventory unavailable"})
			continue
		}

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
	if choice := m.savedBrowser.recovery; choice != nil && scope == choice.scope {
		if m.currentRecoveryPeer(*choice, false) != nil {
			return ""
		}
		return "recovery changed · select the session again"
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
		if m.savedBrowser.recovery != nil {
			// Native history belongs to the provider account and can lack a Skid group.
			return group.Label{}, false
		}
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
	read    uint64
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
		if s.cancel != nil || m.savedScopeProblem(s.scope) != "" {
			continue
		}
		s.read++
		read := s.read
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
			return savedPageRead{c, s, cursor, read, client.ConversationPage(ctx, scope.machine, api.AgentConversationsRequest{View: api.ConversationHistory, Profile: scope.profile, Query: c.query, Shelf: c.shelf, ClosedOnly: c.closedOnly, Cursor: cursor})}
		})
	}
	return tea.Batch(commands...)
}

func (m *model) refreshSavedBrowser() tea.Cmd {
	return m.refreshSavedCatalog(false)
}

func (m *model) refreshSavedCatalog(force bool) tea.Cmd {
	if m.ctx == nil || m.ctx.Err() != nil || m.client == nil {
		return nil
	}
	b := &m.savedBrowser
	m.observeSavedGroups()
	shelf, query, scope := "settled", "", retainedScope{}
	if m.view.kind == viewResume {
		shelf, query = cmp.Or(b.shelf, "recent"), b.query
		scope = b.scope
	}
	closedOnly := m.view.kind != viewResume || b.closedOnly
	roster := savedEnrollments(m.peers, closedOnly)
	if choice := b.recovery; choice != nil && scope == choice.scope {
		roster = []savedEnrollment{{scope: scope, problem: m.savedScopeProblem(scope)}}
	}
	if scope != (retainedScope{}) {
		roster = slices.DeleteFunc(roster, func(e savedEnrollment) bool {
			return e.scope != scope && e.scope != (retainedScope{machine: scope.machine})
		})
	}
	c := b.catalog
	same := c != nil && c.closedOnly == closedOnly && c.shelf == shelf && c.query == query && c.scope == scope
	fresh := !same || force || time.Since(c.started) > time.Minute && !slices.ContainsFunc(c.sources, func(s *savedSource) bool { return s.cancel != nil })
	changed := !same || !slices.EqualFunc(c.sources, roster, func(source *savedSource, enrollment savedEnrollment) bool {
		return source.savedEnrollment == enrollment
	})
	if fresh || changed {
		prior := make(map[retainedScope]*savedSource)
		if same {
			for _, s := range c.sources {
				prior[s.scope] = s
			}
		}
		if fresh {
			if c != nil {
				if c != b.previous {
					c.cancel()
				} else {
					c.started = time.Time{}
					for _, source := range c.sources {
						source.stopRead()
					}
				}
			}
			ctx, cancel := context.WithCancel(m.ctx)
			c = &savedCatalog{closedOnly: closedOnly, scope: scope, shelf: shelf, query: query, ctx: ctx, cancel: cancel, started: time.Now()}
			b.catalog = c
		}
		c.sources = nil
		for _, e := range roster {
			source := prior[e.scope]
			if fresh || source == nil || e != source.savedEnrollment {
				next := &savedSource{savedEnrollment: e}
				if e.problem != "" {
					next.fail(e.problem, false)
				} else if source != nil {
					verified := *source.observed()
					if verified.coverage != nil {
						verified.cancel = nil
						next.verified = &verified
					}
				}
				if source != nil {
					source.stopRead()
				}
				source = next
			}
			delete(prior, e.scope)
			c.sources = append(c.sources, source)
		}
		for _, source := range prior {
			source.stopRead()
		}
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
	}
	if b.previous != nil && b.previous != b.catalog {
		b.previous.cancel()
	}
	b.catalog, b.previous = nil, nil
	return m.refreshSavedBrowser()
}

func (m *model) retireSavedMachine(machine string) {
	b := &m.savedBrowser
	for _, c := range []*savedCatalog{b.catalog, b.previous} {
		if c == nil {
			continue
		}
		for _, s := range c.sources {
			if s.scope.machine == machine && s.problem == "" && m.savedScopeProblem(s.scope) != "" {
				s.stopRead()
				*s = savedSource{savedEnrollment: s.savedEnrollment, read: s.read}
			}
		}
	}
}

func (m *model) openAgentHistory(shelf string, closedOnly bool) tea.Cmd {
	return m.openScopedHistory(shelf, closedOnly, retainedScope{})
}

func (m *model) openScopedHistory(shelf string, closedOnly bool, scope retainedScope) tea.Cmd {
	if m.view.kind == viewResume {
		return m.refreshSavedBrowser()
	}
	b := &m.savedBrowser
	b.back, b.previous = m.view, b.catalog
	b.closedOnly, b.scope = closedOnly, scope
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
	} else if b.recovery != nil {
		b.query = b.recovery.query
	} else if m.view.kind == viewSearch {
		b.query = m.view.words
	}
	if b.catalog != nil && (b.catalog.shelf != shelf || b.catalog.query != b.query || b.catalog.closedOnly != b.closedOnly || b.catalog.scope != scope) {
		for _, s := range b.catalog.sources {
			s.stopRead()
		}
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
	b.scope = retainedScope{}
	b.recovery = nil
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
	b.room = shelfRoom(m.listBody().body)
	if !full && (b.room == 0 || m.view.kind == viewNeedsInput) {
		return nil
	}
	var rows []browserRow
	source := func(id, title, detail string, scope retainedScope) {
		rows = append(rows, browserRow{key: browserRowKey{kind: browserSource, id: id, scope: scope}, title: title, detail: detail})
	}
	if full && (b.typing || b.query != "") {
		source("search", "search  "+b.query, "enter to finish", retainedScope{})
	}
	var shown *savedCatalog
	if c := b.catalog; c != nil {
		observed := *c
		observed.sources = nil
		for _, s := range c.sources {
			if s = s.observed(); s.coverage != nil || s.next != "" {
				observed.sources = append(observed.sources, s)
			}
		}
		shown = &observed
	}
	visible, need, more := m.savedWindow(shown)
	complete := shown.complete() && len(shown.sources) == len(b.catalog.sources)
	total := len(visible)
	if !full {
		count := ""
		switch {
		case complete:
			count = fmt.Sprint(total)
		case total > 0:
			count = fmt.Sprintf("%d+", total)
		}
		rows = append(rows, browserRow{key: settledBrowserKey(), title: "settled", count: count, hasChildren: !complete || total > 0})
		k := 0
		if b.settledExpanded {
			k = shelfChats(total, b.room)
		}
		visible = visible[:k]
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
		if b.recovery != nil {
			detail += " · " + r.row.UpdatedAt + " · " + r.row.Conversation.Thread
		}
		k := browserRowKey{kind: browserSaved, scope: r.scope, id: r.row.Conversation.Thread}
		rows = append(rows, browserRow{key: k, saved: &r, title: name, detail: displaytext.SingleLine(detail)})
	}
	m.distinguishSavedTitles(rows)
	if !full && b.settledExpanded && total > len(visible) {
		n := min(total, settledPreviewSize+settledMoreSize) - len(visible)
		source("history", fmt.Sprintf("show %d more", n), "", retainedScope{})
	}
	if full && len(visible) == 0 && (complete || b.catalog != nil && len(b.catalog.sources) == 0 && b.scope == (retainedScope{})) {
		label := "no enrolled managed profiles"
		if complete {
			label = "no matching saved chats"
			if b.closedOnly {
				label = "no matching closed chats"
			}
		}
		source("empty", label, "", retainedScope{})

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
		if b.scope != (retainedScope{}) {
			filter += " · " + m.savedSourceLabel(b.scope)
		}
		source("filters", "filters · "+savedShelfLabel(b.shelf)+" · "+filter, "", retainedScope{})
	}
	return rows
}

func (m *model) appendPendingRows(rows []browserRow) []browserRow {
	for _, change := range m.savedBrowser.pending {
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
			return
		}
		m.navigateRow(i)
		m.activationDisarmed = false
		return
	}
}
