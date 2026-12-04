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
)

type viewKind uint8

const (
	viewAll viewKind = iota
	viewNeedsInput
	viewGroup
	viewSearch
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
	m.editSearch("")
}

func (m *model) rebuild() { m.rebuildRevealing(fleetclient.Reference{}) }

func (m *model) rebuildRevealing(created fleetclient.Reference) {
	previous, previousRows, selected := m.cursor, m.rows, m.selectedRow()
	var retained *fleetclient.Row
	lostMachine := ""
	if selected != nil {
		ref := selected.Session.Ref.Reference
		retained = m.rowForReference(ref)
		if retained == nil {
			lostMachine = ref.Machine
		}
	}
	m.reconcileRowLoss(lostMachine)

	m.buildTree(retained, created)
	m.guest = false
	m.cursor = min(0, len(m.rows)-1)
	if selected == nil {
		return
	}
	if index := m.rowIndex(selected.Session.Ref.Reference); index >= 0 {
		m.cursor = index
		return
	}
	if retained != nil && m.selectGuest(previous, retained) {
		return
	}
	for _, row := range previousRows[previous+1:] {
		if index := m.rowIndex(row.Session.Ref.Reference); index >= 0 {
			m.cursor = index
			return
		}
	}
	for _, row := range slices.Backward(previousRows[:previous]) {
		if index := m.rowIndex(row.Session.Ref.Reference); index >= 0 {
			m.cursor = index
			return
		}
	}
}

func (m *model) rowIndex(ref fleetclient.Reference) int {
	return slices.IndexFunc(m.rows, func(row *fleetclient.Row) bool { return row.Session.Ref.SessionEqual(ref) })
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
	if m.view.kind == viewNeedsInput && (row.Session.Parent != nil || row.Session.ParentUnresolved) {
		return false
	}
	if m.guest {
		m.rows = slices.Delete(m.rows, m.cursor, m.cursor+1)
	}
	m.cursor, m.guest = min(max(0, index), len(m.rows)), true
	m.rows = slices.Insert(m.rows, m.cursor, row)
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
	m.fold = fold{}
	m.view = view
	m.rebuild()
	// keep a surviving selection; otherwise begin at the first row of the view.
	if row := m.selectedRow(); row != nil && (m.guest || !row.Session.Ref.SessionEqual(previous)) {
		m.selectRow(0)
	}
	m.top = 0
}

func (m *model) move(delta int) {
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
	visibleChildren    int
	parent             *treeNode
	depth              int
	heading            group.Label
	context            string
}

func (m *model) buildTree(selected *fleetclient.Row, created fleetclient.Reference) {
	m.sessionLineage = projectLineage(m.peers)
	m.firstQueued = ""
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
		if m.tree[ref] == nil {
			m.rail.tabs[index] = api.SessionRef{}
		}
	}
	if n := m.rail.unlistedReaderTab; n != 0 && m.managed != nil && m.tree[m.managed.ref.SessionRef()] != nil {
		m.setTab(n, m.managed.ref.SessionRef())
		m.rail.unlistedReaderTab = 0
	}
	m.selectRemainingTab()
	for _, node := range m.nodes {
		session := node.row.Session
		if session.Parent == nil && !session.ParentUnresolved {
			sign := m.statusView(node.row).Sign
			node.queueRank = fleetview.QueueRank(sign)
			if node.queueRank >= 0 && node.queueRank < firstRank {
				m.firstQueued, firstRank = sign, node.queueRank
			}
		}
	}
	// A newly created session remembers its ancestors even across view filters.
	for node := m.tree[created.SessionRef()]; node != nil && node.relatedParent != nil; node = node.relatedParent {
		m.expanded[node.relatedParent.row.Session.Ref.SessionRef()] = true
	}
	inView := func(node *treeNode) bool { return m.view.kind != viewGroup || m.view.label == node.row.Session.Group }
	if m.view.kind == viewSearch {
		words := strings.Fields(strings.ToLower(m.view.words))
		inView = func(node *treeNode) bool {
			row := node.row
			// A word holds no whitespace, so none matches across two fields.
			fields := strings.ToLower(strings.Join([]string{row.Session.Name, fleetview.GroupHeading(row.Session.Group), row.Label, m.rowCells(row)[profileColumn], row.Session.CWD}, "\n"))
			for _, word := range words {
				if !strings.Contains(fields, word) {
					return false
				}
			}
			return true
		}
	}
	var roots []*treeNode
	for _, node := range m.nodes {
		parent := node.relatedParent
		if node.unresolved {
			node.context = "parent unresolved"
		} else if parent == nil && node.row.Session.Parent != nil && m.view.kind != viewSearch {
			node.context = "parent unavailable"
		}
		if parent != nil {
			switch {
			case m.view.kind == viewSearch: // flat: every match is a root without a parent's context
			case !m.rowAttachable(parent.row):
				node.context = "parent unavailable"
			case !inView(parent):
				node.context = "under " + parent.row.Session.Name + " on " + parent.row.Label
			case inView(node):
				node.parent = parent
				parent.visibleChildren++
			}
		}
		if node.parent == nil && inView(node) {
			roots = append(roots, node)
		}
	}
	// A returning parent can move a selected orphan under a folded branch.
	if selected != nil && m.view.kind != viewNeedsInput {
		for node := m.tree[selected.Session.Ref.SessionRef()]; node != nil && node.parent != nil; node = node.parent {
			m.expanded[node.parent.row.Session.Ref.SessionRef()] = true
		}
	}
	slices.SortStableFunc(roots, func(a, b *treeNode) int { return group.Compare(a.heading, b.heading) })
	m.rows = nil
	var appendBranch func(*treeNode, int, group.Label)
	appendBranch = func(node *treeNode, depth int, heading group.Label) {
		node.depth, node.heading = depth, heading
		if m.view.kind != viewNeedsInput {
			m.rows = append(m.rows, &node.row)
		}
		if node.visibleChildren > 0 && m.expanded[node.row.Session.Ref.SessionRef()] {
			for _, child := range node.children {
				if child.parent == node {
					appendBranch(child, depth+1, heading)
				}
			}
		}
	}
	for _, root := range roots {
		appendBranch(root, 0, root.heading)
	}
	if m.view.kind == viewNeedsInput {
		queued := slices.DeleteFunc(slices.Clone(m.nodes), func(n *treeNode) bool { return n.queueRank < 0 })
		slices.SortStableFunc(queued, func(a, b *treeNode) int { return cmp.Compare(a.queueRank, b.queueRank) })
		for _, node := range queued {
			m.rows = append(m.rows, &node.row)
		}
	}
	m.extent = m.measureExtent()
}

func (m *model) toggleDisclosure() tea.Cmd {
	row := m.selectedRow()
	if row == nil || m.view.kind == viewNeedsInput || m.view.kind == viewSearch {
		return nil
	}
	id := row.Session.Ref.SessionRef()
	if m.tree[id].visibleChildren == 0 {
		return nil
	}
	opening := !m.expanded[id]
	m.setExpanded(id, opening)
	if opening {
		m.scrollToFirstChild()
	}
	return nil
}

func (m *model) setExpanded(id api.SessionRef, expand bool) {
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
