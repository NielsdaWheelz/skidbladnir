package sessionui

import (
	"cmp"
	"math"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type viewKind uint8

const (
	viewAll viewKind = iota
	viewNeedsInput
	viewGroup
	viewSearch
	viewResume
)

// selectedView is one collection, not intersecting filters. Its zero value is
// all; a group with the zero label selects unassigned sessions; a search lists
// the sessions its words match.
type selectedView struct {
	kind  viewKind
	label group.Label
	words string
}

// editSearch lists the sessions the words match. An empty box returns the view
// the search began in: the highlight keeps its row where that view shows it,
// else goes back to the row of the search's first /, as a guest where that
// view no longer lists it.
func (m *model) editSearch(words string) {
	if words != "" {
		m.chooseView(selectedView{kind: viewSearch, words: words})
		return
	}
	if m.view.kind != viewSearch {
		return
	}
	highlighted := m.selectedRef()
	m.chooseView(m.sessionSearch.from)
	if m.rowIndex(highlighted) < 0 {
		m.selectVisit(m.sessionSearch.row)
	}
}

// endSearch takes the keys from the box and lands where an emptied box does.
func (m *model) endSearch() {
	m.sessionSearch.typing = false
	m.sessionSearch.input = field{}
	m.selectField(nil)
	m.editSearch("")
}

func (m *model) beginSearch() {
	if m.view.kind != viewSearch {
		m.sessionSearch.from, m.sessionSearch.row = m.view, m.selectedRef()
		m.sessionSearch.input = field{}
	} else if m.sessionSearch.input.text() != m.view.words {
		m.sessionSearch.input = newField(m.view.words, textedit.Line, nil)
	}
	m.sessionSearch.typing = true
}

func (m *model) rebuild() { m.rebuildRevealing(fleetclient.Reference{}) }

func (m *model) rebuildRevealing(created fleetclient.Reference) {
	if d := m.fold.branch; d != nil && d.phase == closeLoading {
		defer func() {
			if m.fold.branch == d && !d.here(m) {
				m.leaveClose()
			}
		}()
	}
	previous, previousRows, selected := m.cursor, m.rows, m.selectedEntry()
	var retained *fleetclient.Row
	lostMachine := ""
	if selected != nil && selected.owner != nil {
		ref := selected.owner.Session.Ref.Reference
		retained = m.rowForReference(ref)
		if retained == nil {
			lostMachine = ref.Machine
		}
	}
	m.reconcileRowLoss(lostMachine)
	m.buildTree(retained, created)
	m.guest = false
	m.cursor = min(0, len(m.rows)-1)
	if !m.browserNavigated && m.view.kind == viewAll && (selected == nil || selected.key.kind == browserSource) {
		if index := slices.IndexFunc(m.rows, func(r browserRow) bool { return r.key.kind == browserSession }); index >= 0 {
			m.cursor = index
			return
		}
	}
	if selected == nil {
		return
	}
	if index := m.browserKeyIndex(selected.key); index >= 0 {
		m.cursor = index
		return
	}
	// A replacement can occupy the same screen position. An enter already in
	// flight for the vanished row must never open its replacement.
	m.activationDisarmed = true
	if selected.key.kind == browserSession && retained != nil {
		key := sessionBrowserRow(retained).key
		inline := m.fold.inline()
		// A live editor belongs to the session, not its current writer.
		if inline {
			if index := m.browserKeyIndex(key); index >= 0 {
				m.cursor = index
				return
			}
		}
		if (inline || key == selected.key) && m.selectGuest(previous, retained) {
			return
		}
	}
	if sid := selected.key.slot; sid.Valid() {
		machine := selected.key.ref.Machine
		if selected.key.kind == browserRecovery {
			machine = selected.key.scope.machine
		}
		if idx := slices.IndexFunc(m.rows, func(r browserRow) bool {
			return r.key.slot == sid && (r.key.ref.Machine == machine || r.key.scope.machine == machine)
		}); idx >= 0 {
			m.cursor = idx
			return
		}
	}
	for _, row := range previousRows[previous+1:] {
		if i := m.browserKeyIndex(row.key); i >= 0 {
			m.cursor = i
			return
		}
	}
	for _, row := range slices.Backward(previousRows[:previous]) {
		if i := m.browserKeyIndex(row.key); i >= 0 {
			m.cursor = i
			return
		}
	}
}

func (m *model) selectedEntry() *browserRow {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return nil
	}
	return &m.rows[m.cursor]
}

func (m *model) browserKeyIndex(key browserRowKey) int {
	return slices.IndexFunc(m.rows, func(row browserRow) bool { return row.key == key })
}

func (m *model) rowIndex(ref fleetclient.Reference) int {
	return slices.IndexFunc(m.rows, func(row browserRow) bool {
		return row.key.kind == browserSession && row.key.ref.SessionRef() == ref.SessionRef()
	})
}

func (m *model) selectVisit(ref fleetclient.Reference) {
	if index := m.rowIndex(ref); index >= 0 {
		if index != m.cursor {
			m.selectRow(index)
		}
	} else if row := m.rowForReference(ref); row != nil {
		m.selectGuest(m.cursor, row)
	}
}

// selectLinkedRow follows an admitted exact target through the ordinary browser
// views. A matching folded row becomes visible; a filtered row remains a guest.
func (m *model) selectLinkedRow(row *fleetclient.Row) {
	if m.fold.lost != nil {
		m.parkLostDraft()
	}
	m.endSearch()
	if m.view.kind == viewNeedsInput && (row.Session.Parent != nil || row.Session.ParentUnresolved) {
		m.chooseView(selectedView{})
	}
	ref := row.Session.Ref.Reference
	m.selectVisit(ref)
	if m.guest {
		m.rebuild()
	}
}

func (m *model) selectGuest(index int, row *fleetclient.Row) bool {
	if m.view.kind == viewResume || m.view.kind == viewNeedsInput && (row.Session.Parent != nil || row.Session.ParentUnresolved) {
		return false
	}
	if m.guest {
		m.rows = slices.Delete(m.rows, m.cursor, m.cursor+1)
	}
	index = min(max(0, index), len(m.rows))
	if end := slices.IndexFunc(m.rows[:index], func(r browserRow) bool {
		return r.key.kind == browserPending || r.key == settledBrowserKey()
	}); end >= 0 {
		index = end
	}
	m.cursor, m.guest = index, true
	m.rows = slices.Insert(m.rows, m.cursor, sessionBrowserRow(row))
	return true
}

// viewOptions includes every group observed in the fleet plus the selected group,
// in group order, so an empty selection survives and unassigned comes last.
// step walks it and header draws it, so drawn and stepped order are one.
func (m *model) viewOptions() []selectedView {
	labels := fleetclient.ObservedGroups(m.peers)
	if m.view.kind == viewGroup && !slices.Contains(labels, m.view.label) {
		labels = append(labels, m.view.label)
		slices.SortFunc(labels, group.Compare)
	}
	options := []selectedView{{kind: viewNeedsInput}, {kind: viewAll}}
	for _, label := range labels {
		options = append(options, selectedView{kind: viewGroup, label: label})
	}
	return options
}

// step clamps at each end of the same sequence the header renders. A search
// steps from the view it began in, and its highlight keeps its row where the
// stepped view lists it.
func (m *model) step(delta int) {
	m.activationDisarmed = false
	highlighted := m.selectedRef()
	m.endSearch()
	options := m.viewOptions()
	index := slices.Index(options, m.view)
	m.chooseView(options[min(max(0, index+delta), len(options)-1)])
	if row := m.rowIndex(highlighted); row >= 0 {
		m.navigateRow(row)
	}
}

func (m *model) chooseView(view selectedView) {
	if m.view == view {
		return
	}
	previous := m.selectedRef()
	m.leaveStatusQuestion()
	m.fold = fold{}
	m.searchCollapsed = nil
	m.wantedDecision = nil
	m.view = view
	m.rebuild()
	m.activationDisarmed = false
	// keep a surviving selection; otherwise begin at the first row of the view.
	if row := m.selectedRow(); row != nil && (m.guest || !row.Session.Ref.SessionEqual(previous)) {
		m.selectRow(0)
	}
	m.top = 0
}

func (m *model) move(delta int) {
	m.browserNavigated = true
	m.activationDisarmed = false
	next := m.cursor + delta
	if next >= 0 && next < len(m.rows) {
		m.navigateRow(next)
	}
}

func (m *model) navigateRow(index int) {
	if index == m.cursor {
		return
	}
	m.selectRow(index)
}

// selectRow uses the drawn index before removing the guest.
func (m *model) selectRow(index int) {
	if index != m.cursor && m.fold.branch != nil {
		m.leaveClose()
	}
	m.wantedDecision = nil
	if m.guest {
		m.rows = slices.Delete(m.rows, m.cursor, m.cursor+1)
		if index > m.cursor {
			index--
		}
		m.guest = false
	}
	m.cursor = min(index, len(m.rows)-1)
}

// A row keeps its own group. Its heading in all is the visible root's group.
type treeNode struct {
	row                fleetclient.Row
	children           []*treeNode // all settled direct children, in inventory order
	unresolved         bool
	childrenUnresolved bool
	relatedParent      *treeNode // observed ancestry, independent of the visible view
	walk               int       // starting index + 1 of the walk that checked this node
	queueRank          int
	childDecisions     int
	visibleChildren    int
	inView             bool
	searchMatch        bool
	searchOpen         bool
	parent             *treeNode
	depth              int
	heading            group.Label
	context            string
}

func (m *model) buildTree(selected *fleetclient.Row, created fleetclient.Reference) {
	m.sessionLineage = projectLineage(m.peers)
	m.firstQueued = ""
	m.rail.queued = 0
	firstRank := math.MaxInt
	if m.expanded == nil {
		m.expanded = make(map[api.SessionRef]bool)
	}
	for id := range m.expanded {
		if m.tree[id] == nil {
			delete(m.expanded, id)
		}
	}
	// A tab lasts while a machine lists its session,
	// whatever the view shows: an unreachable machine's rows stay listed.
	for index, ref := range m.rail.tabs {
		if m.tree[ref.ref.SessionRef()] == nil {
			m.writeTab(index+1, browserRowKey{})
		}
	}
	if n := m.rail.unlistedReaderTab; n != 0 && m.chat() != nil && m.tree[m.chat().ref.SessionRef()] != nil {
		m.setTab(n, m.chat().tabTarget())
		m.rail.unlistedReaderTab = 0
	}
	m.selectRemainingTab()
	for _, node := range m.nodes {
		session := node.row.Session
		if session.Parent == nil && !session.ParentUnresolved || session.TerminalStatus.Interaction.Request() {
			sign := m.statusView(node.row).Sign
			node.queueRank = fleetview.QueueRank(sign)
			if node.queueRank >= 0 {
				m.rail.queued++
				if node.queueRank < firstRank {
					m.firstQueued, firstRank = sign, node.queueRank
				}
			}
			if sign == api.SignRequest && session.TerminalStatus.Decision.Valid() {
				for p := node.relatedParent; p != nil; p = p.relatedParent {
					p.childDecisions++
				}
			}
		}
	}
	// A newly created session remembers its ancestors even across view filters.
	for node := m.tree[created.SessionRef()]; node != nil && node.relatedParent != nil; node = node.relatedParent {
		m.expanded[node.relatedParent.row.Session.Ref.SessionRef()] = true
	}
	if m.view.kind == viewResume {
		m.rows = m.savedBrowserRows()
		m.rows = append(m.browserDraftRows(api.SessionRef{}), m.rows...)
		m.rows = m.appendPendingRows(m.rows)
		m.extent = m.measureExtent()
		return
	}
	words := strings.Fields(strings.ToLower(m.view.words))
	for _, node := range m.nodes {
		parent := node.relatedParent
		s := node.row.Session
		switch {
		case node.unresolved:
			node.context = "parent unresolved"
		case s.Parent != nil && (parent == nil || !m.rowAttachable(parent.row)):
			node.context = "parent unavailable"
		case parent != nil && m.view.kind == viewGroup && parent.row.Session.Group != m.view.label:
			node.context = "under " + parent.row.Session.Name + " on " + parent.row.Label
		case parent != nil:
			node.parent = parent
		}
		if notice := s.RecoveryNotice(); notice != "" {
			if node.context != "" {
				node.context += " · "
			}
			node.context += notice
		}
		switch m.view.kind {
		case viewGroup:
			node.inView = s.Group == m.view.label
		case viewNeedsInput:
			node.inView = node.queueRank >= 0
		case viewSearch:
			fields := []string{s.Name, fleetview.GroupHeading(s.Group), node.row.Label, m.rowCells(node.row)[profileColumn], s.CWD}
			for _, pane := range s.RawPanes {
				fields = append(fields, pane.PaneID, pane.Command, pane.CWD)
			}
			haystack := strings.ToLower(strings.Join(fields, "\n"))
			node.searchMatch = !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(haystack, word) })
			node.inView = node.searchMatch
		default:
			node.inView = true
		}
	}
	if m.view.kind == viewSearch || m.view.kind == viewNeedsInput {
		for _, node := range m.nodes {
			if !node.inView {
				continue
			}
			for a := node.parent; a != nil; a = a.parent {
				a.inView = true
				a.searchOpen = m.view.kind == viewSearch
			}
		}
	}
	if m.view.kind == viewSearch {
		for _, node := range m.nodes {
			for ancestor := node.parent; ancestor != nil && !node.inView; ancestor = ancestor.parent {
				node.inView = ancestor.searchMatch
			}
		}
	}
	var roots []*treeNode
	for _, node := range m.nodes {
		if !node.inView {
			continue
		}
		if node.parent != nil && node.parent.inView {
			node.parent.visibleChildren++
		} else {
			roots = append(roots, node)
		}
	}
	if selected != nil {
		for node := m.tree[selected.Session.Ref.SessionRef()]; node != nil && node.parent != nil; node = node.parent {
			m.expanded[node.parent.row.Session.Ref.SessionRef()] = true
		}
	}
	slices.SortStableFunc(roots, func(a, b *treeNode) int {
		if m.view.kind == viewNeedsInput {
			ar, br := a.queueRank, b.queueRank
			if a.childDecisions > 0 {
				ar = 0
			}
			if b.childDecisions > 0 {
				br = 0
			}
			return cmp.Compare(ar, br)
		}
		return group.Compare(a.heading, b.heading)
	})
	m.rows = nil
	var appendBranch func(*treeNode, int, group.Label)
	appendBranch = func(node *treeNode, depth int, heading group.Label) {
		node.depth, node.heading = depth, heading
		m.appendLiveRow(node, depth)
		if m.rowDisclosed(sessionBrowserRow(&node.row)) {
			for _, child := range node.children {
				if child.parent == node && child.inView {
					appendBranch(child, depth+1, heading)
				}
			}
		}
	}
	for _, root := range roots {
		appendBranch(root, 0, root.heading)
	}
	m.rows = append(m.browserDraftRows(api.SessionRef{}), m.rows...)
	for _, peer := range m.peers {
		for _, r := range peer.Pending {
			if m.view.kind == viewGroup && r.Group != m.view.label.String() || m.view.kind == viewNeedsInput && r.State.Kind != "choose" && r.State.Kind != "blocked" {
				continue
			}
			text := strings.ToLower(strings.Join([]string{r.Name, r.Group, r.Workspace, peer.Label, fleetclient.RecoveryLabel(r.State)}, " "))
			if m.view.kind == viewSearch && slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
				continue
			}
			scope := retainedScope{machine: peer.Machine}
			if r.Scope != nil {
				scope.profile, scope.provider, scope.account = r.Scope.Profile, r.Scope.Provider, r.Scope.Account
			}
			m.rows = append(m.rows, browserRow{key: browserRowKey{kind: browserRecovery, slot: r.Slot.SessionID, scope: scope}, recovery: &r, section: "recovery", title: r.Name, detail: fleetclient.RecoveryLabel(r.State) + " · " + peer.Label})
		}
	}
	m.rows = m.appendPendingRows(m.rows)
	m.rows = append(m.rows, m.savedBrowserRows()...)
	m.extent = m.measureExtent()
}

func (m *model) toggleDisclosure() tea.Cmd {
	row := m.selectedEntry()
	if row == nil || !row.hasChildren {
		return nil
	}
	if row.key == settledBrowserKey() {
		m.savedBrowser.settledExpanded = !m.savedBrowser.settledExpanded
		m.rebuild()
		if m.savedBrowser.settledExpanded {
			return m.fetchSavedPages()
		}
		return nil
	}
	if row.key.kind == browserTask {
		if m.workExpanded == nil {
			m.workExpanded = make(map[browserRowKey]bool)
		}
		if m.workExpanded[row.key] {
			delete(m.workExpanded, row.key)
		} else {
			m.workExpanded[row.key] = true
		}
		m.rebuild()
		return nil
	}
	if row.key.kind != browserSession {
		return nil
	}
	id := row.key.ref.SessionRef()
	opening := !m.rowDisclosed(*row)
	m.setExpanded(id, opening)
	if opening {
		m.scrollToFirstChild()
		return m.readBrowserWork(row.owner)
	}
	return nil
}

func (m *model) setExpanded(id api.SessionRef, expand bool) {
	if m.view.kind == viewSearch {
		if m.searchCollapsed == nil {
			m.searchCollapsed = make(map[api.SessionRef]bool)
		}
		m.searchCollapsed[id] = !expand
	}
	if expand {
		m.expanded[id] = true
	} else {
		delete(m.expanded, id)
	}
	m.rebuild()
}

// Keep the selected parent visible while revealing the first child.
func (m *model) scrollToFirstChild() {
	f := m.frame()
	if f.body-len(f.fold) < 2 {
		return
	}
	for top := f.top; top <= m.cursor; top++ {
		placements := m.tableViewport(top, f.body-len(f.fold))
		if len(placements) > 0 && placements[len(placements)-1].index >= m.cursor+1 {
			m.top = top
			return
		}
	}
}

// showFamily reveals the shown session in a tree view that contains its children.
func (m *model) showFamily(ref fleetclient.Reference) bool {
	node := m.tree[ref.SessionRef()]
	if node == nil || !node.row.Available || len(node.children) == 0 {
		return false
	}
	keepGroup := m.view.kind == viewGroup
	for ancestor := node; keepGroup && ancestor != nil; ancestor = ancestor.relatedParent {
		keepGroup = ancestor.row.Session.Group == m.view.label
	}
	if !keepGroup || slices.ContainsFunc(node.children, func(n *treeNode) bool { return n.row.Session.Group != m.view.label }) {
		m.endSearch()
		m.chooseView(selectedView{})
	}
	m.expanded[ref.SessionRef()] = true
	m.rebuildRevealing(ref)
	m.selectVisit(ref)
	return true
}
