package sessionui

import (
	"fmt"
	"net/http"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

// Only a disclosed writer owns a detail read. Collapsed attention is already
// present in host inventory and does not require opening every conversation.
type browserWorkPage struct {
	reading   bool
	err       error
	epoch     string
	target    api.ReviewTarget
	tasks     []*browserTaskNode
	decisions []api.ReviewInteraction
}
type browserTaskNode struct {
	item     api.ReviewWork
	children []*browserTaskNode
	requests []api.ReviewInteraction
	request  string // first blocking request in this subtree
}
type browserWorkRead struct {
	key      browserRowKey
	receiver *browserWorkPage
	page     api.ReviewPage
	err      error
}

func (m *model) readBrowserWork(row *fleetclient.Row) tea.Cmd {
	if row == nil || !row.Available || row.Session.Agent == nil || row.Session.Connection != nil {
		return nil
	}
	key := sessionBrowserRow(row).key
	if m.workCatalog == nil {
		m.workCatalog = make(map[browserRowKey]*browserWorkPage)
	}
	view := m.workCatalog[key]
	if view == nil {
		view = &browserWorkPage{}
		m.workCatalog[key] = view
	}
	if view.reading {
		return nil
	}
	view.reading = true
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		req := pageRequest(key.ref, "conversation", nil, "")
		req.Latest = true
		var page api.ReviewPage
		err := client.Review(ctx, key.ref.Machine, http.MethodPost, "/v1/review-pages", req, &page)
		return browserWorkRead{key, view, page, err}
	}
}

func (m *model) acceptBrowserWork(r browserWorkRead) tea.Cmd {
	owner := m.rowForReference(r.key.ref)
	if m.workCatalog[r.key] != r.receiver || owner == nil || !owner.Available || sessionBrowserRow(owner).key != r.key {
		return nil
	}
	c := r.receiver
	*c = browserWorkPage{err: r.err}
	t := r.page.Target
	if c.err == nil && (!boundSavedWriter(owner.Session, t) || !api.ValidUUID(r.page.Epoch)) {
		c.err = fmt.Errorf("the selected writer changed")
	}
	if c.err == nil {
		c.target, c.epoch = *t, r.page.Epoch
		c.tasks, c.decisions = browserTasks(r.page)
	}
	if selected := m.selectedEntry(); selected != nil && selected.key.kind == browserDecision && selected.key.ref == r.key.ref {
		m.revealTaskRequest(r.key, selected.key.epoch, selected.key.id)
	}
	m.rebuild()
	wanted := m.wantedDecision
	if wanted == nil || wanted.ref != r.key.ref {
		return nil
	}
	m.wantedDecision = nil
	current := m.selectedEntry()
	if current == nil || current.key != *wanted || m.managed != nil || m.fold.kind != foldNone || m.rail.state.StageKeys {
		return nil
	}
	if current.target.Thread == "" {
		m.fail("request could not be verified. select it again to check.")
		return nil
	}
	return m.openBrowserEntry(*current)
}

// project the same provider hierarchy as the reader. A turn can contain a
// workflow, but is already represented by the conversation's own row.
func browserTasks(page api.ReviewPage) (roots []*browserTaskNode, unscoped []api.ReviewInteraction) {
	byID := make(map[string]*browserTaskNode)
	var lineage []*browserTaskNode
	for _, row := range passageWorkRows(page.Work) {
		lineage = lineage[:min(row.depth, len(lineage))]
		var parent *browserTaskNode
		if len(lineage) > 0 {
			parent = lineage[len(lineage)-1]
		}
		if !taskWorkKind(row.work.Kind) {
			lineage = append(lineage, parent)
			continue
		}
		n := &browserTaskNode{item: row.work}
		if parent == nil {
			roots = append(roots, n)
		} else {
			parent.children = append(parent.children, n)
		}
		lineage = append(lineage, n)
		byID[row.work.ID] = n
	}
	requests := page.PendingInteractions
	if len(requests) == 0 && page.Interaction != nil {
		requests = []api.ReviewInteraction{*page.Interaction}
	}
	for _, q := range requests {
		if !api.ValidReviewWorkID(q.ID) {
			continue
		}
		if n := byID[q.WorkID]; n != nil {
			n.requests = append(n.requests, q)
		} else {
			unscoped = append(unscoped, q)
		}
	}
	var mark func(*browserTaskNode)
	mark = func(n *browserTaskNode) {
		for _, q := range n.requests {
			if q.ResponseMode != "message" {
				n.request = q.ID
				break
			}
		}
		for _, child := range n.children {
			mark(child)
			if n.request == "" {
				n.request = child.request
			}
		}
	}
	for _, root := range roots {
		mark(root)
	}
	return
}

func (m *model) browserAttachGuard() string {
	row := m.selectedEntry()
	if row == nil {
		return "choose a row to open"
	}
	if row.owner != nil {
		return m.attachGuard(*row.owner)
	}
	return ""
}

func (m *model) revealTaskRequest(owner browserRowKey, epoch, id string) {
	p := m.workCatalog[owner]
	if p == nil || p.epoch != epoch {
		return
	}
	if m.workExpanded == nil {
		m.workExpanded = make(map[browserRowKey]bool)
	}
	var reveal func(*browserTaskNode) bool
	reveal = func(n *browserTaskNode) bool {
		if !slices.ContainsFunc(n.requests, func(q api.ReviewInteraction) bool { return q.ID == id }) && !slices.ContainsFunc(n.children, reveal) {
			return false
		}
		key := owner
		key.kind, key.id, key.epoch = browserTask, n.item.ID, epoch
		m.workExpanded[key] = true
		return true
	}
	slices.ContainsFunc(p.tasks, reveal)
}

func (node *treeNode) firstBrowserDecision() browserRowKey {
	if d := node.row.Session.TerminalStatus.Decision; node.queueRank >= 0 && d.Valid() {
		key := sessionBrowserRow(&node.row).key
		key.kind, key.epoch, key.id = browserDecision, d.Epoch, d.ID
		return key
	}
	if node.childDecisions > 0 {
		for _, child := range node.children {
			if key := child.firstBrowserDecision(); key.id != "" {
				return key
			}
		}
	}
	return browserRowKey{}
}

func (m *model) appendLiveRow(node *treeNode, depth int) {
	row := sessionBrowserRow(&node.row)
	row.depth = depth
	row.section = fleetview.GroupHeading(node.heading)
	s := node.row.Session
	hasShellChildren := len(s.RawPanes) > 1 || len(s.RawPanes) > 0 && (s.Agent != nil || s.RawPanes[0].PaneID != s.Ref.PaneID)
	page := m.workCatalog[row.key]
	canRead := node.row.Available && s.Agent != nil && s.Connection == nil
	disclosed := m.rowDisclosed(row)
	row.hasChildren = node.visibleChildren > 0 || hasShellChildren || canRead && (page == nil || page.err != nil || page.reading || len(page.tasks)+len(page.decisions) > 0 || s.TerminalStatus.Decision.Valid())
	if !disclosed && node.childDecisions > 0 {
		for _, child := range node.children {
			if key := child.firstBrowserDecision(); key.id != "" {
				row.attention = key
				break
			}
		}
	}
	m.rows = append(m.rows, row)
	for _, report := range m.browserReportRows(row.key.ref.SessionRef()) {
		report.depth = depth + 1
		report.section = fleetview.GroupHeading(node.heading)
		m.rows = append(m.rows, report)
	}
	if !disclosed {
		return
	}
	if hasShellChildren {
		for i := range s.RawPanes {
			pane := &s.RawPanes[i]
			raw := s.RawTerminal(*pane)
			m.rows = append(m.rows, browserRow{key: browserRowKey{kind: browserRaw, ref: raw.Reference, id: raw.Generation}, owner: &node.row, raw: pane, section: row.section, depth: depth + 1, title: fmt.Sprintf("terminal %s · %s", pane.PaneID, pane.Command), detail: pane.CWD})
		}
	}
	if !canRead {
		return
	}
	appendDecision := func(q api.ReviewInteraction, at int, epoch string, target api.ReviewTarget) {
		key := row.key
		key.kind, key.id, key.epoch = browserDecision, q.ID, epoch
		title := q.Message
		if title == "" {
			title = "pending request"
			if s.TerminalStatus.Interaction.Request() {
				title = s.TerminalStatus.Interaction.RequestText()
			}
		}
		r := browserRow{key: key, owner: &node.row, target: target, workID: q.WorkID, title: title, section: row.section, detail: "needs input", depth: at}
		if q.ResponseMode == "message" {
			r.detail = "optional question"
		} else {
			r.attention = key
		}
		m.rows = append(m.rows, r)
	}
	if page == nil || page.epoch == "" {
		if d := s.TerminalStatus.Decision; d.Valid() {
			appendDecision(api.ReviewInteraction{ID: d.ID}, depth+1, d.Epoch, api.ReviewTarget{})
		}
		return
	}
	for _, q := range page.decisions {
		appendDecision(q, depth+1, page.epoch, page.target)
	}
	var appendTask func(*browserTaskNode, int)
	appendTask = func(n *browserTaskNode, at int) {
		w := n.item
		key := row.key
		key.kind, key.id, key.epoch = browserTask, w.ID, page.epoch
		title := w.Label
		if title == "" {
			title = w.Kind
		}
		r := browserRow{key: key, owner: &node.row, target: page.target, section: row.section, workID: w.ID, title: title, detail: w.Kind + " · " + w.State, depth: at, hasChildren: len(n.children)+len(n.requests) > 0}
		if n.request != "" {
			r.attention = key
			r.attention.kind, r.attention.id = browserDecision, n.request
		}
		m.rows = append(m.rows, r)
		if m.workExpanded[key] {
			for _, q := range n.requests {
				appendDecision(q, at+1, page.epoch, page.target)
			}
			for _, child := range n.children {
				appendTask(child, at+1)
			}
		}
	}
	for _, root := range page.tasks {
		appendTask(root, depth+1)
	}
}

func (m *model) openBrowserEntry(row browserRow) tea.Cmd {
	if row.key.kind == browserSession {
		owner := m.rowForReference(row.key.ref)
		if owner == nil || sessionBrowserRow(owner).key != row.key {
			m.fail("the selected session changed")
			return nil
		}
		return m.enter(row.key.ref)
	}
	owner := m.rowForReference(row.key.ref)
	if owner == nil || !owner.Available {
		m.fail("the selected session is unavailable")
		return nil
	}
	if row.key.kind == browserRaw {
		if i := slices.IndexFunc(owner.Session.RawPanes, func(p api.RawPane) bool { return p.PaneID == row.key.ref.PaneID && p.Generation == row.key.id }); i >= 0 {
			return m.openRawPane(owner, owner.Session.RawPanes[i])
		}
		m.fail("the selected shell has changed. choose a current pane.")
		return nil
	}
	if row.key.actor != sessionBrowserRow(owner).key.actor || row.key.ref != owner.Session.Ref.Reference || owner.Session.Agent == nil {
		m.fail("the selected writer has changed")
		return nil
	}
	if row.key.kind == browserDecision && row.target.Thread == "" {
		key := row.key
		m.wantedDecision = &key
		m.inform("checking the selected request…")
		return m.readBrowserWork(owner)
	}
	cmd := m.openManaged(owner)
	if row.key.kind == browserDecision {
		return tea.Batch(cmd, m.managed.inspectInteraction(row.target, row.key.epoch, row.workID, row.key.id))
	}
	return tea.Batch(cmd, m.managed.inspectTask(row.target, row.key.epoch, row.workID))
}

func (m *model) rowDisclosed(row browserRow) bool {
	if row.key.kind == browserSession {
		id := row.key.ref.SessionRef()
		return m.expanded[id] || m.view.kind == viewSearch && m.tree[id] != nil && m.tree[id].searchOpen && !m.searchCollapsed[id]
	}
	return m.workExpanded[row.key]
}

func (m *model) refreshBrowserWork(machine string) tea.Cmd {
	var cmds []tea.Cmd
	for key := range m.workCatalog {
		if key.ref.Machine != machine {
			continue
		}
		row := m.rowForReference(key.ref)
		if row == nil || !row.Available || sessionBrowserRow(row).key != key {
			delete(m.workCatalog, key)
			for w := range m.workExpanded {
				if w.ref == key.ref && w.actor == key.actor {
					delete(m.workExpanded, w)
				}
			}
			continue
		}
		if m.managed == nil && m.expanded[key.ref.SessionRef()] {
			cmds = append(cmds, m.readBrowserWork(row))
		}
	}
	return tea.Batch(cmds...)
}
