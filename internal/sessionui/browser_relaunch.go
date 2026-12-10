package sessionui

import (
	"encoding/json"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type BrowserRelease struct {
	Running string
	Newer   func() (version, executable string)
}

type browserBuild struct{ version, executable string }

type browserRelaunch struct {
	current   BrowserRelease
	installed browserBuild
	dismissed string
	selected  *api.LiveTarget
	open      bool
}

type browserResume struct {
	Selected *api.LiveTarget
	Open     bool
	Closes   []resumeClose
}

type resumeClose struct {
	Target     api.LiveTarget
	Key        api.OperationKey
	Plan       *api.ClosePlan
	Name, Host string
	Ref        fleetclient.Reference
	Session    api.SessionAddress
	Predicted  []api.SessionAddress
}

func (r browserRelaunch) available() bool {
	return r.installed.version != "" && r.installed.version != r.dismissed
}

func (m *model) checkBrowserRelease() tea.Cmd {
	if m.relaunch.current.Newer == nil {
		return nil
	}
	read := m.relaunch.current.Newer
	return func() tea.Msg {
		version, executable := read()
		return browserBuild{version, executable}
	}
}

func (m *model) resumeBrowser() browserResume {
	var next browserResume
	if p := m.chat(); p != nil && p.live != nil {
		next.Selected, next.Open = p.live, true
	} else if v := m.nativeVisit(); v != nil && v.live != nil {
		next.Selected, next.Open = v.live, true
	} else if row := m.selectedRow(); row != nil && len(row.Session.LiveTargets) == 1 {
		next.Selected = &row.Session.LiveTargets[0]
	}
	record := func(d *branchDialog) {
		w := d.lifecycle
		next.Closes = append(next.Closes, resumeClose{w.target, w.key, w.plan, d.name, d.label, d.request.Ref, d.session, d.predicted})
	}
	for _, unresolved := range m.unresolvedCloses {
		record(unresolved.dialog)
	}
	if d := m.closing; d != nil && !slices.ContainsFunc(m.unresolvedCloses, func(issue unresolvedClose) bool { return issue.dialog == d }) {
		record(d)
	}
	return next
}

func (m *model) relaunchBrowser() tea.Cmd {
	if m.rail.moving || m.navOpening != nil ||
		m.fold.kind != foldNone || m.chat() != nil && m.chat().paneModal() {
		m.fail("leave this editor before relaunching")
		return nil
	}
	for _, p := range m.managedViews {
		if p.local.Dirty && !p.persist() {
			return nil
		}
	}
	next, err := json.Marshal(m.resumeBrowser())
	if err != nil || m.rail.client.Relaunch(m.relaunch.installed.executable, next) != nil {
		m.fail("could not save browser position · still running")
		return nil
	}
	return tea.Quit
}

func (m *model) restoreBrowser(data []byte) {
	var next browserResume
	if len(data) == 0 || json.Unmarshal(data, &next) != nil {
		return
	}
	if next.Selected != nil && next.Selected.Valid() {
		m.relaunch.selected, m.relaunch.open = next.Selected, next.Open
	}
	for _, check := range next.Closes {
		if check.Key.Valid() && check.Target.Valid() {
			d := &branchDialog{phase: closeSettled, name: check.Name, label: check.Host,
				request: fleetclient.Request{Ref: check.Ref},
				session: check.Session, predicted: check.Predicted,
				lifecycle: &lifecycleCloseDialog{target: check.Target, key: check.Key, plan: check.Plan}}
			m.unresolvedCloses = append(m.unresolvedCloses, unresolvedClose{dialog: d, summary: "checking close"})
		}
	}
}

func (m *model) checkOutstandingCloses(pendingOnly bool) tea.Cmd {
	var commands []tea.Cmd
	for _, issue := range m.unresolvedCloses {
		if !pendingOnly || issue.dialog.lifecycle.closing {
			commands = append(commands, m.checkClose(issue.dialog))
		}
	}
	return tea.Batch(commands...)
}

func (m *model) resumeBrowserAt(peer fleetclient.Peer) tea.Cmd {
	if m.browserNavigated {
		m.relaunch.selected = nil
	}
	target := m.relaunch.selected
	if target == nil || peer.Machine != target.Address.Host || !peer.OK {
		return nil
	}
	for _, session := range peer.Sessions {
		if !slices.Contains(session.LiveTargets, *target) {
			continue
		}
		m.relaunch.selected = nil
		row := peer.Row(session)
		row.Session.LiveTargets = []api.LiveTarget{*target}
		m.selectLinkedRow(&row)
		if m.relaunch.open {
			if raw, native := fleetclient.RawTerminalForLive(*target); native {
				return m.openShellTarget(&row, raw, 0)
			}
			return m.openManaged(&row)
		}
		return nil
	}
	return nil
}
