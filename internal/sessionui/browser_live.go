package sessionui

import (
	"errors"
	"net/http"
	"path"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

// Only a disclosed writer owns a detail read. Collapsed attention is already
// present in host inventory and does not require opening every conversation.
type browserRequest struct {
	id, work, title string
	optional        bool
}

type browserWorkPage struct {
	reading   bool
	err       error
	epoch     string
	target    api.ReviewTarget
	tasks     []*browserTaskNode
	decisions []browserRequest
	requests  map[string]bool // includes requests under folded native tasks
}
type browserTaskNode struct {
	item          api.ReviewWork
	children      []*browserTaskNode
	requests      []browserRequest
	request       string // first blocking request in this subtree
	label, suffix string
}
type browserWorkRead struct {
	key      browserRowKey
	receiver *browserWorkPage
	page     api.ReviewPage
	err      error
}

func (m *model) readBrowserWork(row *fleetclient.Row) tea.Cmd {
	if row == nil || !row.Available || !managedSession(row.Session) || row.Session.Connection != nil {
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
		c.err = errors.New("the selected writer changed")
	}
	if c.err == nil {
		c.target, c.epoch = *t, r.page.Epoch
		c.tasks, c.decisions, c.requests = browserTasks(r.page)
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
	if current == nil || current.key != *wanted || m.chat() != nil || m.fold.kind != foldNone || m.busy || m.blurred || m.activationDisarmed || m.rail.moving || m.rail.state.StageKeys {
		return nil
	}
	if current.target.Thread == "" {
		m.fail("request could not be verified. select it again to check.")
		return nil
	}
	if reason := m.browserAttachGuard(); reason != "" {
		m.fail(reason)
		return nil
	}
	return m.openBrowserEntry(*current)
}

// project the same provider hierarchy as the reader. A turn can contain a
// workflow, but is already represented by the conversation's own row.
func browserTasks(page api.ReviewPage) (roots []*browserTaskNode, unscoped []browserRequest, ids map[string]bool) {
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
		n := &browserTaskNode{item: row.work, label: displaytext.SingleLine(defaultLabel(row.work.Label, row.work.Kind))}
		if parent == nil {
			roots = append(roots, n)
		} else {
			parent.children = append(parent.children, n)
		}
		lineage = append(lineage, n)
		byID[row.work.ID] = n
	}
	ids = make(map[string]bool, len(page.Awaiting.Requests)+len(page.Awaiting.MessageQuestions))
	add := func(q browserRequest) {
		ids[q.id] = true
		if n := byID[q.work]; n != nil {
			n.requests = append(n.requests, q)
		} else {
			unscoped = append(unscoped, q)
		}
	}
	for _, request := range page.Awaiting.Requests {
		add(browserRequest{id: request.Handle, work: request.Requester.Work, title: request.Display.Summary})
	}
	for _, question := range page.Awaiting.MessageQuestions {
		add(browserRequest{id: question.ID, work: question.WorkID, title: question.Message, optional: true})
	}
	var mark func([]*browserTaskNode)
	mark = func(siblings []*browserTaskNode) {
		for _, n := range siblings {
			clashes := func(suffix string) bool {
				return slices.ContainsFunc(siblings, func(s *browserTaskNode) bool {
					return s != n && s.label == n.label && strings.HasSuffix(s.item.ID, suffix)
				})
			}
			if clashes("") {
				runes := []rune(n.item.ID)
				size := min(6, len([]rune(path.Base(n.item.ID))), len(runes))
				for size < len(runes) && clashes(string(runes[len(runes)-size:])) {
					size++
				}
				n.suffix = "#" + string(runes[len(runes)-size:])
			}
			for _, q := range n.requests {
				if !q.optional {
					n.request = q.id
					break
				}
			}
			mark(n.children)
			for _, child := range n.children {
				if n.request == "" && child.request != "" {
					n.request = child.request
					break
				}
			}
		}
	}
	mark(roots)
	return
}

func (m *model) browserAttachGuard() string {
	return m.browserEntryGuard(m.selectedEntry())
}

func (m *model) browserEntryGuard(row *browserRow) string {
	if row == nil {
		return "choose a row to open"
	}
	if row.key.kind == browserCreateDraft {
		return m.foldRoom(fold{kind: foldDraft})
	}
	if row.owner != nil {
		if row.key.kind == browserSession && m.rowVisitAllowed(*row.owner) {
			if reason := sessionSurfaceRefusal(row.owner); reason != "" {
				return reason
			}
		}
		return m.attachGuard(*row.owner)
	}
	return ""
}

func (m *model) revealTaskRequest(owner browserRowKey, epoch, id string) {
	p := m.workCatalog[owner]
	if p == nil || epoch != "" && p.epoch != epoch {
		return
	}
	if m.workExpanded == nil {
		m.workExpanded = make(map[browserRowKey]bool)
	}
	var reveal func(*browserTaskNode) bool
	reveal = func(n *browserTaskNode) bool {
		if !slices.ContainsFunc(n.requests, func(q browserRequest) bool { return q.id == id }) && !slices.ContainsFunc(n.children, reveal) {
			return false
		}
		key := owner
		key.kind, key.id, key.epoch = browserTask, n.item.ID, epoch
		m.workExpanded[key] = true
		return true
	}
	for _, n := range p.tasks {
		if reveal(n) {
			return
		}
	}
}

func (node *treeNode) firstBrowserDecision() browserRowKey {
	if d := node.row.Session.TerminalStatus.Decision; node.queueRank >= 0 && d.Valid() {
		key := sessionBrowserRow(&node.row).key
		key.kind, key.id = browserDecision, d.Handle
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
	panes := m.browserPanes(s)
	hasShellChildren := len(panes) > 1 || len(panes) > 0 && (managedSession(s) || panes[0].PaneID != s.Ref.PaneID)
	page := m.workCatalog[row.key]
	decision := s.TerminalStatus.Decision
	canRead := node.row.Available && managedSession(s) && s.Connection == nil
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
	if !disclosed {
		return
	}
	if hasShellChildren {
		for _, pane := range panes {
			raw := s.RawTerminal(pane)
			owner := &node.row
			if raw.Live == nil {
				if exact := m.rowForClose(raw.Reference, &raw); exact != nil {
					owner, raw = exact, exact.Session.RawTerminal(pane)
				}
			}
			title := "terminal"
			if pane.CWD != "" {
				title += " " + path.Base(pane.CWD)
			}
			m.rows = append(m.rows, browserRow{key: browserRowKey{kind: browserRaw, ref: raw.Reference, id: raw.Generation}, owner: owner, section: row.section, depth: depth + 1, title: title + " · " + pane.PaneID, detail: pane.Command + " · " + pane.CWD})
		}
	}
	if !canRead {
		return
	}
	appendDecision := func(q browserRequest, at int, target api.ReviewTarget) {
		key := row.key
		key.kind, key.id = browserDecision, q.id
		r := browserRow{key: key, owner: &node.row, target: target, workID: q.work,
			title: displaytext.SingleLine(q.title), section: row.section, detail: "needs input", depth: at}
		if q.optional {
			r.detail = "optional question"
		} else {
			r.attention = key
		}
		m.rows = append(m.rows, r)
	}
	if decision.Valid() && (page == nil || !page.requests[decision.Handle]) {
		appendDecision(browserRequest{id: decision.Handle, title: decision.Summary}, depth+1, api.ReviewTarget{})
	}
	if page == nil || page.epoch == "" {
		return
	}
	for _, q := range page.decisions {
		appendDecision(q, depth+1, page.target)
	}
	var appendTask func(*browserTaskNode, int)
	appendTask = func(n *browserTaskNode, at int) {
		w := n.item
		key := row.key
		key.kind, key.id, key.epoch = browserTask, w.ID, page.epoch
		r := browserRow{key: key, owner: &node.row, target: page.target, section: row.section, workID: w.ID, title: n.label, suffix: n.suffix, detail: w.Kind + " · " + w.State, depth: at, hasChildren: len(n.children)+len(n.requests) > 0}
		if n.request != "" {
			r.attention = key
			r.attention.kind, r.attention.id, r.attention.epoch = browserDecision, n.request, ""
		}
		m.rows = append(m.rows, r)
		if m.workExpanded[key] {
			for _, q := range n.requests {
				appendDecision(q, at+1, page.target)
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

// The session heading groups native panes for display. Each pane retains the
// inventory row and slot that authorize its own operations.
func (m *model) browserPanes(session fleetclient.Session) []api.RawPane {
	panes := session.RawPanes
	if i := m.peerIndex(session.Ref.Machine); i >= 0 && session.Ref.TmuxID != "" {
		for _, sibling := range m.peers[i].Sessions {
			if !sibling.Ref.SessionEqual(session.Ref.Reference) || sibling.Ref.Reference == session.Ref.Reference {
				continue
			}
			for _, pane := range sibling.RawPanes {
				if !slices.ContainsFunc(panes, func(p api.RawPane) bool { return p.PaneID == pane.PaneID && p.Generation == pane.Generation }) {
					panes = append(slices.Clone(panes), pane)
				}
			}
		}
	}
	return panes
}

func (m *model) openBrowserEntry(row browserRow) tea.Cmd {
	return m.openBrowserTab(row, 0)
}

func (m *model) openBrowserTab(row browserRow, number int) tea.Cmd {
	if row.key.kind == browserSession {
		owner := m.rowForReference(row.key.ref)
		if owner == nil || sessionBrowserRow(owner).key != row.key {
			m.fail("the selected session changed")
			return nil
		}
		return m.openTab(row.key.ref, number)
	}
	owner := m.rowForReference(row.key.ref)
	if owner == nil || !owner.Available && (row.key.kind != browserRaw || !m.rowVisitAllowed(*owner)) {
		m.fail("the selected session is unavailable")
		return nil
	}
	if row.key.kind == browserRaw {
		if i := slices.IndexFunc(owner.Session.RawPanes, func(p api.RawPane) bool { return p.PaneID == row.key.ref.PaneID && p.Generation == row.key.id }); i >= 0 {
			return m.openShellTab(owner, owner.Session.RawPanes[i], number)
		}
		m.fail("the selected shell has changed. choose a current pane.")
		return nil
	}
	if row.key.actor != sessionBrowserRow(owner).key.actor || row.key.ref != owner.Session.Ref.Reference || !managedSession(owner.Session) {
		m.fail("the selected writer has changed")
		return nil
	}
	if row.key.kind == browserDecision && row.target.Thread == "" {
		key := row.key
		m.wantedDecision = &key
		return m.readBrowserWork(owner)
	}
	visit := passageWorkVisit{target: row.target, epoch: row.key.epoch, id: row.workID}
	if row.key.kind == browserDecision {
		page := m.workCatalog[sessionBrowserRow(owner).key]
		if page == nil || page.target != row.target || !page.requests[row.key.id] {
			m.fail("the selected request changed")
			return nil
		}
		visit.epoch, visit.request = page.epoch, row.key.id
	}
	return m.openManagedTab(owner, number, &visit)
}

func (m *model) rowDisclosed(row browserRow) bool {
	if row.key == settledBrowserKey() {
		return m.savedBrowser.settledExpanded
	}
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
		if m.chat() == nil && m.rowDisclosed(sessionBrowserRow(row)) {
			cmds = append(cmds, m.readBrowserWork(row))
		}
	}
	return tea.Batch(cmds...)
}
