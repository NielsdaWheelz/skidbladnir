package sessionui

import tea "charm.land/bubbletea/v2"

// Opening the page parks the exact question only after its stage is retired.
func (m *model) openWorktrees(q *question) tea.Cmd {
	d := q.create
	f, why := d.settled(m)
	if why != "" {
		q.said = why
		return nil
	}
	scope, why := f.retainedScope(m.createWorld())
	if why != "" {
		q.said = why
		return nil
	}
	host := d.reviewedHost(m)
	if host == nil || host.Host != scope.machine {
		q.said = "host state unavailable · select the machine again"
		return nil
	}
	w := &worktreesPlace{scope: worktreesScope{scope, *host, d.route, f.checkout().path}}
	p := &page{place: w}
	retired := m.openPage(p)
	if m.page() != p {
		return retired
	}
	// The parked owner keeps its selection until it is visible again.
	if m.selectedField == *d.activeEditor() {
		m.selectedField = nil
	}
	m.parked = q
	return tea.Batch(retired, w.load(m, p))
}

func (m *model) returnWorktreePage(p *page, folder string) tea.Cmd {
	q := m.parked
	if m.page() != p || q == nil {
		return nil
	}
	m.parked = nil
	revisited := m.leavePage(p, false)
	return tea.Batch(revisited, m.returnFromWorktrees(q, folder))
}
